package translate

import (
	"encoding/json"

	"drouter/internal/provider"
	"drouter/internal/sse"
)

// messagesWriter encodes blocks as a Messages stream.
type messagesWriter struct{ model string }

func newChatToMessages(model string, _ Hints) Stream {
	return newChatBlocks(messagesWriter{model}, false)
}

func (messagesWriter) whole(string) bool { return false }

func (w messagesWriter) begin() []sse.Event {
	return []sse.Event{jsonEvent("message_start", map[string]any{
		"type": "message_start", "message": newMessagesReply(w.model),
	})}
}

func (messagesWriter) open(b *outBlock) []sse.Event {
	var empty any
	switch b.kind {
	case "text":
		empty = textBlock{Type: "text"}
	case "thinking":
		empty = thinkingBlock{Type: "thinking"}
	case "tool_use":
		empty = newToolUseBlock(b.id, b.name, []byte("{}"))
	}
	return []sse.Event{jsonEvent("content_block_start", map[string]any{
		"type": "content_block_start", "index": b.index, "content_block": empty,
	})}
}

func (messagesWriter) delta(b *outBlock, text string) []sse.Event {
	var delta map[string]string
	switch b.kind {
	case "text":
		delta = map[string]string{"type": "text_delta", "text": text}
	case "thinking":
		delta = map[string]string{"type": "thinking_delta", "thinking": text}
	case "tool_use":
		delta = map[string]string{"type": "input_json_delta", "partial_json": text}
	}
	return []sse.Event{jsonEvent("content_block_delta", map[string]any{
		"type": "content_block_delta", "index": b.index, "delta": delta,
	})}
}

func (messagesWriter) close(b *outBlock) []sse.Event {
	return []sse.Event{jsonEvent("content_block_stop", map[string]any{
		"type": "content_block_stop", "index": b.index,
	})}
}

func (messagesWriter) finish(reason string, hasTools bool, usage *wireUsage) []sse.Event {
	var counts messagesUsage
	if usage != nil {
		counts = usage.chatToMessages()
	}
	return []sse.Event{
		jsonEvent("message_delta", map[string]any{
			"type":  "message_delta",
			"delta": map[string]any{"stop_reason": stopReason(reason, hasTools), "stop_sequence": nil},
			"usage": counts,
		}),
		jsonEvent("message_stop", json.RawMessage(`{"type":"message_stop"}`)),
	}
}

func (messagesWriter) fail(cause error) sse.Event { return failure(provider.Messages, cause) }
