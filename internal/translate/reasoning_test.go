package translate

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// signature has spacing and key order that re-encoding would change.
const signature = `{ "google" : {"thought_signature":"a<b>&c\u0041", "n":12345678901234567890} }`

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func newTestCache(maxBytes int) (*ReasoningCache, *clock) {
	k := &clock{t: time.Unix(1000, 0)}
	return NewReasoningCache(time.Hour, maxBytes, k.now), k
}

// toolMessage is an assistant message with one call per ID.
func toolMessage(reasoning string, ids ...string) []byte {
	calls := make([]string, len(ids))
	for i, id := range ids {
		calls[i] = fmt.Sprintf(`{"id":%q,"type":"function","function":{"name":"f","arguments":"{}"}}`, id)
	}
	if reasoning != "" {
		reasoning = fmt.Sprintf(`"reasoning_content":%q,`, reasoning)
	}
	return fmt.Appendf(nil, `{"role":"assistant",%s"tool_calls":[%s]}`, reasoning, strings.Join(calls, ","))
}

func toolRequest(ids ...string) []byte {
	return fmt.Appendf(nil, `{"model":"m","messages":[%s]}`, toolMessage("", ids...))
}

// restored returns the reasoning the cache adds to a call with this ID.
func restored(t *testing.T, c *ReasoningCache, provider, id string) string {
	t.Helper()
	var v struct {
		Messages []struct {
			ReasoningContent string `json:"reasoning_content"`
		}
	}
	if err := json.Unmarshal(c.Restore(provider, toolRequest(id)), &v); err != nil {
		t.Fatal(err)
	}
	return v.Messages[0].ReasoningContent
}

func TestReasoningRestore(t *testing.T) {
	c, _ := newTestCache(1 << 20)
	c.Capture("p1", []byte(`{"role":"assistant","content":null,"reasoning_content":"think \u003c1\u003e","tool_calls":[`+
		`{"id":"a","type":"function","function":{"name":"f","arguments":"{}"},"extra_content":`+signature+`},`+
		`{"id":"b","type":"function","function":{"name":"g","arguments":"{}"}}]}`))

	const head = `{ "z":1, "seed":12345678901234567890,"messages":[{"role":"user","content":"hi"},`
	const request = head + `{"x_unknown":true,"role":"assistant","tool_calls":[{"id":"a","function":{}},{"id":"b"}]},` +
		`{"role":"tool","tool_call_id":"a","content":"ok"}],"last":{"b":2,"a":1}}`
	want := head + `{"x_unknown":true,"role":"assistant","tool_calls":[{"id":"a","function":{},"extra_content":` + signature + `},{"id":"b"}]` +
		`,"reasoning_content":"think \u003c1\u003e"},` +
		`{"role":"tool","tool_call_id":"a","content":"ok"}],"last":{"b":2,"a":1}}`
	if got := c.Restore("p1", []byte(request)); string(got) != want {
		t.Errorf("Restore:\n got %s\nwant %s", got, want)
	}
}

func TestReasoningUnchanged(t *testing.T) {
	c, _ := newTestCache(1 << 20)
	c.Capture("p1", []byte(`{"role":"assistant","reasoning_content":"r","tool_calls":[{"id":"a","extra_content":{"k":1}}]}`))
	c.Capture("p1", toolMessage("r", "")) // no ID, not stored
	for name, request := range map[string]string{
		"no tool calls":     `{"messages":[ {"role":"assistant","content":"x"} ]}`,
		"unknown id":        string(toolRequest("zz")),
		"empty id":          string(toolRequest("")),
		"user role":         `{"messages":[{"role":"user","tool_calls":[{"id":"a"}]}]}`,
		"already set":       `{"messages":[{"role":"assistant","reasoning_content":"mine","tool_calls":[{"id":"a","extra_content":{"k":2}}]}]}`,
		"no messages":       `{"model":"m"}`,
		"messages scalar":   `{"messages":1}`,
		"odd messages":      `{"messages":[1,null,"x",{"role":1},{"role":"assistant","tool_calls":1},{"role":"assistant","tool_calls":[1,{"id":2}]}]}`,
		"not an object":     `[1]`,
		"truncated":         `{"messages":[`,
		"empty":             ``,
		"trailing garbage":  `{} x`,
		"provider mismatch": "",
	} {
		provider := "p1"
		if name == "provider mismatch" {
			provider, request = "p2", string(toolRequest("a"))
		}
		in := []byte(request)
		got := c.Restore(provider, in)
		if !bytes.Equal(got, in) || len(in) > 0 && &got[0] != &in[0] {
			t.Errorf("%s: got %s", name, got)
		}
	}
	for _, bad := range []string{``, `x`, `[]`, `null`, `{"tool_calls":1}`, `{"tool_calls":[1]}`, `{"tool_calls":[{"id":5}]}`} {
		c.Capture("p1", []byte(bad))
	}
}

