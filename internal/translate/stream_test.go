package translate

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"drouter/internal/provider"
	"drouter/internal/sse"
)

func readEvents(t *testing.T, b []byte) []sse.Event {
	t.Helper()
	var events []sse.Event
	r := sse.NewReader(bytes.NewReader(b))
	for {
		e, err := r.Next()
		if err == io.EOF {
			return events
		}
		if err != nil {
			t.Fatal(err)
		}
		events = append(events, e)
	}
}

func dataEvents(data ...string) []sse.Event {
	events := make([]sse.Event, len(data))
	for i, d := range data {
		events[i] = sse.Event{Data: []byte(d)}
	}
	return events
}

// named builds events whose name repeats the type in the data, as Messages and
// Responses streams do.
func named(data ...string) []sse.Event {
	events := dataEvents(data...)
	for i := range events {
		var v struct{ Type string }
		_ = json.Unmarshal(events[i].Data, &v)
		events[i].Name = v.Type
	}
	return events
}

func pushAll(t *testing.T, s Stream, events []sse.Event) []sse.Event {
	t.Helper()
	var out []sse.Event
	for _, e := range events {
		got, err := s.Push(e)
		if err != nil {
			t.Fatalf("Push(%s): %v", e.Data, err)
		}
		out = append(out, got...)
	}
	return out
}

func names(events []sse.Event) string {
	list := make([]string, len(events))
	for i, e := range events {
		list[i] = e.Name
	}
	return strings.Join(list, " ")
}

func dump(events []sse.Event) string {
	var b strings.Builder
	for _, e := range events {
		_ = sse.Write(&b, e)
	}
	return b.String()
}

// normalizeID checks the random message ID and replaces it with msg_X.
func normalizeID(t *testing.T, v any) any {
	t.Helper()
	m, _ := v.(map[string]any)
	if inner, ok := m["message"].(map[string]any); ok {
		m = inner
	}
	if m["type"] == "message" {
		if id, _ := m["id"].(string); !strings.HasPrefix(id, "msg_") || len(id) < 20 {
			t.Errorf("message id = %q", id)
		}
		m["id"] = "msg_X"
	}
	return v
}

func fixture(t *testing.T, parts ...string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(append([]string{"testdata"}, parts...)...))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func chatToMessagesStream() Stream {
	return NewStream(provider.Chat, provider.Messages, "main", Hints{})
}

func TestChatToMessagesStream(t *testing.T) {
	usage := map[string]Usage{
		"text": {100, 7}, "length": {3, 1}, "tool_fragments": {5, 6}, "interleaved_tools": {5, 6},
		"tool_no_arguments": {5, 6}, "text_then_tool": {5, 6}, "reasoning": {5, 6}, "empty": {5, 0},
	}
	for name, wantUsage := range usage {
		t.Run(name, func(t *testing.T) {
			in := readEvents(t, fixture(t, "chat_to_messages_stream", name+".in.sse"))
			want := readEvents(t, fixture(t, "chat_to_messages_stream", name+".want.sse"))
			s := chatToMessagesStream()
			got := pushAll(t, s, in)
			if len(got) != len(want) {
				t.Fatalf("got:\n%s", dump(got))
			}
			for i := range want {
				if got[i].Name != want[i].Name ||
					!reflect.DeepEqual(normalizeID(t, decode(t, got[i].Data)), decode(t, want[i].Data)) {
					t.Errorf("event %d = %s %s\nwant %s", i, got[i].Name, got[i].Data, want[i].Data)
				}
			}
			if s.Usage() != wantUsage {
				t.Errorf("Usage = %+v, want %+v", s.Usage(), wantUsage)
			}
			if s.HasContent() != (name != "empty") {
				t.Errorf("HasContent = %v", s.HasContent())
			}
			if more := s.Finish(nil); more != nil {
				t.Errorf("Finish after [DONE] = %s", dump(more))
			}
			if more := s.Finish(io.ErrUnexpectedEOF); more != nil {
				t.Errorf("Finish(err) after [DONE] = %s", dump(more))
			}
			if more, err := s.Push(in[0]); more != nil || err != nil {
				t.Errorf("Push after [DONE] = %s, %v", dump(more), err)
			}
		})
	}
}

