package translate

import (
	"encoding/json"
	"strings"

	"drouter/internal/provider"
	"drouter/internal/sse"
)

// passthrough returns events unchanged while it tracks content, usage and the end
// of the response.
type passthrough struct {
	format   provider.Format
	model    string
	id       string // response ID of a Responses stream
	usage    Usage
	content  bool
	finished bool // a Chat finish_reason was seen; usage and [DONE] may follow
	done     bool
	failed   error
	sequence int // next sequence_number of a Responses stream
}

func (s *passthrough) HasContent() bool { return s.content }
func (s *passthrough) Usage() Usage     { return s.usage }

func (s *passthrough) Push(e sse.Event) ([]sse.Event, error) {
	if s.done || s.failed != nil {
		return nil, s.failed
	}
	switch {
	case len(e.Data) == 0:
	case s.format == provider.Chat && string(e.Data) == "[DONE]":
		s.done = true
	default:
		if s.failed = s.inspect(e); s.failed != nil {
			return nil, s.failed
		}
	}
	return []sse.Event{e}, nil
}

func (s *passthrough) Finish(cause error) []sse.Event {
	if s.done {
		return nil
	}
	s.done = true
	if cause == nil {
		cause = s.failed
	}
	if cause == nil && s.finished {
		return nil
	}
	if s.format == provider.Responses {
		return []sse.Event{responsesFailure(newResponsesReply(s.id, s.model), cause, s.sequence)}
	}
	return []sse.Event{failure(s.format, cause)}
}

// wireUsage covers the usage objects of all three formats.
type wireUsage struct {
	PromptTokens        int `json:"prompt_tokens"`
	CompletionTokens    int `json:"completion_tokens"`
	PromptTokensDetails struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
	CompletionTokensDetails struct {
		ReasoningTokens int `json:"reasoning_tokens"`
	} `json:"completion_tokens_details"`

	InputTokens              int `json:"input_tokens"`
	OutputTokens             int `json:"output_tokens"`
	CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int `json:"cache_read_input_tokens"`
}

func (u wireUsage) total(f provider.Format) Usage {
	switch f {
	case provider.Chat:
		return Usage{u.PromptTokens, u.CompletionTokens}
	case provider.Messages: // input_tokens leaves out the cached tokens
		return Usage{u.InputTokens + u.CacheCreationInputTokens + u.CacheReadInputTokens, u.OutputTokens}
	}
	return Usage{u.InputTokens, u.OutputTokens}
}

// count merges a usage object. Counts are cumulative and some events carry only a
// part of them, so the largest value wins.
func (s *passthrough) count(u wireUsage) {
	total := u.total(s.format)
	s.usage = Usage{max(s.usage.In, total.In), max(s.usage.Out, total.Out)}
}

// decodeLoosely fills v from a JSON object. Fields of an unexpected type are left
// out: a passed-through event is the client's to judge.
func decodeLoosely(data []byte, v any) error {
	if err := checkObject(data); err != nil {
		return err
	}
	_ = json.Unmarshal(data, v) // the syntax is valid, only types can mismatch
	return nil
}

func (s *passthrough) inspect(e sse.Event) error {
	var head struct {
		Type           string          `json:"type"`
		Error          json.RawMessage `json:"error"`
		SequenceNumber int             `json:"sequence_number"`
	}
	if err := decodeLoosely(e.Data, &head); err != nil {
		return err
	}
	if head.Type == "" {
		head.Type = e.Name
	}
	s.sequence = head.SequenceNumber + 1
	if present(head.Error) || head.Type == "error" || head.Type == "response.failed" {
		return errUpstream
	}
	switch s.format {
	case provider.Chat:
		return s.inspectChat(e.Data)
	case provider.Messages:
		return s.inspectMessages(head.Type, e.Data)
	}
	return s.inspectResponses(head.Type, e.Data)
}