func TestReasoningEmptyFieldsAreFilled(t *testing.T) {
	c, _ := newTestCache(1 << 20)
	c.Capture("p1", []byte(`{"reasoning_content":"r","tool_calls":[{"id":"a","extra_content":{"k":1}}]}`))
	got := c.Restore("p1", []byte(`{"messages":[{"role":"assistant","reasoning_content":"","tool_calls":[{"id":"a","extra_content":null}]}]}`))
	want := `{"messages":[{"role":"assistant","reasoning_content":"r","tool_calls":[{"id":"a","extra_content":{"k":1}}]}]}`
	if string(got) != want {
		t.Errorf("got %s", got)
	}
}

func TestReasoningFieldName(t *testing.T) {
	c, _ := newTestCache(1 << 20)
	c.Capture("p1", []byte(`{"reasoning":"r","tool_calls":[{"id":"a"}]}`))
	c.Capture("p1", []byte(`{"reasoning":{"effort":1},"tool_calls":[{"id":"b"}]}`))
	got := string(c.Restore("p1", toolRequest("a")))
	if !strings.Contains(got, `"reasoning":"r"`) || strings.Contains(got, "reasoning_content") {
		t.Errorf("got %s", got)
	}
	if in := toolRequest("b"); !bytes.Equal(c.Restore("p1", in), in) {
		t.Error("restored a reasoning object")
	}
}

func TestReasoningKeyIsUnambiguous(t *testing.T) {
	c, _ := newTestCache(1 << 20)
	c.Capture("a:b", toolMessage("r", "c"))
	if got := restored(t, c, "a", "b:c"); got != "" {
		t.Errorf("got %q", got)
	}
}

// The reasoning of a message comes from its first call with a match.
func TestReasoningFirstMatch(t *testing.T) {
	c, _ := newTestCache(1 << 20)
	c.Capture("p1", toolMessage("one", "a"))
	c.Capture("p1", toolMessage("two", "b"))
	got := c.Restore("p1", toolRequest("zz", "b", "a"))
	if !bytes.Contains(got, []byte(`"reasoning_content":"two"`)) {
		t.Errorf("got %s", got)
	}
}

func TestReasoningExpiry(t *testing.T) {
	c, k := newTestCache(1 << 20)
	c.Capture("p1", toolMessage("r", "a"))
	c.Capture("p1", toolMessage("s", "b"))
	k.t = k.t.Add(time.Hour - time.Second)
	if restored(t, c, "p1", "a") != "r" {
		t.Fatal("expired too early")
	}
	c.Capture("p1", toolMessage("r2", "a")) // replaces and renews
	k.t = k.t.Add(time.Second)
	if got := restored(t, c, "p1", "b"); got != "" { // restoring did not renew
		t.Errorf("b = %q after an hour", got)
	}
	if got := restored(t, c, "p1", "a"); got != "r2" {
		t.Errorf("a = %q", got)
	}
	k.t = k.t.Add(time.Hour)
	c.Capture("p1", toolMessage("t", "c")) // insertion drops what expired
	if len(c.entries) != 1 {
		t.Errorf("%d entries", len(c.entries))
	}
}

func TestReasoningCapacity(t *testing.T) {
	text := strings.Repeat("x", 1000)
	c, _ := newTestCache(3 * (1000 + 2*entryCost))
	for _, id := range []string{"a", "b", "c", "d"} {
		c.Capture("p1", toolMessage(text, id))
	}
	if restored(t, c, "p1", "a") != "" || restored(t, c, "p1", "b") != text || restored(t, c, "p1", "d") != text {
		t.Error("the oldest entry must be the one dropped")
	}
	c.Capture("p1", toolMessage(strings.Repeat("y", c.maxBytes), "e"))
	if restored(t, c, "p1", "e") != "" || restored(t, c, "p1", "b") != text {
		t.Error("an entry over the limit must be left out without dropping others")
	}
}

// The reasoning of a message is counted once, and released with its last call.
func TestReasoningAccounting(t *testing.T) {
	c, k := newTestCache(1 << 20)
	text := strings.Repeat("x", 1000)
	c.Capture("p1", toolMessage(text, "a", "b", "c"))
	if c.size < 1000 || c.size >= 2000 {
		t.Fatalf("size = %d", c.size)
	}
	c.Capture("p1", toolMessage("", "a")) // nothing to keep removes the entry
	c.Capture("p1", toolMessage(text, "b"))
	c.Capture("p1", toolMessage("new", "b"))
	k.t = k.t.Add(time.Hour)
	for _, id := range []string{"a", "b", "c"} {
		restored(t, c, "p1", id)
	}
	if c.size != 0 || len(c.entries) != 0 || c.order.Len() != 0 {
		t.Errorf("size = %d, entries = %d, order = %d", c.size, len(c.entries), c.order.Len())
	}
}

