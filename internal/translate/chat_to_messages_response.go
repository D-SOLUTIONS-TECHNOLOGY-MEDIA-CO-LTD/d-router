package translate

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"strings"

	"drouter/internal/provider"
)

// chatReply is a Chat completion or one chunk of a streamed one.
type chatReply struct {
	Error   json.RawMessage `json:"error"`
	Choices []struct {
		Index        int        `json:"index"`
		Message      chatOutput `json:"message"`
		Delta        chatOutput `json:"delta"`
		FinishReason string     `json:"finish_reason"`
	} `json:"choices"`
	Usage *wireUsage `json:"usage"`
}

// chatOutput is a complete message or a delta.
type chatOutput struct {
	Content          json.RawMessage `json:"content"`
	Refusal          string          `json:"refusal"`
	ReasoningContent string          `json:"reasoning_content"`
	Reasoning        json.RawMessage `json:"reasoning"` // not always a string
	ToolCalls        []chatCallPart  `json:"tool_calls"`
	FunctionCall     *chatCallTarget `json:"function_call"` // legacy form of one tool call
}

type chatCallPart struct {
	Index    *int           `json:"index"`
	ID       string         `json:"id"`
	Function chatCallTarget `json:"function"`
	// ExtraContent is provider data that some providers want back.
	ExtraContent json.RawMessage `json:"extra_content"`
}

type chatCallTarget struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

func decodeChatReply(data []byte) (chatReply, error) {
	var r chatReply
	if err := checkObject(data); err != nil {
		return r, err
	}
	err := json.Unmarshal(data, &r)
	if present(r.Error) {
		return r, errUpstream
	}
	if err != nil {
		return r, errUndecodable // the JSON error may quote the data
	}
	return r, nil
}

// read returns the reasoning and the text. The content is a string, null or an
// array of parts; a refusal message replaces the text.
func (o chatOutput) read() (thinking, text string, err error) {
	thinking = o.ReasoningContent
	if thinking == "" {
		thinking = looseText(o.Reasoning)
	}
	if !present(o.Content) {
		return thinking, o.Refusal, nil
	}
	if json.Unmarshal(o.Content, &text) == nil {
		return thinking, text + o.Refusal, nil
	}
	var parts []struct {
		Type      string          `json:"type"`
		Text      string          `json:"text"`
		Refusal   string          `json:"refusal"`
		Thinking  json.RawMessage `json:"thinking"`
		Reasoning json.RawMessage `json:"reasoning"`
	}
	if json.Unmarshal(o.Content, &parts) != nil {
		return "", "", errContent
	}
	for _, p := range parts {
		switch p.Type {
		case "text", "refusal":
			text += p.Text + p.Refusal
		case "thinking", "reasoning":
			thinking += looseText(p.Thinking) + looseText(p.Reasoning) + p.Text
		default:
			return "", "", errContent
		}
	}
	return thinking, text + o.Refusal, nil
}

// looseText reads reasoning given as a string or as an array of text parts. Any
// other form has no readable text.
func looseText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) == nil {
		for _, p := range parts {
			s += p.Text
		}
	}
	return s
}

func (o chatOutput) calls() []chatCallPart {
	if o.FunctionCall == nil {
		return o.ToolCalls
	}
	legacy := -1 // apart from the indexes of tool_calls
	return append(o.ToolCalls, chatCallPart{Index: &legacy, Function: *o.FunctionCall})
}

// blank reports an entry without any data, which some providers send.
func (c chatCallPart) blank() bool {
	return c.ID == "" && c.Function.Name == "" && strings.TrimSpace(c.Function.Arguments) == ""
}

// messagesUsage always lists every count, as clients read them unchecked.
type messagesUsage struct {
	InputTokens              int `json:"input_tokens"`
	CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int `json:"cache_read_input_tokens"`
	OutputTokens             int `json:"output_tokens"`
}

func (u wireUsage) chatToMessages() messagesUsage {
	cached := u.PromptTokensDetails.CachedTokens
	return messagesUsage{
		InputTokens:          max(0, u.PromptTokens-cached),
		CacheReadInputTokens: cached,
		OutputTokens:         u.CompletionTokens,
	}
}

type messagesReply struct {
	ID           string        `json:"id"`
	Type         string        `json:"type"`
	Role         string        `json:"role"`
	Model        string        `json:"model"`
	Content      []any         `json:"content"`
	StopReason   *string       `json:"stop_reason"`
	StopSequence *string       `json:"stop_sequence"`
	Usage        messagesUsage `json:"usage"`
}

func newMessagesReply(model string) messagesReply {
	return messagesReply{ID: "msg_" + rand.Text(), Type: "message", Role: "assistant", Model: model, Content: []any{}}
}

type textBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// thinkingBlock has no signature to give, but clients expect the member.
type thinkingBlock struct {
	Type      string `json:"type"`
	Thinking  string `json:"thinking"`
	Signature string `json:"signature"`
}

type toolUseBlock struct {
	Type  string          `json:"type"`
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
}

func newToolUseBlock(id, name string, input []byte) toolUseBlock {
	if id == "" {
		id = "toolu_" + rand.Text()
	}
	return toolUseBlock{"tool_use", id, name, input}
}

// stopReason maps a finish_reason. Some providers report "stop" after tool calls,
// or "tool_calls" without any.
func stopReason(finish string, hasTools bool) string {
	switch finish {
	case "length":
		return "max_tokens"
	case "content_filter":
		return "refusal"
	}
	if hasTools {
		return "tool_use"
	}
	return "end_turn"
}

func chatToMessagesResponse(body []byte, model string, _ Hints) ([]byte, Usage, error) {
	in, err := decodeChatReply(body)
	if err != nil {
		return nil, Usage{}, err
	}
	if len(in.Choices) == 0 {
		return nil, Usage{}, errContent
	}
	message, finish := in.Choices[0].Message, in.Choices[0].FinishReason
	out := newMessagesReply(model)

	thinking, text, err := message.read()
	if err != nil {
		return nil, Usage{}, err
	}
	if thinking != "" {
		out.Content = append(out.Content, thinkingBlock{Type: "thinking", Thinking: thinking})
	}
	if text != "" {
		out.Content = append(out.Content, textBlock{"text", text})
	}
	hasTools := false
	for _, call := range message.calls() {
		if call.blank() {
			continue
		}
		if finish == "length" && !isObject(call.Function.Arguments) {
			continue // cut by the token limit, and input must be a complete object
		}
		input := []byte(strings.TrimSpace(call.Function.Arguments))
		if len(input) == 0 {
			input = []byte("{}")
		}
		if call.Function.Name == "" || !json.Valid(input) || !bytes.HasPrefix(input, []byte("{")) {
			return nil, Usage{}, errToolCall
		}
		out.Content = append(out.Content, newToolUseBlock(call.ID, call.Function.Name, input))
		hasTools = true
	}

	reason := stopReason(finish, hasTools)
	out.StopReason = &reason
	var usage Usage
	if in.Usage != nil {
		out.Usage = in.Usage.chatToMessages()
		usage = in.Usage.total(provider.Chat)
	}
	encoded, err := marshal(out)
	if err != nil {
		return nil, Usage{}, errContent
	}
	return encoded, usage, nil
}