const (
	chunkRole = `{"choices":[{"index":0,"delta":{"role":"assistant","content":""},"finish_reason":null}]}`
	chunkText = `{"choices":[{"index":0,"delta":{"content":"hi"}}]}`
	chunkStop = `{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`
)

func toolChunk(call string) string {
	return `{"choices":[{"index":0,"delta":{"tool_calls":[` + call + `]}}]}`
}

// checkErrorEvent checks for one generic error event in the client format.
func checkErrorEvent(t *testing.T, what string, format provider.Format, events []sse.Event) {
	t.Helper()
	if len(events) != 1 {
		t.Fatalf("%s: got %d events, want one error:\n%s", what, len(events), dump(events))
	}
	var v struct {
		Type     string
		Error    struct{ Type, Message string }
		Response struct {
			ID, Object, Status string
			Error              struct{ Code, Message string }
		}
	}
	if err := json.Unmarshal(events[0].Data, &v); err != nil {
		t.Fatal(err)
	}
	var ok bool
	switch format {
	case provider.Messages:
		ok = events[0].Name == "error" && v.Type == "error" && v.Error.Type == "api_error" && v.Error.Message != ""
	case provider.Responses:
		r := v.Response
		ok = events[0].Name == "response.failed" && v.Type == "response.failed" && r.ID != "" &&
			r.Object == "response" && r.Status == "failed" && r.Error.Code == "server_error" && r.Error.Message != ""
	case provider.Chat:
		ok = events[0].Name == "" && v.Error.Type == "server_error" && v.Error.Message != ""
	}
	if !ok || bytes.Contains(events[0].Data, []byte("private")) {
		t.Errorf("%s: event = %s %s", what, events[0].Name, events[0].Data)
	}
}

func TestChatToMessagesBrokenStream(t *testing.T) {
	cause := errors.New("private detail")
	for name, c := range map[string]struct {
		chunks  []string
		cause   error
		content bool
	}{
		"nothing":              {nil, nil, false},
		"role only":            {[]string{chunkRole}, nil, false},
		"cut in text":          {[]string{chunkRole, chunkText}, nil, true},
		"read error":           {[]string{chunkText}, cause, true},
		"read error after end": {[]string{chunkText, chunkStop}, cause, true},
	} {
		s := chatToMessagesStream()
		pushAll(t, s, dataEvents(c.chunks...))
		if s.HasContent() != c.content {
			t.Errorf("%s: HasContent = %v", name, s.HasContent())
		}
		checkErrorEvent(t, name, provider.Messages, s.Finish(c.cause))
		if again := s.Finish(nil); again != nil {
			t.Errorf("%s: second Finish = %s", name, dump(again))
		}
	}
}

func TestChatToMessagesHoldsStart(t *testing.T) {
	s := chatToMessagesStream()
	if got := pushAll(t, s, dataEvents(chunkRole)); got != nil || s.HasContent() {
		t.Fatalf("before content: HasContent = %v, events:\n%s", s.HasContent(), dump(got))
	}
	got := pushAll(t, s, dataEvents(chunkText))
	if names(got) != "message_start content_block_start content_block_delta" || !s.HasContent() {
		t.Errorf("HasContent = %v, events:\n%s", s.HasContent(), dump(got))
	}
	if got := pushAll(t, s, dataEvents(chunkStop)); got != nil {
		t.Errorf("at finish_reason: %s", dump(got))
	}
	if got := s.Finish(nil); names(got) != "content_block_stop message_delta message_stop" {
		t.Errorf("Finish = %s", dump(got))
	}
}

