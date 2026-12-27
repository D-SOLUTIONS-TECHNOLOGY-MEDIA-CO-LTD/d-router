package translate

import (
	"encoding/json"
	"errors"
	"math/rand/v2"
	"strconv"
	"testing"

	"drouter/internal/provider"
	"drouter/internal/sse"
)

// streamCheck verifies the events of one stream while they arrive.
type streamCheck interface {
	// event returns a description of what is wrong, or "".
	event(e sse.Event) string
	// state reports whether content was seen and whether the stream has ended.
	state() (content, ended bool)
}

// messagesCheck requires one block at a time, with consecutive indices.
type messagesCheck struct {
	started, open, content, ended bool
	next                          int
}

func (c *messagesCheck) state() (bool, bool) { return c.content, c.ended }

func (c *messagesCheck) event(e sse.Event) string {
	var v struct {
		Type  string
		Index int
	}
	if json.Unmarshal(e.Data, &v) != nil || v.Type != e.Name {
		return "malformed event"
	}
	if c.ended {
		return "event after the end"
	}
	if v.Type == "error" {
		c.ended = true
		return ""
	}
	if c.started == (v.Type == "message_start") {
		return "message_start is not the first event"
	}
	switch v.Type {
	case "message_start":
		c.started = true
	case "content_block_start":
		if c.open || v.Index != c.next {
			return "block starts out of order"
		}
		c.open, c.content = true, true
	case "content_block_delta":
		if !c.open || v.Index != c.next {
			return "delta outside its block"
		}
	case "content_block_stop":
		if !c.open || v.Index != c.next {
			return "stop outside its block"
		}
		c.open = false
		c.next++
	case "message_delta":
		if c.open {
			return "message ends with an open block"
		}
	case "message_stop":
		c.ended = true
	default:
		return "unknown event"
	}
	return ""
}

func pick(r *rand.Rand, from []string) string { return from[r.IntN(len(from))] }

// randomChat returns chunks that are mostly valid.
func randomChat(r *rand.Rand) []string {
	var out []string
	for range r.IntN(10) {
		call := `{"index":` + pick(r, []string{"0", "0", "1", "2", "null"}) +
			`,"id":` + pick(r, []string{`"a"`, `"b"`, `""`, "null"}) +
			`,"function":{"name":` + pick(r, []string{`"f"`, `"g"`, `"patch"`, `""`, "null"}) +
			`,"arguments":` + pick(r, []string{`"{}"`, `"{\"a\":"`, `"1}"`, `" "`, `""`, "null", `"{\"input\":\"x\"}"`}) + `}}`
		out = append(out, pick(r, []string{
			chunkRole, chunkText, chunkText, "", `{"choices":[],"usage":{"prompt_tokens":3,"completion_tokens":2}}`,
			`{"choices":[{"delta":{"reasoning_content":"r"}}]}`, toolChunk(call), toolChunk(call), toolChunk(call), toolChunk(call),
		}))
		if r.IntN(60) == 0 {
			out = append(out, pick(r, []string{`{"error":{}}`, `x`, `{"choices":1}`}))
		}
	}
	if r.IntN(5) > 0 {
		out = append(out, `{"choices":[{"delta":{},"finish_reason":"`+
			pick(r, []string{"stop", "tool_calls", "length", "content_filter"})+`"}]}`)
	}
	if r.IntN(2) == 0 {
		out = append(out, "[DONE]")
	}
	return out
}

