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

func (o chatOutput) thinking() string {
	if o.ReasoningContent != "" {
		return o.ReasoningContent
	}
	var s string
	_ = json.Unmarshal(o.Reasoning, &s) // anything but a string has no readable text
	return s
}

// text joins the content, which is a string, null or an array of text parts, and
// the refusal message that replaces it.
func (o chatOutput) text() (string, error) {
	if !present(o.Content) {
		return o.Refusal, nil
	}
	var s string
	if json.Unmarshal(o.Content, &s) == nil {
		return s + o.Refusal, nil
	}
	var parts []struct {
		Type    string `json:"type"`
		Text    string `json:"text"`
		Refusal string `json:"refusal"`
	}
	if json.Unmarshal(o.Content, &parts) != nil {
		return "", errContent
	}
	for _, p := range parts {
		if p.Type != "text" && p.Type != "refusal" {
			return "", errContent
		}
		s += p.Text + p.Refusal
	}
	return s + o.Refusal, nil
}

func (o chatOutput) calls() []chatCallPart {
	if o.FunctionCall == nil {
		return o.ToolCalls
	}
	legacy := -1 // apart from the indexes of tool_calls
	return append(o.ToolCalls, chatCallPart{Index: &legacy, Function: *o.FunctionCall})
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

// stopReason maps a finish_reason. Some providers report "stop" after tool calls.
func stopReason(finish string, hasTools bool) string {
	switch finish {
	case "length":
		return "max_tokens"
	case "content_filter":
		return "refusal"
	case "tool_calls", "function_call":
		return "tool_use"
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

	if thinking := message.thinking(); thinking != "" {
		out.Content = append(out.Content, thinkingBlock{Type: "thinking", Thinking: thinking})
	}
	text, err := message.text()
	if err != nil {
		return nil, Usage{}, err
	}
	if text != "" {
		out.Content = append(out.Content, textBlock{"text", text})
	}
	calls := message.calls()
	for i, call := range calls {
		if finish == "length" && i == len(calls)-1 && !isObject(call.Function.Arguments) {
			break // cut by the token limit, and input must be a complete object
		}
		input := []byte(strings.TrimSpace(call.Function.Arguments))
		if len(input) == 0 {
			input = []byte("{}")
		}
		if call.Function.Name == "" || !json.Valid(input) || !bytes.HasPrefix(input, []byte("{")) {
			return nil, Usage{}, errToolCall
		}
		out.Content = append(out.Content, newToolUseBlock(call.ID, call.Function.Name, input))
	}

	reason := stopReason(finish, len(calls) > 0)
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