func TestStopReasons(t *testing.T) {
	call := toolChunk(`{"index":0,"id":"c","function":{"name":"f","arguments":"{}"}}`)
	for _, c := range []struct{ first, finish, want string }{
		{chunkText, "stop", "end_turn"},
		{chunkText, "length", "max_tokens"},
		{chunkText, "content_filter", "refusal"},
		{chunkText, "made_up", "end_turn"},
		{chunkText, "tool_calls", "end_turn"},
		{toolChunk(`{"index":0,"function":{"arguments":" "}}`), "tool_calls", "end_turn"},
		{call, "tool_calls", "tool_use"},
		{call, "function_call", "tool_use"},
		{call, "stop", "tool_use"},
		{call, "length", "max_tokens"},
	} {
		s := chatToMessagesStream()
		got := pushAll(t, s, dataEvents(c.first,
			`{"choices":[{"delta":{},"finish_reason":"`+c.finish+`"}]}`, "[DONE]"))
		if !strings.Contains(dump(got), `"stop_reason":"`+c.want+`"`) {
			t.Errorf("%s: want %s, got:\n%s", c.finish, c.want, dump(got))
		}
	}
	// [DONE] alone also ends a stream.
	if got := pushAll(t, chatToMessagesStream(), dataEvents(chunkText, "[DONE]")); !strings.Contains(dump(got), `"end_turn"`) {
		t.Errorf("[DONE] only: %s", dump(got))
	}
}

type gotTool struct{ ID, Name, Input string }

// tools rebuilds the tool calls and checks that blocks are strictly sequential.
func tools(t *testing.T, events []sse.Event) []gotTool {
	t.Helper()
	var out []gotTool
	open, next := false, 0
	for _, e := range events {
		var v struct {
			Type         string
			Index        int
			ContentBlock struct{ Type, ID, Name string } `json:"content_block"`
			Delta        struct {
				PartialJSON string `json:"partial_json"`
			}
		}
		if err := json.Unmarshal(e.Data, &v); err != nil {
			t.Fatal(err)
		}
		switch v.Type {
		case "content_block_start":
			if open || v.Index != next {
				t.Fatalf("block %d out of order:\n%s", v.Index, dump(events))
			}
			open = true
			if v.ContentBlock.Type == "tool_use" {
				out = append(out, gotTool{v.ContentBlock.ID, v.ContentBlock.Name, ""})
			}
		case "content_block_delta":
			if !open || v.Index != next {
				t.Fatalf("delta %d out of order:\n%s", v.Index, dump(events))
			}
			if v.Delta.PartialJSON != "" {
				out[len(out)-1].Input += v.Delta.PartialJSON
			}
		case "content_block_stop":
			open = false
			next++
		}
	}
	return out
}

