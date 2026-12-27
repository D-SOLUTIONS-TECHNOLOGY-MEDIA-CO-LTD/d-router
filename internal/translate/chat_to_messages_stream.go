package translate

import (
	"encoding/json"
	"strings"

	"drouter/internal/provider"
	"drouter/internal/sse"
)

// maxBuffered bounds the content held in memory: blocks that wait behind an open
// one, and the arguments of all tool calls, which are checked at the end.
const maxBuffered = 16 << 20

// blockCost is counted for every held block, however little it contains.
const blockCost = 512

// outBlock is a content block that is not finished yet.
type outBlock struct {
	kind     string          // "text", "thinking" or "tool_use"
	id, name string          // of a tool call
	data     strings.Builder // text not emitted yet, or all arguments of a tool call
	sent     int             // how much of data was emitted
	filled   bool            // data holds more than white space
	opened   bool
	complete bool // nothing more can arrive
	cut      bool // a tool call that the token limit ended early
}

// chatToMessages emits blocks strictly one after another. Only the first block of
// the queue is open at the client; content of the later ones waits.
//
// Chat does not say when a tool call ends, so the first call streams live and the
// blocks behind it follow when the response ends.
type chatToMessages struct {
	model    string
	queue    []*outBlock
	tools    map[int]*outBlock // by upstream index
	lastTool *outBlock
	index    int // of the first block in the queue
	held     int // size of the queue, limited by maxBuffered
	usage    wireUsage
	finish   string // finish_reason
	started  bool   // message_start was emitted
	hasTools bool
	content  bool
	done     bool
	failed   error
}

func newChatToMessages(model string, _ Hints) Stream {
	return &chatToMessages{model: model, tools: map[int]*outBlock{}}
}

func (s *chatToMessages) HasContent() bool { return s.content }
func (s *chatToMessages) Usage() Usage     { return s.usage.total(provider.Chat) }

func (s *chatToMessages) Push(e sse.Event) ([]sse.Event, error) {
	if s.done || s.failed != nil {
		return nil, s.failed
	}
	if len(e.Data) == 0 {
		return nil, nil
	}
	var out []sse.Event
	var err error
	if string(e.Data) == "[DONE]" {
		out, err = s.end()
	} else if err = s.read(e.Data); err == nil {
		out = s.flush(false)
		if s.held > maxBuffered {
			err = errBuffer
		}
	}
	if err != nil {
		s.failed = err
		return nil, err
	}
	s.returned(out)
	return out, nil
}

func (s *chatToMessages) Finish(cause error) []sse.Event {
	if s.done {
		return nil
	}
	if cause == nil {
		cause = s.failed
	}
	if cause == nil && s.finish != "" {
		var out []sse.Event
		if out, cause = s.end(); cause == nil {
			s.returned(out)
			return out
		}
	}
	s.done = true
	return []sse.Event{failure(provider.Messages, cause, 0)}
}

// returned notes whether events that go to the caller hold content.
func (s *chatToMessages) returned(events []sse.Event) {
	for _, e := range events {
		if e.Name == "content_block_start" {
			s.content = true
		}
	}
}

// read adds one chunk to the queue.
func (s *chatToMessages) read(data []byte) error {
	chunk, err := decodeChatReply(data)
	if err != nil {
		return err
	}
	if chunk.Usage != nil {
		s.usage = *chunk.Usage
	}
	for _, choice := range chunk.Choices {
		if choice.Index != 0 {
			continue
		}
		thinking, text, err := choice.Delta.read()
		if err != nil {
			return err
		}
		s.addText("thinking", thinking)
		s.addText("text", text)
		for _, call := range choice.Delta.calls() {
			s.addCall(call)
		}
		if choice.FinishReason != "" {
			s.finish = choice.FinishReason
		}
	}
	return nil
}

func (s *chatToMessages) addText(kind, text string) {
	if text == "" {
		return
	}
	var last *outBlock
	if n := len(s.queue); n > 0 {
		last = s.queue[n-1]
	}
	if last == nil || last.kind != kind {
		last = s.add(kind)
	}
	s.write(last, text)
}

func (s *chatToMessages) write(b *outBlock, data string) {
	b.data.WriteString(data)
	b.filled = b.filled || strings.TrimSpace(data) != ""
	s.held += len(data)
}

// add appends a block. That completes a text or thinking block before it, while a
// tool call may still grow.
func (s *chatToMessages) add(kind string) *outBlock {
	if n := len(s.queue); n > 0 && s.queue[n-1].kind != "tool_use" {
		s.queue[n-1].complete = true
	}
	b := &outBlock{kind: kind}
	s.queue = append(s.queue, b)
	s.held += blockCost
	return b
}

func (s *chatToMessages) addCall(call chatCallPart) {
	if call.blank() {
		return
	}
	b := s.lastTool
	if call.Index != nil {
		b = s.tools[*call.Index]
	}
	if b == nil || startsNewCall(b, call) {
		b = s.add("tool_use")
		if call.Index != nil {
			s.tools[*call.Index] = b
		}
	}
	s.lastTool = b
	if b.id == "" {
		b.id = call.ID
		s.held += len(b.id)
	}
	if b.name == "" {
		b.name = call.Function.Name
		s.held += len(b.name)
	}
	s.write(b, call.Function.Arguments)
}

