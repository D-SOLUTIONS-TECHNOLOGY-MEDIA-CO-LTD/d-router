package translate

import (
	"encoding/json"
	"strings"

	"drouter/internal/provider"
	"drouter/internal/sse"
)

type chatDelta struct {
	Role             string          `json:"role,omitempty"`
	Content          *string         `json:"content,omitempty"`
	ReasoningContent string          `json:"reasoning_content,omitempty"`
	ToolCalls        []chatCallDelta `json:"tool_calls,omitempty"`
}

type chatCallDelta struct {
	Index    int           `json:"index"`
	ID       string        `json:"id,omitempty"`
	Type     string        `json:"type,omitempty"`
	Function chatCallStart `json:"function"`
}

type chatCallStart struct {
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments"`
}

// inBlock is a content block of the upstream message.
type inBlock struct {
	kind  string
	index int             // of a tool call among all calls
	data  strings.Builder // arguments, checked at the end
	sent  int
}

// messagesToChatStream translates a Messages stream to Chat chunks. The arguments
// of all calls are kept, because only the stop reason tells whether incomplete ones
// are an error.
type messagesToChatStream struct {
	chunk   chatCompletion
	blocks  map[int]*inBlock // open ones by upstream index
	tools   []*inBlock
	held    int // size of the blocks in memory, limited by maxBuffered
	usage   wireUsage
	stop    string // stop_reason
	started bool
	emitted bool // content was produced, but may not be returned yet
	content bool
	done    bool
	failed  error
}

func newMessagesToChat(model string, _ Hints) Stream {
	return &messagesToChatStream{chunk: newChatCompletion("chat.completion.chunk", model), blocks: map[int]*inBlock{}}
}

func (s *messagesToChatStream) HasContent() bool { return s.content }
func (s *messagesToChatStream) Usage() Usage     { return s.usage.total(provider.Messages) }

func (s *messagesToChatStream) Push(e sse.Event) ([]sse.Event, error) {
	if s.done || s.failed != nil {
		return nil, s.failed
	}
	if len(e.Data) == 0 {
		return nil, nil
	}
	out, err := s.read(e)
	if err == nil && s.held > maxBuffered {
		err = errBuffer
	}
	if err != nil {
		s.failed = err
		return nil, err
	}
	s.content = s.emitted
	return out, nil
}

func (s *messagesToChatStream) Finish(cause error) []sse.Event {
	if s.done {
		return nil
	}
	if cause == nil {
		cause = s.failed
	}
	if cause == nil && s.stop != "" {
		var out []sse.Event
		if out, cause = s.end(); cause == nil {
			s.content = s.emitted
			return out
		}
	}
	s.done = true
	return []sse.Event{failure(provider.Chat, cause)}
}

type messagesEvent struct {
	Type    string          `json:"type"`
	Error   json.RawMessage `json:"error"`
	Index   int             `json:"index"`
	Message struct {
		Usage wireUsage `json:"usage"`
	} `json:"message"`
	Usage        wireUsage `json:"usage"`
	ContentBlock struct {
		Type     string          `json:"type"`
		Text     string          `json:"text"`
		Thinking string          `json:"thinking"`
		ID       string          `json:"id"`
		Name     string          `json:"name"`
		Input    json.RawMessage `json:"input"`
	} `json:"content_block"`
	Delta struct {
		Type        string `json:"type"`
		Text        string `json:"text"`
		Thinking    string `json:"thinking"`
		PartialJSON string `json:"partial_json"`
		StopReason  string `json:"stop_reason"`
	} `json:"delta"`
}

func (s *messagesToChatStream) read(e sse.Event) ([]sse.Event, error) {
	if err := checkObject(e.Data); err != nil {
		return nil, err
	}
	var v messagesEvent
	err := json.Unmarshal(e.Data, &v)
	if v.Type == "" {
		v.Type = e.Name
	}
	if present(v.Error) || v.Type == "error" {
		return nil, errUpstream
	}
	switch v.Type {
	case "message_start", "content_block_start", "content_block_delta", "content_block_stop", "message_delta", "message_stop":
	default:
		return nil, nil // ping, and events added later
	}
	if err != nil {
		return nil, errUndecodable // the JSON error may quote the data
	}
	switch v.Type {
	case "message_start":
		s.count(v.Message.Usage)
	case "content_block_start":
		return s.open(v)
	case "content_block_delta":
		b := s.blocks[v.Index]
		if b == nil {
			return nil, errContent
		}
		return s.delta(b, v.Delta.Text, v.Delta.Thinking, v.Delta.PartialJSON), nil
	case "content_block_stop":
		if b := s.blocks[v.Index]; b != nil && b.kind != "tool_use" {
			s.held -= blockCost
		}
		delete(s.blocks, v.Index)
	case "message_delta":
		s.count(v.Usage)
		if v.Delta.StopReason != "" {
			s.stop = v.Delta.StopReason
		}
	case "message_stop":
		return s.end()
	}
	return nil, nil
}