func TestReasoningConcurrent(t *testing.T) {
	c := NewReasoningCache(time.Millisecond, 4000, time.Now)
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			for j := range 200 {
				id := fmt.Sprint((i + j) % 5)
				c.Capture("p", toolMessage("r", id, "x"))
				c.Restore("p", toolRequest(id))
				w := c.Watch("p")
				w.Push(dataEvents(`{"choices":[{"delta":{"reasoning_content":"r","tool_calls":[{"index":0,"id":"w"}]}}]}`)[0])
				w.Finish()
			}
		})
	}
	wg.Wait()
}

func watch(c *ReasoningCache, chunks ...string) *Watcher {
	w := c.Watch("p1")
	for _, e := range dataEvents(chunks...) {
		w.Push(e)
	}
	return w
}

func delta(body string) string { return `{"choices":[{"index":0,"delta":{` + body + `}}]}` }

func TestReasoningWatch(t *testing.T) {
	const sigB = `{"sig": "B"}`
	for name, chunks := range map[string][]string{
		"by index, interleaved": {
			delta(`"role":"assistant","reasoning_content":"thi"`),
			delta(`"reasoning_content":"nk","tool_calls":[{"index":0,"id":"a","function":{"name":"f","arguments":"{"}}]`),
			delta(`"tool_calls":[{"index":1,"id":"b","function":{"name":"f","arguments":""}}]`),
			delta(`"tool_calls":[{"index":0,"function":{"arguments":"}"},"extra_content":` + signature + `}]`),
			delta(`"tool_calls":[{"index":1,"extra_content":` + sigB + `}]`),
			`not json`, `{"choices":[],"usage":{}}`, `[DONE]`,
		},
		"without index": {
			delta(`"reasoning_content":"think","tool_calls":[{"id":"a","function":{"name":"f","arguments":"{"}}]`),
			delta(`"tool_calls":[{"function":{"arguments":"}"},"extra_content":` + signature + `}]`),
			delta(`"tool_calls":[{"id":"b","function":{"name":"f","arguments":"{}"}}]`),
			delta(`"tool_calls":[{"id":"a","extra_content":null}]`),
			delta(`"tool_calls":[{"id":"b","extra_content":` + sigB + `}]`),
		},
		"same index": {
			delta(`"reasoning_content":"think","tool_calls":[{"index":0,"id":"a","function":{"name":"f"},"extra_content":` + signature + `}]`),
			delta(`"tool_calls":[{"index":0,"id":"b","function":{"name":"g"},"extra_content":` + sigB + `}]`),
		},
	} {
		c, _ := newTestCache(1 << 20)
		w := watch(c, chunks...)
		if len(c.entries) != 0 {
			t.Errorf("%s: stored before Finish", name)
		}
		w.Finish()
		size := c.size
		w.Finish()
		w.Push(dataEvents(delta(`"reasoning_content":"late"`))[0])
		if c.size != size {
			t.Errorf("%s: Finish is not idempotent", name)
		}
		got := string(c.Restore("p1", toolRequest("a", "b")))
		for _, want := range []string{`"extra_content":` + signature, `"extra_content":` + sigB, `"reasoning_content":"think"`} {
			if !strings.Contains(got, want) {
				t.Errorf("%s: %s lacks %s", name, got, want)
			}
		}
		if strings.Index(got, signature) > strings.Index(got, sigB) {
			t.Errorf("%s: signatures swapped: %s", name, got)
		}
	}
}

func TestReasoningWatchWithoutIDs(t *testing.T) {
	c, _ := newTestCache(1 << 20)
	watch(c, delta(`"reasoning_content":"r"`)).Finish()
	watch(c, delta(`"reasoning_content":"r","tool_calls":[{"index":0,"function":{"name":"f"}}]`)).Finish()
	if len(c.entries) != 0 || c.size != 0 {
		t.Errorf("%d entries, size %d", len(c.entries), c.size)
	}
}

func TestReasoningWatchLimit(t *testing.T) {
	c, _ := newTestCache(2000)
	long := strings.Repeat("x", 900)
	w := watch(c, delta(`"tool_calls":[{"index":0,"id":"a"}]`),
		delta(`"reasoning_content":"`+long+`"`), delta(`"reasoning_content":"`+long+`"`), delta(`"reasoning_content":"`+long+`"`))
	if w.reasoningContent.Len() != 0 || w.calls != nil {
		t.Error("memory was not released")
	}
	w.Finish()
	if len(c.entries) != 0 {
		t.Error("stored a partial message")
	}
}