func (s *passthrough) inspectChat(data []byte) error {
	var v struct {
		Choices []struct {
			Delta struct {
				Content          json.RawMessage   `json:"content"`
				Refusal          string            `json:"refusal"`
				ReasoningContent string            `json:"reasoning_content"`
				Reasoning        string            `json:"reasoning"`
				ToolCalls        []json.RawMessage `json:"tool_calls"`
				FunctionCall     json.RawMessage   `json:"function_call"`
			} `json:"delta"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage wireUsage `json:"usage"`
	}
	if err := decodeLoosely(data, &v); err != nil {
		return err
	}
	s.count(v.Usage)
	for _, c := range v.Choices {
		d := c.Delta
		text := present(d.Content) && string(d.Content) != `""` && string(d.Content) != "[]"
		if text || d.Refusal+d.ReasoningContent+d.Reasoning != "" || len(d.ToolCalls) > 0 || present(d.FunctionCall) {
			s.content = true
		}
		if c.FinishReason != "" {
			s.finished = true
		}
	}
	return nil
}

func (s *passthrough) inspectMessages(kind string, data []byte) error {
	type content struct {
		Type        string `json:"type"`
		Text        string `json:"text"`
		Thinking    string `json:"thinking"`
		PartialJSON string `json:"partial_json"`
	}
	var v struct {
		Message struct {
			Usage wireUsage `json:"usage"`
		} `json:"message"`
		Usage        wireUsage `json:"usage"`
		ContentBlock content   `json:"content_block"`
		Delta        content   `json:"delta"`
	}
	if err := decodeLoosely(data, &v); err != nil {
		return err
	}
	switch kind {
	case "message_start":
		s.count(v.Message.Usage)
	case "message_delta":
		s.count(v.Usage)
	case "message_stop":
		s.done = true
	case "content_block_start":
		b := v.ContentBlock
		// Tool and result blocks are content by themselves.
		if b.Type != "text" && b.Type != "thinking" || b.Text+b.Thinking != "" {
			s.content = true
		}
	case "content_block_delta":
		if v.Delta.Text+v.Delta.Thinking+v.Delta.PartialJSON != "" {
			s.content = true
		}
	}
	return nil
}

func (s *passthrough) inspectResponses(kind string, data []byte) error {
	var v struct {
		Delta string `json:"delta"`
		Item  struct {
			Type    string `json:"type"`
			Content []struct {
				Text    string `json:"text"`
				Refusal string `json:"refusal"`
			} `json:"content"`
		} `json:"item"`
		Response struct {
			ID    string    `json:"id"`
			Usage wireUsage `json:"usage"`
		} `json:"response"`
	}
	if err := decodeLoosely(data, &v); err != nil {
		return err
	}
	s.count(v.Response.Usage)
	if s.id == "" {
		s.id = v.Response.ID
	}
	switch {
	case kind == "response.completed" || kind == "response.incomplete":
		s.done = true
	case strings.HasSuffix(kind, ".delta") && v.Delta != "":
		s.content = true
	case kind == "response.output_item.added" || kind == "response.output_item.done":
		// Any item other than a message or reasoning is a tool call.
		if v.Item.Type != "message" && v.Item.Type != "reasoning" {
			s.content = true
		}
		for _, c := range v.Item.Content {
			if c.Text+c.Refusal != "" {
				s.content = true
			}
		}
	}
	return nil
}

// inspectResponse checks a complete body that is passed through and reads its
// usage.
func inspectResponse(format provider.Format, body []byte) (Usage, error) {
	var v struct {
		Type  string          `json:"type"`
		Error json.RawMessage `json:"error"`
		Usage wireUsage       `json:"usage"`
	}
	if err := decodeLoosely(body, &v); err != nil {
		return Usage{}, err
	}
	if present(v.Error) || v.Type == "error" {
		return Usage{}, errUpstream
	}
	return v.Usage.total(format), nil
}
