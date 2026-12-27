package translate

import (
	"crypto/rand"
	"encoding/json"
	"strings"
	"time"
)

// responsesReply is a Responses object, complete or in progress.
type responsesReply struct {
	ID                string          `json:"id"`
	Object            string          `json:"object"`
	CreatedAt         int64           `json:"created_at"`
	Status            string          `json:"status"`
	Error             any             `json:"error"`
	IncompleteDetails any             `json:"incomplete_details"`
	Model             string          `json:"model"`
	Output            []any           `json:"output"`
	Usage             *responsesUsage `json:"usage"`
}

func newResponsesReply(id, model string) responsesReply {
	if id == "" {
		id = "resp_" + rand.Text()
	}
	return responsesReply{ID: id, Object: "response", CreatedAt: time.Now().Unix(),
		Status: "in_progress", Model: model, Output: []any{}}
}

// responsesUsage lists all counts: Codex rejects a usage object without them.
type responsesUsage struct {
	InputTokens        int `json:"input_tokens"`
	InputTokensDetails struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"input_tokens_details"`
	OutputTokens        int `json:"output_tokens"`
	OutputTokensDetails struct {
		ReasoningTokens int `json:"reasoning_tokens"`
	} `json:"output_tokens_details"`
	TotalTokens int `json:"total_tokens"`
}

func (u wireUsage) chatToResponses() *responsesUsage {
	out := &responsesUsage{
		InputTokens: u.PromptTokens, OutputTokens: u.CompletionTokens, TotalTokens: u.PromptTokens + u.CompletionTokens,
	}
	out.InputTokensDetails.CachedTokens = u.PromptTokensDetails.CachedTokens
	out.OutputTokensDetails.ReasoningTokens = u.CompletionTokensDetails.ReasoningTokens
	return out
}

// end sets the final state for a finish_reason and returns its event name.
func (r *responsesReply) end(finish string, usage *wireUsage) string {
	if usage != nil {
		r.Usage = usage.chatToResponses()
	}
	reason := map[string]string{"length": "max_output_tokens", "content_filter": "content_filter"}[finish]
	if reason == "" {
		r.Status = "completed"
		return "response.completed"
	}
	r.Status = "incomplete"
	r.IncompleteDetails = map[string]string{"reason": reason}
	return "response.incomplete"
}

func outputText(text string) map[string]any {
	return map[string]any{"type": "output_text", "text": text, "annotations": []any{}, "logprobs": []any{}}
}

func summaryText(text string) map[string]any {
	return map[string]any{"type": "summary_text", "text": text}
}

// responsesItem encodes a block as an output item. Without text it is the item as
// it is announced.
func responsesItem(b *outBlock, status, text string, h Hints) map[string]any {
	item := map[string]any{"id": b.item, "status": status}
	parts := []any{}
	switch b.kind {
	case "thinking":
		if text != "" {
			parts = append(parts, summaryText(text))
		}
		item["type"], item["summary"] = "reasoning", parts
		return item
	case "text":
		if text != "" {
			parts = append(parts, outputText(text))
		}
		item["type"], item["role"], item["content"] = "message", "assistant", parts
		return item
	}
	item["call_id"], item["name"] = b.id, b.name
	if tool, ok := h.Namespaced[b.name]; ok {
		item["namespace"], item["name"] = tool.Namespace, tool.Name
	}
	if h.CustomTools[b.name] {
		item["type"], item["input"] = "custom_tool_call", unwrapInput(text)
	} else {
		item["type"], item["arguments"] = "function_call", text
	}
	return item
}

// unwrapInput returns the free text of a custom tool call. A model that ignored the
// wrapper most likely wrote the text itself as arguments.
func unwrapInput(arguments string) string {
	if strings.TrimSpace(arguments) == "" {
		return ""
	}
	var wrapper struct {
		Input *string `json:"input"`
	}
	if json.Unmarshal([]byte(arguments), &wrapper) != nil || wrapper.Input == nil {
		return arguments
	}
	return *wrapper.Input
}

func chatToResponsesResponse(body []byte, model string, h Hints) ([]byte, Usage, error) {
	in, err := decodeChatReply(body)
	if err != nil {
		return nil, Usage{}, err
	}
	if len(in.Choices) == 0 {
		return nil, Usage{}, errContent
	}
	message := in.Choices[0].Message
	for i := range message.ToolCalls {
		message.ToolCalls[i].Index = &i // every entry is a call of its own
	}
	// The final event of a stream carries the complete response.
	w := newResponsesWriter(model, h)
	s := newChatBlocks(w, true)
	s.finish, s.usage = in.Choices[0].FinishReason, in.Usage
	if err := s.add(message); err != nil {
		return nil, Usage{}, err
	}
	if _, err := s.end(); err != nil {
		return nil, Usage{}, err
	}
	encoded, err := marshal(w.reply)
	if err != nil {
		return nil, Usage{}, errContent
	}
	return encoded, s.Usage(), nil
}