// Without an index and an ID a fragment that repeats the name may be another call,
// so it must not replace what the first one has.
func TestReasoningWatchKeepsFirstExtra(t *testing.T) {
	c, _ := newTestCache(1 << 20)
	watch(c,
		delta(`"tool_calls":[{"id":"a","function":{"name":"f","arguments":"{}"},"extra_content":{"k":1}}]`),
		delta(`"tool_calls":[{"function":{"name":"f"},"extra_content":{"k":2}}]`),
	).Finish()
	if got := string(c.Restore("p1", toolRequest("a"))); !strings.Contains(got, `"extra_content":{"k":1}`) {
		t.Errorf("got %s", got)
	}
}

func TestReasoningPartialEviction(t *testing.T) {
	text := strings.Repeat("x", 1000)
	c, _ := newTestCache(1000 + 4*(entryCost+10))
	c.Capture("p1", toolMessage(text, "a", "b", "c"))
	c.Capture("p1", toolMessage("y", "d"))
	c.Capture("p1", toolMessage("z", "e"))
	if restored(t, c, "p1", "a") != "" {
		t.Error("a was not evicted")
	}
	for _, id := range []string{"b", "c"} {
		if restored(t, c, "p1", id) != text {
			t.Errorf("%s lost the shared reasoning", id)
		}
	}
	// Four entries with keys of three bytes, the shared text once, two short ones.
	if want := 4*(entryCost+3) + len(`""`) + len(text) + 2*len(`"y"`); c.size != want {
		t.Errorf("size = %d, want %d", c.size, want)
	}
}

func TestReasoningEvictionAfterRecapture(t *testing.T) {
	text := strings.Repeat("x", 1000)
	c, _ := newTestCache(2 * (1000 + 2*entryCost))
	c.Capture("p1", toolMessage(text, "a"))
	c.Capture("p1", toolMessage(text, "b"))
	c.Capture("p1", toolMessage(text, "a")) // now newer than b
	c.Capture("p1", toolMessage(text, "c"))
	if restored(t, c, "p1", "b") != "" || restored(t, c, "p1", "a") != text || restored(t, c, "p1", "c") != text {
		t.Error("b must be the one dropped")
	}
}

func TestReasoningCopiesInput(t *testing.T) {
	c, _ := newTestCache(1 << 20)
	message := []byte(`{"reasoning_content":"secret","tool_calls":[{"id":"a","extra_content":{"k":"one"}}]}`)
	c.Capture("p1", message)
	clear(message)

	w := c.Watch("p1")
	e := dataEvents(delta(`"reasoning_content":"secret","tool_calls":[{"index":0,"id":"b","extra_content":{"k":"one"}}]`))[0]
	w.Push(e)
	clear(e.Data)
	w.Finish()

	for _, id := range []string{"a", "b"} {
		got := string(c.Restore("p1", toolRequest(id)))
		if !strings.Contains(got, `"reasoning_content":"secret"`) || !strings.Contains(got, `"extra_content":{"k":"one"}`) {
			t.Errorf("%s: got %s", id, got)
		}
	}
}

// DeepSeek refuses calls without the field, but takes an empty one.
func TestBlankReasoning(t *testing.T) {
	for _, c := range []struct{ name, in, want string }{
		{"missing", `{"x":1.0,"messages":[{"role":"assistant","content":null,"tool_calls":[{"id":"a"}]}]}`,
			`{"x":1.0,"messages":[{"role":"assistant","content":null,"tool_calls":[{"id":"a"}],"reasoning_content":""}]}`},
		{"null", `{"messages":[{"role":"assistant","reasoning_content":null,"tool_calls":[{"id":"a"}]}]}`,
			`{"messages":[{"role":"assistant","reasoning_content":"","tool_calls":[{"id":"a"}]}]}`},
		{"present", `{"messages":[ {"role":"assistant","reasoning_content":"r","tool_calls":[{"id":"a"}]}]}`, ""},
		{"empty", `{"messages":[ {"role":"assistant","reasoning_content":"","tool_calls":[{"id":"a"}]}]}`, ""},
		{"no calls", `{"messages":[ {"role":"assistant","content":"x"},{"role":"assistant","tool_calls":[]},{"role":"user","tool_calls":[{}]}]}`, ""},
		{"no JSON", `{"messages":`, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.want == "" {
				c.want = c.in
			}
			if got := string(BlankReasoning([]byte(c.in))); got != c.want {
				t.Errorf("got  %s\nwant %s", got, c.want)
			}
		})
	}
}
