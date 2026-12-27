package translate

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"time"

	"drouter/internal/provider"
)

// chatCompletion is a complete Chat response or one chunk of a stream.
type chatCompletion struct {
	ID      string       `json:"id"`
	Object  string       `json:"object"`
	Created int64        `json:"created"`
	Model   string       `json:"model"`
	Choices []chatChoice `json:"choices"`
	Usage   *chatUsage   `json:"usage,omitempty"`
}

type chatChoice struct {
	Index        int            `json:"index"`
	Message      map[string]any `json:"message,omitempty"`
	Delta        *chatDelta     `json:"delta,omitempty"`
	FinishReason *string        `json:"finish_reason"`
}

func newChatCompletion(object, model string) chatCompletion {
	return chatCompletion{
		ID: "chatcmpl_" + rand.Text(), Object: object, Created: time.Now().Unix(), Model: model, Choices: []chatChoice{},
	}
}

type chatUsage struct {
	PromptTokens        int `json:"prompt_tokens"`
	CompletionTokens    int `json:"completion_tokens"`
	TotalTokens         int `json:"total_tokens"`
	PromptTokensDetails struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
}

func (u wireUsage) messagesToChat() *chatUsage {
	total := u.total(provider.Messages)
	out := &chatUsage{PromptTokens: total.In, CompletionTokens: total.Out, TotalTokens: total.In + total.Out}
	out.PromptTokensDetails.CachedTokens = u.CacheReadInputTokens
	return out
}

// finishReason is the inverse of stopReason.
func finishReason(stop string, hasTools bool) string {
	switch stop {
	case "max_tokens", "model_context_window_exceeded":
		return "length"
	case "refusal":
		return "content_filter"
	}
	if hasTools {
		return "tool_calls"
	}
	return "stop"
}

func messagesToChatResponse(body []byte, model string, _ Hints) ([]byte, Usage, error) {
	if err := checkObject(body); err != nil {
		return nil, Usage{}, err
	}
	var in struct {
		Type    string          `json:"type"`
		Error   json.RawMessage `json:"error"`
		Content []struct {
			Type     string          `json:"type"`
			Text     string          `json:"text"`
			Thinking string          `json:"thinking"`
			ID       string          `json:"id"`
			Name     string          `json:"name"`
			Input    json.RawMessage `json:"input"`
		} `json:"content"`
		StopReason string    `json:"stop_reason"`
		Usage      wireUsage `json:"usage"`
	}
	err := json.Unmarshal(body, &in)
	if present(in.Error) || in.Type == "error" {
		return nil, Usage{}, errUpstream
	}
	if err != nil {
		return nil, Usage{}, errUndecodable
	}
	if in.Content == nil {
		return nil, Usage{}, errContent
	}
	var text, thinking string
	var calls []chatToolCall
	for _, b := range in.Content {
		switch b.Type {
		case "text":
			text += b.Text
		case "thinking":
			thinking += b.Thinking
		case "tool_use":
			var arguments bytes.Buffer
			if !present(b.Input) {
				b.Input = json.RawMessage("{}")
			}
			if b.Name == "" || b.Input[0] != '{' || json.Compact(&arguments, b.Input) != nil {
				return nil, Usage{}, errToolCall
			}
			call := chatToolCall{ID: callID(b.ID), Type: "function"}
			call.Function.Name, call.Function.Arguments = b.Name, arguments.String()
			calls = append(calls, call)
		default:
			if !providerOnly[b.Type] {
				return nil, Usage{}, errContent
			}
		}
	}

	message := map[string]any{"role": "assistant", "content": nil}
	if text != "" || calls == nil {
		message["content"] = text
	}
	if thinking != "" {
		message["reasoning_content"] = thinking
	}
	if calls != nil {
		message["tool_calls"] = calls
	}
	finish := finishReason(in.StopReason, calls != nil)
	out := newChatCompletion("chat.completion", model)
	out.Choices = []chatChoice{{Message: message, FinishReason: &finish}}
	out.Usage = in.Usage.messagesToChat()
	encoded, err := marshal(out)
	if err != nil {
		return nil, Usage{}, errContent
	}
	return encoded, in.Usage.total(provider.Messages), nil
}

func callID(id string) string {
	if id == "" {
		return "call_" + rand.Text()
	}
	return id
}