// checkRandomStreams feeds random upstream streams to a translator. Whatever comes
// in, the client must get well-formed events and exactly one end.
func checkRandomStreams(t *testing.T, create func() Stream, generate func(*rand.Rand) []string, newCheck func() streamCheck) {
	t.Helper()
	r := rand.New(rand.NewPCG(1, 2))
	normal := 0
	for range 150 {
		in := generate(r)
		s, check := create(), newCheck()
		take := func(events []sse.Event) {
			for _, e := range events {
				if problem := check.event(e); problem != "" {
					t.Fatalf("%s at %s\ninput: %q", problem, e.Data, in)
				}
			}
			if content, _ := check.state(); s.HasContent() != content {
				t.Fatalf("HasContent = %v, want %v\ninput: %q", s.HasContent(), content, in)
			}
		}
		var failed error
		for _, data := range in {
			events, err := s.Push(sse.Event{Data: []byte(data)})
			if err != nil && len(events) > 0 {
				t.Fatalf("events returned with an error\ninput: %q", in)
			}
			take(events)
			if failed = err; err != nil {
				break
			}
		}
		_, ended := check.state()
		if ended && failed == nil {
			normal++
		}
		if failed == nil && r.IntN(4) == 0 {
			failed = errors.New("private")
		}
		take(s.Finish(failed))
		if _, ended := check.state(); !ended {
			t.Fatalf("no end\ninput: %q", in)
		}
		take(s.Finish(nil))
		events, _ := s.Push(sse.Event{Data: []byte(chunkText)})
		take(events)
	}
	if normal < 30 {
		t.Errorf("only %d streams ended normally, the generator is too wild", normal)
	}
}

// responsesCheck requires one item at a time. An item may stay open only in a
// response that the token limit ended.
type responsesCheck struct {
	started, open, content, ended bool
	wasCut                        bool
	next, sequence                int
}

func (c *responsesCheck) state() (bool, bool) { return c.content, c.ended }

func (c *responsesCheck) event(e sse.Event) string {
	var v struct {
		Type           string
		SequenceNumber int  `json:"sequence_number"`
		OutputIndex    *int `json:"output_index"`
		Response       struct {
			Status            string
			Output            []struct{ Status string }
			IncompleteDetails struct{ Reason string } `json:"incomplete_details"`
		}
	}
	if json.Unmarshal(e.Data, &v) != nil || v.Type != e.Name {
		return "malformed event"
	}
	if c.ended {
		return "event after the end"
	}
	if v.SequenceNumber < c.sequence {
		return "sequence_number does not increase"
	}
	c.sequence = v.SequenceNumber + 1
	if v.Type == "response.failed" {
		c.ended = true
		return ""
	}
	if c.started == (v.Type == "response.created") {
		return "response.created is not the first event"
	}
	c.started = true
	if v.OutputIndex != nil && *v.OutputIndex != c.next {
		// The item before was cut without a done event.
		if !c.open || *v.OutputIndex != c.next+1 || v.Type != "response.output_item.added" {
			return "event outside its item"
		}
		c.next++
		c.open = false
		c.wasCut = true
	}
	switch v.Type {
	case "response.output_item.added":
		if c.open {
			return "item starts out of order"
		}
		c.open, c.content = true, true
	case "response.output_item.done":
		if !c.open {
			return "done without an open item"
		}
		c.open = false
		c.next++
	case "response.completed", "response.incomplete":
		c.ended = true
		if c.open {
			c.next++
			c.wasCut = true
		}
		if len(v.Response.Output) != c.next {
			return "output does not list all items"
		}
		if c.wasCut && v.Response.IncompleteDetails.Reason != "max_output_tokens" {
			return "item left open"
		}
	default:
		if v.OutputIndex != nil && !c.open {
			return "event outside its item"
		}
	}
	return ""
}

// chatCheck requires consecutive tool indexes, one finish_reason and [DONE].
type chatCheck struct {
	started, finished, content, ended bool
	tools                             int
}

func (c *chatCheck) state() (bool, bool) { return c.content, c.ended }