func TestToolCallVariants(t *testing.T) {
	for name, c := range map[string]struct {
		calls []string
		want  []gotTool
	}{
		"late id and name": {
			[]string{`{"index":0,"function":{"arguments":"{\"a\""}}`, `{"index":0,"function":{"name":"f"}}`,
				`{"index":0,"id":"c1","function":{"arguments":":1}"}}`},
			[]gotTool{{"c1", "f", `{"a":1}`}}},
		"no id": {
			[]string{`{"index":0,"function":{"name":"f","arguments":"{}"}}`, `{"index":1,"function":{"name":"g"}}`},
			[]gotTool{{"toolu_", "f", `{}`}, {"toolu_", "g", `{}`}}},
		"no index": {
			[]string{`{"id":"c1","function":{"name":"f","arguments":"{\"a\":"}}`, `{"function":{"arguments":"1}"}}`,
				`{"id":"c2","function":{"name":"g","arguments":"{}"}}`},
			[]gotTool{{"c1", "f", `{"a":1}`}, {"c2", "g", `{}`}}},
		"whole calls sharing index 0": {
			[]string{`{"index":0,"id":"c1","function":{"name":"f","arguments":"{}"}}`,
				`{"index":0,"id":"c2","function":{"name":"f","arguments":"{\"b\":2}"}}`},
			[]gotTool{{"c1", "f", `{}`}, {"c2", "f", `{"b":2}`}}},
		"names differ, no ids": {
			[]string{`{"index":0,"function":{"name":"f","arguments":"{\"a\":1}"}}`,
				`{"index":0,"id":"","function":{"name":"g","arguments":"{\"b\":2}"}}`},
			[]gotTool{{"toolu_", "f", `{"a":1}`}, {"toolu_", "g", `{"b":2}`}}},
		"no index, only second has an id": {
			[]string{`{"function":{"name":"f","arguments":"{}"}}`, `{"id":"c2","function":{"name":"f","arguments":"{}"}}`},
			[]gotTool{{"toolu_", "f", `{}`}, {"c2", "f", `{}`}}},
		"same name, two complete calls": {
			[]string{`{"index":0,"function":{"name":"f","arguments":"{\"a\":1}"}}`,
				`{"index":0,"function":{"name":"f","arguments":"{\"a\":"}}`, `{"index":0,"function":{"arguments":"2}"}}`},
			[]gotTool{{"toolu_", "f", `{"a":1}`}, {"toolu_", "f", `{"a":2}`}}},
		"name repeated on every fragment": {
			[]string{`{"index":0,"function":{"name":"f","arguments":"{\"a\":{\"b\":\"}"}}`,
				`{"index":0,"function":{"name":"f","arguments":"\"}"}}`, `{"index":0,"function":{"name":"f","arguments":"}"}}`,
				`{"index":0,"function":{"name":"f","arguments":""}}`},
			[]gotTool{{"toolu_", "f", `{"a":{"b":"}"}}`}}},
		"name repeated, no index": {
			[]string{`{"function":{"name":"f","arguments":"{\"a\""}}`, `{"function":{"name":"f","arguments":":1}"}}`,
				`{"id":"c1","function":{"name":"f"}}`},
			[]gotTool{{"c1", "f", `{"a":1}`}}},
		"blank arguments": {
			[]string{`{"index":0,"id":"c1","function":{"name":"f","arguments":" "}}`},
			[]gotTool{{"c1", "f", `{}`}}},
		"blank fragments": {
			[]string{`{"index":0,"id":"c1","function":{"name":"f","arguments":" "}}`, `{"index":0,"function":{"arguments":"\n"}}`},
			[]gotTool{{"c1", "f", `{}`}}},
		"space before arguments": {
			[]string{`{"index":0,"id":"c1","function":{"name":"f","arguments":" "}}`, `{"index":0,"function":{"arguments":"{}"}}`},
			[]gotTool{{"c1", "f", ` {}`}}},
		"id and name repeated": {
			[]string{`{"index":0,"id":"c1","function":{"name":"f","arguments":"{"}}`,
				`{"index":0,"id":"c1","function":{"name":"f","arguments":"}"}}`},
			[]gotTool{{"c1", "f", `{}`}}},
		"blank entry": {
			[]string{`{"index":0,"id":"c1","function":{"name":"f","arguments":"{}"}}`, `{"index":1,"function":{"arguments":""}}`},
			[]gotTool{{"c1", "f", `{}`}}},
		"null arguments": {
			[]string{`{"index":0,"id":"c1","function":{"name":"f","arguments":null}}`},
			[]gotTool{{"c1", "f", `{}`}}},
	} {
		t.Run(name, func(t *testing.T) {
			s := chatToMessagesStream()
			var events []sse.Event
			for _, call := range c.calls {
				events = append(events, pushAll(t, s, dataEvents(toolChunk(call)))...)
			}
			events = append(events, pushAll(t, s, dataEvents(chunkStop, "[DONE]"))...)
			got := tools(t, events)
			seen := map[string]bool{}
			for i := range got {
				if seen[got[i].ID] {
					t.Errorf("duplicate id %q", got[i].ID)
				}
				seen[got[i].ID] = true
				if strings.HasPrefix(got[i].ID, "toolu_") && len(got[i].ID) > 20 {
					got[i].ID = "toolu_"
				}
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("tools = %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestTextAfterToolWaits(t *testing.T) {
	s := chatToMessagesStream()
	events := pushAll(t, s, dataEvents(
		toolChunk(`{"index":0,"id":"c1","function":{"name":"f","arguments":"{\"a\":"}}`), chunkText,
		toolChunk(`{"index":0,"function":{"arguments":"1}"}}`), chunkText, chunkStop, "[DONE]"))
	if got := tools(t, events); !reflect.DeepEqual(got, []gotTool{{"c1", "f", `{"a":1}`}}) {
		t.Errorf("tools = %+v", got)
	}
	if !strings.Contains(dump(events), `"text":"hihi"`) {
		t.Errorf("text lost:\n%s", dump(events))
	}
}

func TestToolWithoutNameFails(t *testing.T) {
	s := chatToMessagesStream()
	pushAll(t, s, dataEvents(toolChunk(`{"index":0,"id":"c","function":{"arguments":"{}"}}`), chunkStop))
	if s.HasContent() {
		t.Error("HasContent is true for a buffered tool")
	}
	got, err := s.Push(sse.Event{Data: []byte("[DONE]")})
	if err == nil || got != nil || s.HasContent() {
		t.Errorf("Push = %s, %v; HasContent = %v", dump(got), err, s.HasContent())
	}
	checkErrorEvent(t, "nameless", provider.Messages, s.Finish(err))
}

func TestInvalidStreamedArguments(t *testing.T) {
	for name, calls := range map[string][]string{
		"truncated":    {`{"index":0,"id":"c","function":{"name":"f","arguments":"{\"a\":"}}`},
		"not JSON":     {`{"index":0,"id":"c","function":{"name":"f","arguments":"{a}"}}`},
		"not object":   {`{"index":0,"id":"c","function":{"name":"f","arguments":"[1]"}}`},
		"trailing":     {`{"index":0,"id":"c","function":{"name":"f","arguments":"{}"}}`, `{"index":0,"function":{"arguments":"{}"}}`},
		"queued block": {`{"index":0,"id":"c","function":{"name":"f","arguments":"{}"}}`, `{"index":1,"id":"d","function":{"name":"g","arguments":"{"}}`},
	} {
		for _, finish := range []string{"tool_calls", "stop", "content_filter"} {
			chunks := []string{}
			for _, c := range calls {
				chunks = append(chunks, toolChunk(c))
			}
			chunks = append(chunks, `{"choices":[{"delta":{},"finish_reason":"`+finish+`"}]}`)

			s := chatToMessagesStream()
			pushAll(t, s, dataEvents(chunks...))
			got, err := s.Push(sse.Event{Data: []byte("[DONE]")})
			if err == nil || got != nil {
				t.Errorf("%s, %s: Push([DONE]) = %s, %v", name, finish, dump(got), err)
			}
			checkErrorEvent(t, name, provider.Messages, s.Finish(err))

			s = chatToMessagesStream()
			pushAll(t, s, dataEvents(chunks...))
			checkErrorEvent(t, name+" without [DONE]", provider.Messages, s.Finish(nil))
		}
	}
}

func TestStreamedCallCutByLength(t *testing.T) {
	const first = `{"index":0,"id":"c","function":{"name":"f","arguments":"{}"}}`
	const length = `{"choices":[{"delta":{},"finish_reason":"length"}]}`
	for name, c := range map[string]struct {
		calls []string
		want  []gotTool
	}{
		"open call": {[]string{`{"index":0,"id":"c","function":{"name":"f","arguments":"{\"a\":"}}`},
			[]gotTool{{"c", "f", `{"a":`}}},
		"queued call": {[]string{first, `{"index":1,"id":"d","function":{"name":"g","arguments":"{\"b"}}`},
			[]gotTool{{"c", "f", `{}`}, {"d", "g", `{"b`}}},
		"before the arguments": {[]string{first, `{"index":1,"id":"d","function":{"name":"g","arguments":""}}`},
			[]gotTool{{"c", "f", `{}`}, {"d", "g", ``}}},
		"interleaved calls": {[]string{`{"index":0,"id":"c","function":{"name":"f","arguments":"{"}}`,
			`{"index":1,"id":"d","function":{"name":"g","arguments":"{\"b"}}`, `{"index":0,"function":{"arguments":"\"a"}}`},
			[]gotTool{{"c", "f", `{"a`}, {"d", "g", `{"b`}}},
		"before the name": {[]string{first, `{"index":1,"id":"d"}`}, []gotTool{{"c", "f", `{}`}}},
	} {
		for _, last := range []string{"[DONE]", ""} {
			s := chatToMessagesStream()
			var events []sse.Event
			for _, call := range c.calls {
				events = append(events, pushAll(t, s, dataEvents(toolChunk(call)))...)
			}
			events = append(events, pushAll(t, s, dataEvents(length, last))...)
			events = append(events, s.Finish(nil)...)
			if got := tools(t, events); !reflect.DeepEqual(got, c.want) {
				t.Errorf("%s: tools = %+v, want %+v", name, got, c.want)
			}
			if !strings.HasSuffix(names(events), "content_block_stop message_delta message_stop") ||
				!strings.Contains(dump(events), `"stop_reason":"max_tokens"`) {
				t.Errorf("%s: want a normal end with max_tokens, got:\n%s", name, dump(events))
			}
		}
	}
}

func TestStreamPushErrors(t *testing.T) {
	bad := map[string]string{
		"error object": `{"error":{"message":"private","code":500}}`,
		"error string": `{"error":"private"}`,
		"not json":     `private`,
		"not object":   `["private"]`,
		"truncated":    `{"choices":[{"delta":{"content":"private`,
	}
	check := func(what string, s Stream, client provider.Format, data ...string) {
		t.Helper()
		last := len(data) - 1
		pushAll(t, s, dataEvents(data[:last]...))
		got, err := s.Push(sse.Event{Data: []byte(data[last])})
		if err == nil || got != nil || strings.Contains(err.Error(), "private") {
			t.Errorf("%s: Push = %s, %v", what, dump(got), err)
		}
		if got, again := s.Push(sse.Event{Data: []byte(chunkText)}); again == nil || got != nil || s.HasContent() {
			t.Errorf("%s: Push after an error = %s, %v", what, dump(got), again)
		}
		// Even without a cause, a failed stream never ends normally.
		checkErrorEvent(t, what, client, s.Finish(nil))
	}
	for name, data := range bad {
		check(name, chatToMessagesStream(), provider.Messages, data)
		for _, f := range []provider.Format{provider.Chat, provider.Messages, provider.Responses} {
			check(name+" same "+string(f), NewStream(f, f, "main", Hints{}), f, data)
		}
	}
	check("call with only an id", chatToMessagesStream(), provider.Messages,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"private"}]},"finish_reason":"stop"}]}`, "[DONE]")
	check("wrong type", chatToMessagesStream(), provider.Messages, `{"choices":"private"}`)
	check("unknown part", chatToMessagesStream(), provider.Messages, `{"choices":[{"delta":{"content":[{"type":"private"}]}}]}`)
	check("responses failed", NewStream(provider.Responses, provider.Responses, "main", Hints{}), provider.Responses,
		`{"type":"response.failed","response":{"status":"failed","error":{"code":"x","message":"private"}}}`)
	check("unsupported", NewStream("other", provider.Messages, "main", Hints{}), provider.Messages, chunkText)
}

func TestStreamBufferLimit(t *testing.T) {
	big := strings.Repeat("a", 6<<20)
	call := func(index string) string {
		return toolChunk(`{"index":` + index + `,"id":"c` + index + `","function":{"name":"f","arguments":"` + big + `"}}`)
	}
	for name, last := range map[string]string{"one call": "0", "queued call": "1"} {
		s := chatToMessagesStream()
		// Text that was passed on is not held and does not count.
		for range 3 {
			pushAll(t, s, dataEvents(`{"choices":[{"delta":{"content":"`+big+`"}}]}`))
		}
		pushAll(t, s, dataEvents(call("0"), call(last)))
		if _, err := s.Push(sse.Event{Data: []byte(call(last))}); err == nil {
			t.Errorf("%s: 18 MiB held without an error", name)
		}
	}
}

func TestStreamBlockLimit(t *testing.T) {
	s := chatToMessagesStream()
	pushAll(t, s, dataEvents(toolChunk(`{"index":0,"id":"c","function":{"name":"f","arguments":"{}"}}`)))
	// Tiny blocks behind an open one are limited too, and cheap to count.
	var chunk strings.Builder
	for i := range 1000 {
		fmt.Fprintf(&chunk, `,{"index":0,"delta":{"content":"a","reasoning_content":"%d"}}`, i)
	}
	event := sse.Event{Data: []byte(`{"choices":[` + chunk.String()[1:] + `]}`)}
	for range 100 {
		if _, err := s.Push(event); err != nil {
			return
		}
	}
	t.Error("200000 blocks held without an error")
}

func TestThinkingParts(t *testing.T) {
	const parts = `[{"type":"thinking","thinking":[{"type":"text","text":"a"}]},{"type":"reasoning","text":"b"},{"type":"text","text":"c"}]`
	want := `[{"type":"thinking","thinking":"ab","signature":""},{"type":"text","text":"c"}]`
	body, _, err := Response(provider.Chat, provider.Messages, []byte(`{"choices":[{"message":{"content":`+parts+`}}]}`), "main", Hints{})
	if err != nil {
		t.Fatal(err)
	}
	if got := decode(t, body).(map[string]any)["content"]; !reflect.DeepEqual(got, decode(t, []byte(want))) {
		t.Errorf("body = %s", body)
	}
	got := dump(pushAll(t, chatToMessagesStream(), dataEvents(`{"choices":[{"delta":{"content":`+parts+`}}]}`, "[DONE]")))
	if !strings.Contains(got, `"thinking":"ab"`) || !strings.Contains(got, `"text":"c"`) {
		t.Errorf("events:\n%s", got)
	}
}

func TestPassthrough(t *testing.T) {
	for name, c := range map[string]struct {
		format  provider.Format
		before  []sse.Event // no content yet
		content sse.Event
		rest    []sse.Event
		usage   Usage
	}{
		"chat": {provider.Chat, dataEvents(chunkRole), dataEvents(chunkText)[0],
			dataEvents(chunkStop, `{"choices":[],"usage":{"prompt_tokens":9,"completion_tokens":4,"x":1}}`, "[DONE]"), Usage{9, 4}},
		"chat reasoning": {provider.Chat, nil, dataEvents(`{"choices":[{"delta":{"reasoning_content":"x"}}]}`)[0],
			dataEvents("[DONE]"), Usage{}},
		"chat tool": {provider.Chat, dataEvents(chunkRole), dataEvents(toolChunk(`{"index":0,"id":"c"}`))[0],
			dataEvents("[DONE]"), Usage{}},
		"messages": {provider.Messages,
			named(`{"type":"message_start","message":{"usage":{"input_tokens":2,"cache_read_input_tokens":5,"cache_creation_input_tokens":3,"output_tokens":1}}}`,
				`{"type":"ping"}`, `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`),
			named(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hi"}}`)[0],
			named(`{"type":"content_block_stop","index":0}`,
				`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":8}}`, `{"type":"message_stop"}`),
			Usage{10, 8}},
		"messages thinking": {provider.Messages,
			named(`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`),
			named(`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"x"}}`)[0],
			named(`{"type":"message_stop"}`), Usage{}},
		"messages tool": {provider.Messages, nil,
			named(`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"t","name":"f","input":{}}}`)[0],
			named(`{"type":"message_stop"}`), Usage{}},
		"responses": {provider.Responses,
			named(`{"type":"response.created","response":{"status":"in_progress","error":null,"usage":null}}`,
				`{"type":"response.output_item.added","item":{"type":"message","content":[]}}`,
				`{"type":"response.output_text.delta","delta":""}`),
			named(`{"type":"response.output_text.delta","delta":"hi"}`)[0],
			named(`{"type":"response.completed","response":{"status":"completed","error":null,"usage":{"input_tokens":6,"output_tokens":2}}}`),
			Usage{6, 2}},
		"responses tool": {provider.Responses,
			named(`{"type":"response.output_item.added","item":{"type":"reasoning","summary":[]}}`),
			named(`{"type":"response.output_item.added","item":{"type":"function_call","name":"f"}}`)[0],
			named(`{"type":"response.incomplete","response":{"usage":{"input_tokens":6,"output_tokens":2}}}`), Usage{6, 2}},
		"responses item only": {provider.Responses, nil,
			named(`{"type":"response.output_item.done","item":{"type":"message","content":[{"type":"output_text","text":"hi"}]}}`)[0],
			named(`{"type":"response.completed","response":{}}`), Usage{}},
	} {
		t.Run(name, func(t *testing.T) {
			s := NewStream(c.format, c.format, "main", Hints{})
			got := pushAll(t, s, c.before)
			if s.HasContent() {
				t.Error("HasContent before content")
			}
			got = append(got, pushAll(t, s, []sse.Event{c.content})...)
			if !s.HasContent() {
				t.Error("HasContent is false after content")
			}
			got = append(got, pushAll(t, s, c.rest)...)
			want := append(append(append([]sse.Event{}, c.before...), c.content), c.rest...)
			if !reflect.DeepEqual(got, want) {
				t.Errorf("events changed:\n%s", dump(got))
			}
			if s.Usage() != c.usage {
				t.Errorf("Usage = %+v, want %+v", s.Usage(), c.usage)
			}
			if more, err := s.Push(c.content); more != nil || err != nil {
				t.Errorf("Push after the end = %s, %v", dump(more), err)
			}
			if more := s.Finish(errors.New("x")); more != nil {
				t.Errorf("Finish after the end = %s", dump(more))
			}

			cut := NewStream(c.format, c.format, "main", Hints{})
			pushAll(t, cut, append(append([]sse.Event{}, c.before...), c.content))
			checkErrorEvent(t, "cut", c.format, cut.Finish(nil))
			if again := cut.Finish(nil); again != nil {
				t.Errorf("second Finish = %s", dump(again))
			}
		})
	}
}

