package translate

import (
	"crypto/rand"

	"drouter/internal/sse"
)

// responsesWriter encodes blocks as a Responses stream. Codex builds its state from
// output_item.added, the text deltas, output_item.done and the final event; the
// other events are for clients that follow the parts.
type responsesWriter struct {
	hints    Hints
	reply    responsesReply
	sequence int
}

func newResponsesWriter(model string, h Hints) *responsesWriter {
	return &responsesWriter{hints: h, reply: newResponsesReply("", model)}
}

func newChatToResponses(model string, h Hints) Stream {
	return newChatBlocks(newResponsesWriter(model, h), true)
}

func (w *responsesWriter) whole(tool string) bool { return w.hints.CustomTools[tool] }

func (w *responsesWriter) event(name string, fields map[string]any) sse.Event {
	fields["type"], fields["sequence_number"] = name, w.sequence
	w.sequence++
	return jsonEvent(name, fields)
}

// part is an event about the only part of a message or reasoning item, or about a
// tool call.
func (w *responsesWriter) part(b *outBlock, name string, fields map[string]any) sse.Event {
	fields["item_id"], fields["output_index"] = b.item, b.index
	switch b.kind {
	case "text":
		fields["content_index"] = 0
	case "thinking":
		fields["summary_index"] = 0
	}
	return w.event(name, fields)
}

func (w *responsesWriter) begin() []sse.Event {
	return []sse.Event{w.event("response.created", map[string]any{"response": w.reply})}
}

func (w *responsesWriter) open(b *outBlock) []sse.Event {
	prefix := map[string]string{"text": "msg_", "thinking": "rs_"}[b.kind]
	if b.kind == "tool_use" {
		prefix = "fc_"
		if w.whole(b.name) {
			prefix = "ctc_"
		}
		if b.id == "" {
			b.id = "call_" + rand.Text()
		}
	}
	b.item = prefix + rand.Text()
	out := []sse.Event{w.event("response.output_item.added", map[string]any{
		"output_index": b.index, "item": responsesItem(b, "in_progress", "", w.hints),
	})}
	switch b.kind {
	case "text":
		out = append(out, w.part(b, "response.content_part.added", map[string]any{"part": outputText("")}))
	case "thinking":
		out = append(out, w.part(b, "response.reasoning_summary_part.added", map[string]any{"part": summaryText("")}))
	}
	return out
}

func (w *responsesWriter) delta(b *outBlock, text string) []sse.Event {
	fields := map[string]any{"delta": text}
	switch {
	case b.kind == "text":
		fields["logprobs"] = []any{}
		return []sse.Event{w.part(b, "response.output_text.delta", fields)}
	case b.kind == "thinking":
		return []sse.Event{w.part(b, "response.reasoning_summary_text.delta", fields)}
	case !w.whole(b.name):
		return []sse.Event{w.part(b, "response.function_call_arguments.delta", fields)}
	}
	input := unwrapInput(text)
	if b.cut || input == "" {
		return nil // a cut wrapper has no usable input
	}
	fields["delta"], fields["call_id"] = input, b.id
	return []sse.Event{w.part(b, "response.custom_tool_call_input.delta", fields)}
}

// close completes the item. A tool call cut by the token limit is listed as
// incomplete in the final response only: Codex runs every call that is reported as
// done.
func (w *responsesWriter) close(b *outBlock) []sse.Event {
	text, status := b.data.String(), "completed"
	if b.cut {
		status = "incomplete"
	}
	item := responsesItem(b, status, text, w.hints)
	w.reply.Output = append(w.reply.Output, item)
	var out []sse.Event
	switch {
	case b.kind == "text":
		out = append(out,
			w.part(b, "response.output_text.done", map[string]any{"text": text, "logprobs": []any{}}),
			w.part(b, "response.content_part.done", map[string]any{"part": outputText(text)}))
	case b.kind == "thinking":
		out = append(out,
			w.part(b, "response.reasoning_summary_text.done", map[string]any{"text": text}),
			w.part(b, "response.reasoning_summary_part.done", map[string]any{"part": summaryText(text)}))
	case b.cut:
		return nil
	case w.whole(b.name):
		out = append(out, w.part(b, "response.custom_tool_call_input.done", map[string]any{"input": item["input"]}))
	default:
		out = append(out, w.part(b, "response.function_call_arguments.done", map[string]any{
			"name": item["name"], "arguments": text,
		}))
	}
	return append(out, w.event("response.output_item.done", map[string]any{"output_index": b.index, "item": item}))
}

func (w *responsesWriter) finish(reason string, _ bool, usage *wireUsage) []sse.Event {
	name := w.reply.end(reason, usage)
	return []sse.Event{w.event(name, map[string]any{"response": w.reply})}
}

func (w *responsesWriter) fail(cause error) sse.Event {
	return responsesFailure(w.reply, cause, w.sequence)
}

// responsesFailure is the event that ends a broken Responses stream. Codex ignores
// a top-level error event with an unknown code, but retries after response.failed.
func responsesFailure(reply responsesReply, cause error, sequence int) sse.Event {
	reply.Status, reply.Output = "failed", []any{}
	reply.Error = map[string]string{"code": "server_error", "message": failureMessage(cause)}
	return jsonEvent("response.failed", map[string]any{
		"type": "response.failed", "sequence_number": sequence, "response": reply,
	})
}