func (c *chatCheck) event(e sse.Event) string {
	if c.ended {
		return "event after the end"
	}
	if string(e.Data) == "[DONE]" {
		c.ended = true
		if !c.finished {
			return "[DONE] without a finish_reason"
		}
		return ""
	}
	var v struct {
		Error   json.RawMessage
		Choices []struct {
			Delta struct {
				Role, Content    string
				ReasoningContent string `json:"reasoning_content"`
				ToolCalls        []struct {
					Index int
					ID    string
				} `json:"tool_calls"`
			}
			FinishReason string `json:"finish_reason"`
		}
	}
	if json.Unmarshal(e.Data, &v) != nil || e.Name != "" {
		return "malformed event"
	}
	if v.Error != nil {
		c.ended = true
		return ""
	}
	for _, choice := range v.Choices {
		if c.finished || c.started == (choice.Delta.Role != "") {
			return "chunk out of order"
		}
		c.started = true
		c.finished = choice.FinishReason != ""
		if choice.Delta.Content+choice.Delta.ReasoningContent != "" {
			c.content = true
		}
		for _, call := range choice.Delta.ToolCalls {
			c.content = true
			if call.ID != "" {
				if call.Index != c.tools {
					return "tool index is not consecutive"
				}
				c.tools++
			}
			if call.Index >= c.tools {
				return "arguments before their call"
			}
		}
	}
	return ""
}

// randomMessages returns events that are mostly valid.
func randomMessages(r *rand.Rand) []string {
	out := []string{`{"type":"message_start","message":{"usage":{"input_tokens":3}}}`, `{"type":"ping"}`}
	for i := range r.IntN(6) {
		index := strconv.Itoa(i)
		if r.IntN(40) == 0 {
			index = "0"
		}
		block := pick(r, []string{`{"type":"text","text":""}`, `{"type":"thinking","thinking":""}`, `{"type":"redacted_thinking"}`,
			`{"type":"tool_use","id":"a` + index + `","name":"f","input":{}}`, `{"type":"tool_use","id":"b` + index + `","name":"patch","input":{}}`})
		out = append(out, `{"type":"content_block_start","index":`+index+`,"content_block":`+block+`}`)
		partial := []string{`""`, `" "`}
		if r.IntN(3) > 0 {
			partial = []string{`"{\"a\":"`, `"1}"`}
		}
		if r.IntN(12) == 0 {
			partial = partial[:1]
		}
		for _, p := range partial {
			out = append(out, `{"type":"content_block_delta","index":`+index+`,"delta":{"type":"x","text":"t","thinking":"h","partial_json":`+p+`}}`)
		}
		if r.IntN(20) > 0 {
			out = append(out, `{"type":"content_block_stop","index":`+index+`}`)
		}
	}
	if r.IntN(40) == 0 {
		out = append(out, pick(r, []string{`{"type":"error","error":{}}`, `x`, `{"type":"content_block_delta","index":99}`}))
	}
	if r.IntN(6) > 0 {
		out = append(out, `{"type":"message_delta","delta":{"stop_reason":"`+
			pick(r, []string{"end_turn", "tool_use", "max_tokens", "refusal"})+`"},"usage":{"output_tokens":2}}`)
	}
	if r.IntN(3) > 0 {
		out = append(out, `{"type":"message_stop"}`)
	}
	return out
}

func TestRandomStreams(t *testing.T) {
	hints := Hints{CustomTools: map[string]bool{"patch": true}}
	for _, c := range []struct {
		upstream, client provider.Format
		generate         func(*rand.Rand) []string
		check            func() streamCheck
	}{
		{provider.Chat, provider.Messages, randomChat, func() streamCheck { return &messagesCheck{} }},
		{provider.Chat, provider.Responses, randomChat, func() streamCheck { return &responsesCheck{} }},
		{provider.Messages, provider.Chat, randomMessages, func() streamCheck { return &chatCheck{} }},
		{provider.Messages, provider.Responses, randomMessages, func() streamCheck { return &responsesCheck{} }},
	} {
		t.Run(string(c.upstream)+" to "+string(c.client), func(t *testing.T) {
			checkRandomStreams(t, func() Stream { return NewStream(c.upstream, c.client, "main", hints) }, c.generate, c.check)
		})
	}
}
