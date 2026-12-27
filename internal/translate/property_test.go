package translate

import (
	"encoding/json"
	"errors"
	"math/rand/v2"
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
	for range 1000 {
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
	if normal < 100 {
		t.Errorf("only %d streams ended normally, the generator is too wild", normal)
	}
}

func TestRandomStreams(t *testing.T) {
	checkRandomStreams(t, func() Stream { return NewStream(provider.Chat, provider.Messages, "main", Hints{}) },
		randomChat, func() streamCheck { return &messagesCheck{} })
}