// startsNewCall recognizes a further call from providers that send calls without
// an index, or all with the same one. Without IDs to compare, a different name
// starts a call, and so do more arguments after a complete object. A provider may
// also repeat the name on every fragment of one call.
func startsNewCall(b *outBlock, call chatCallPart) bool {
	name := call.Function.Name
	switch {
	case name == "" || b.name == "":
		return name != "" && b.id != "" && call.ID != "" && b.id != call.ID
	case b.id != "" && call.ID != "":
		return b.id != call.ID
	case name != b.name:
		return true
	}
	return strings.TrimSpace(call.Function.Arguments) != "" && isObject(b.data.String())
}

// isObject reports whether s is one complete JSON object. The check of the last
// byte avoids a full scan for most fragments.
func isObject(s string) bool {
	return strings.HasSuffix(strings.TrimSpace(s), "}") && checkObject([]byte(s)) == nil
}

// flush emits what the order of the blocks allows; final closes all of them. A
// tool call waits for its name, and for its ID until none can come any more.
func (s *chatToMessages) flush(final bool) []sse.Event {
	var out []sse.Event
	for len(s.queue) > 0 {
		b := s.queue[0]
		b.complete = b.complete || final
		if b.kind == "tool_use" && !b.complete && (b.name == "" || b.id == "") {
			break
		}
		out = s.emit(out, b)
		if !b.complete {
			break
		}
		out = append(out, jsonEvent("content_block_stop", map[string]any{
			"type": "content_block_stop", "index": s.index,
		}))
		s.index++
		s.queue = s.queue[1:]
		s.held -= blockCost + len(b.id) + len(b.name) + b.data.Len()
	}
	return out
}

// emit opens the block if needed and sends its pending content.
func (s *chatToMessages) emit(out []sse.Event, b *outBlock) []sse.Event {
	if !b.opened {
		out = s.start(out)
		b.opened = true
		var empty any
		switch b.kind {
		case "text":
			empty = textBlock{Type: "text"}
		case "thinking":
			empty = thinkingBlock{Type: "thinking"}
		case "tool_use":
			empty = newToolUseBlock(b.id, b.name, []byte("{}"))
			s.hasTools = true
		}
		out = append(out, jsonEvent("content_block_start", map[string]any{
			"type": "content_block_start", "index": s.index, "content_block": empty,
		}))
	}
	if b.kind == "tool_use" && !b.filled {
		if !b.complete || b.cut {
			return out // white space is held until it is known what follows
		}
		s.held -= b.data.Len()
		b.data.Reset()
		s.write(b, "{}") // a call without arguments
	}
	text := b.data.String()[b.sent:]
	if text == "" {
		return out
	}
	if b.kind == "tool_use" {
		b.sent = b.data.Len()
	} else {
		s.held -= b.data.Len()
		b.data.Reset()
	}
	var delta map[string]string
	switch b.kind {
	case "text":
		delta = map[string]string{"type": "text_delta", "text": text}
	case "thinking":
		delta = map[string]string{"type": "thinking_delta", "thinking": text}
	case "tool_use":
		delta = map[string]string{"type": "input_json_delta", "partial_json": text}
	}
	return append(out, jsonEvent("content_block_delta", map[string]any{
		"type": "content_block_delta", "index": s.index, "delta": delta,
	}))
}

// start emits message_start before the first block. It is held back until then so
// that the router can still switch to another provider.
func (s *chatToMessages) start(out []sse.Event) []sse.Event {
	if s.started {
		return out
	}
	s.started = true
	return append(out, jsonEvent("message_start", map[string]any{
		"type": "message_start", "message": newMessagesReply(s.model),
	}))
}

// end closes all blocks and the message. Tool calls stay in the queue until here,
// so every one of them is checked, also those that were already streamed. When the
// token limit cuts calls, their partial arguments go out with max_tokens, as the
// native API does.
func (s *chatToMessages) end() ([]sse.Event, error) {
	var kept []*outBlock
	for _, b := range s.queue {
		if b.kind == "tool_use" {
			b.cut = s.finish == "length" && !isObject(b.data.String())
			if b.cut && b.name == "" {
				continue // cut before anything the client could use
			}
			if b.name == "" || b.filled && !b.cut && !isObject(b.data.String()) {
				return nil, errToolCall
			}
		}
		kept = append(kept, b)
	}
	s.queue = kept
	out := s.start(s.flush(true))
	s.done = true
	return append(out,
		jsonEvent("message_delta", map[string]any{
			"type":  "message_delta",
			"delta": map[string]any{"stop_reason": stopReason(s.finish, s.hasTools), "stop_sequence": nil},
			"usage": s.usage.chatToMessages(),
		}),
		jsonEvent("message_stop", json.RawMessage(`{"type":"message_stop"}`)),
	), nil
}