func TestPassthroughChatWithoutDone(t *testing.T) {
	s := NewStream(provider.Chat, provider.Chat, "main", Hints{})
	pushAll(t, s, dataEvents(chunkText, chunkStop))
	if got := s.Finish(nil); got != nil {
		t.Errorf("Finish = %s", dump(got))
	}
}

func TestPassthroughToleratesForeignTypes(t *testing.T) {
	in := dataEvents(`{"choices":[{"index":"0","delta":{"content":"hi"},"finish_reason":7}],"usage":"none"}`)
	s := NewStream(provider.Chat, provider.Chat, "main", Hints{})
	if got := pushAll(t, s, in); !reflect.DeepEqual(got, in) || !s.HasContent() {
		t.Errorf("HasContent = %v, events:\n%s", s.HasContent(), dump(got))
	}
}

func TestLegacyFunctionCall(t *testing.T) {
	events := pushAll(t, chatToMessagesStream(), dataEvents(
		`{"choices":[{"delta":{"function_call":{"name":"f","arguments":"{\"a\":"}}}]}`,
		`{"choices":[{"delta":{"function_call":{"arguments":"1}"}},"finish_reason":"function_call"}]}`, "[DONE]"))
	got := tools(t, events)
	if len(got) != 1 || got[0].Name != "f" || got[0].Input != `{"a":1}` {
		t.Errorf("tools = %+v", got)
	}
}