// count merges a usage object. Counts are cumulative, and some events carry only a
// part of them.
func (s *messagesToChatStream) count(u wireUsage) {
	s.usage.InputTokens = max(s.usage.InputTokens, u.InputTokens)
	s.usage.OutputTokens = max(s.usage.OutputTokens, u.OutputTokens)
	s.usage.CacheReadInputTokens = max(s.usage.CacheReadInputTokens, u.CacheReadInputTokens)
	s.usage.CacheCreationInputTokens = max(s.usage.CacheCreationInputTokens, u.CacheCreationInputTokens)
}

func (s *messagesToChatStream) open(v messagesEvent) ([]sse.Event, error) {
	start := v.ContentBlock
	b := &inBlock{kind: start.Type}
	if s.blocks[v.Index] != nil || start.Type != "text" && start.Type != "thinking" &&
		start.Type != "tool_use" && !providerOnly[start.Type] {
		return nil, errContent
	}
	s.blocks[v.Index] = b
	s.held += blockCost
	if b.kind != "tool_use" {
		return s.delta(b, start.Text, start.Thinking, ""), nil
	}
	if start.Name == "" {
		return nil, errToolCall
	}
	b.index = len(s.tools)
	s.tools = append(s.tools, b)
	out := s.emit(chatDelta{ToolCalls: []chatCallDelta{{
		Index: b.index, ID: callID(start.ID), Type: "function", Function: chatCallStart{Name: start.Name},
	}}})
	// The input is normally empty here and follows in deltas.
	if input := string(start.Input); present(start.Input) && strings.Trim(input, "{} \t\r\n") != "" {
		out = append(out, s.delta(b, "", "", input)...)
	}
	return out, nil
}

// delta passes on the content that belongs to the kind of the block.
func (s *messagesToChatStream) delta(b *inBlock, text, thinking, partial string) []sse.Event {
	switch {
	case b.kind == "text" && text != "":
		return s.emit(chatDelta{Content: &text})
	case b.kind == "thinking" && thinking != "":
		return s.emit(chatDelta{ReasoningContent: thinking})
	case b.kind == "tool_use" && partial != "":
		b.data.WriteString(partial)
		s.held += len(partial)
		if b.sent == 0 && strings.TrimSpace(partial) == "" {
			return nil // white space is held until it is known what follows
		}
		return s.arguments(b)
	}
	return nil
}

// arguments emits the arguments that were not sent yet.
func (s *messagesToChatStream) arguments(b *inBlock) []sse.Event {
	pending := b.data.String()[b.sent:]
	b.sent = b.data.Len()
	return s.emit(chatDelta{ToolCalls: []chatCallDelta{{Index: b.index, Function: chatCallStart{Arguments: pending}}}})
}

func (s *messagesToChatStream) emit(d chatDelta) []sse.Event {
	s.emitted = true
	return append(s.start(), s.event(&d, nil))
}

// start emits the role before the first content. It is held back until then so that
// the router can still switch to another provider.
func (s *messagesToChatStream) start() []sse.Event {
	if s.started {
		return nil
	}
	s.started = true
	return []sse.Event{s.event(&chatDelta{Role: "assistant", Content: new(string)}, nil)}
}

func (s *messagesToChatStream) event(d *chatDelta, finish *string) sse.Event {
	chunk := s.chunk
	chunk.Choices = []chatChoice{{Delta: d, FinishReason: finish}}
	return jsonEvent("", chunk)
}

// end checks all tool calls and closes the response. Calls that the token limit cut
// keep their partial arguments; the finish_reason "length" tells the client.
func (s *messagesToChatStream) end() ([]sse.Event, error) {
	finish := finishReason(s.stop, len(s.tools) > 0)
	out := s.start()
	for _, b := range s.tools {
		if finish == "length" {
			continue
		}
		if b.sent == 0 { // a call without arguments
			b.data.Reset()
			b.data.WriteString("{}")
			out = append(out, s.arguments(b)...)
		}
		if !isObject(b.data.String()) {
			return nil, errToolCall
		}
	}
	s.done = true
	usage := s.chunk
	usage.Usage = s.usage.messagesToChat()
	return append(out, s.event(&chatDelta{}, &finish), jsonEvent("", usage), sse.Event{Data: []byte("[DONE]")}), nil
}
