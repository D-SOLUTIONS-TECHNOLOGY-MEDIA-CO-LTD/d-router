package translate

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"drouter/internal/provider"
	"drouter/internal/sse"
)

var (
	randomID  = regexp.MustCompile(`"(resp|msg|rs|fc|ctc|call|chatcmpl|toolu)_[A-Z2-7]{26}"`)
	timestamp = regexp.MustCompile(`"(created|created_at)":[1-9]\d*`)
)

// canonical numbers the generated IDs in the order they appear and clears the time.
func canonical(s string) string {
	seen := map[string]string{}
	s = randomID.ReplaceAllStringFunc(s, func(id string) string {
		if seen[id] == "" {
			prefix, _, _ := strings.Cut(id, "_")
			seen[id] = fmt.Sprintf(`%s_%d"`, prefix, len(seen)+1)
		}
		return seen[id]
	})
	return timestamp.ReplaceAllString(s, `"$1":0`)
}

func compareEvents(t *testing.T, got, want []sse.Event) {
	t.Helper()
	got = readEvents(t, []byte(canonical(dump(got))))
	if len(got) != len(want) {
		t.Fatalf("got %d events, want %d:\n%s", len(got), len(want), dump(got))
	}
	for i := range want {
		same := string(got[i].Data) == string(want[i].Data) // [DONE]
		if !same && string(got[i].Data) != "[DONE]" {
			same = reflect.DeepEqual(decode(t, got[i].Data), decode(t, want[i].Data))
		}
		if !same || got[i].Name != want[i].Name {
			t.Errorf("event %d = %s %s\nwant %s %s", i, got[i].Name, got[i].Data, want[i].Name, want[i].Data)
		}
	}
}

func compareRequest(t *testing.T, client, upstream provider.Format, dir, name string, dropped []string) Result {
	t.Helper()
	res, err := Request(client, upstream, fixture(t, dir, name+".in.json"), "up-model")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(decode(t, res.Body), decode(t, fixture(t, dir, name+".want.json"))) {
		t.Errorf("%s: body = %s", name, res.Body)
	}
	if !reflect.DeepEqual(res.Dropped, dropped) {
		t.Errorf("%s: Dropped = %q", name, res.Dropped)
	}
	return res
}

var codexHints = Hints{
	CustomTools: map[string]bool{"apply_patch": true, "note": true},
	Namespaced:  map[string]NamespacedTool{"mcp__docs__find": {"mcp__docs", "find"}},
}

func TestResponsesToChat(t *testing.T) {
	res := compareRequest(t, provider.Responses, provider.Chat, "responses_to_chat", "codex", []string{
		"client_metadata", "detail", "include", "metadata", "namespace.description", "phase", "prompt_cache_key", "reasoning", "service_tier", "store",
		"strict", "summary", "tool:local_shell", "tool:web_search", "truncation", "verbosity", "web_search_call"})
	if !reflect.DeepEqual(res.Hints, codexHints) {
		t.Errorf("Hints = %+v", res.Hints)
	}
	compareRequest(t, provider.Responses, provider.Chat, "responses_to_chat", "string",
		[]string{"parallel_tool_calls", "tool_choice"})
}

// responsesMessages translates input items and returns the Chat messages.
func responsesMessages(t *testing.T, items string) any {
	t.Helper()
	res, err := Request(provider.Responses, provider.Chat, []byte(`{"model":"m","input":[`+items+`]}`), "up")
	if err != nil {
		t.Fatal(err)
	}
	return decode(t, res.Body).(map[string]any)["messages"]
}

func TestResponsesTurnOrder(t *testing.T) {
	call := func(id string) string {
		return `{"type":"function_call","call_id":"` + id + `","name":"f","arguments":"{}"}`
	}
	output := func(id string) string {
		return `{"type":"function_call_output","call_id":"` + id + `","output":"` + id + `"}`
	}
	chatCall := func(id string) string {
		return `{"id":"` + id + `","type":"function","function":{"name":"f","arguments":"{}"}}`
	}
	result := func(id string) string { return `{"role":"tool","tool_call_id":"` + id + `","content":"` + id + `"}` }
	const user, chatUser = `{"role":"user","content":"u"}`, `{"role":"user","content":"u"}`
	const text = `{"type":"message","role":"assistant","content":[{"type":"output_text","text":"t"}]}`
	for name, c := range map[string]struct{ in, want string }{
		"text between call and result": {call("a") + "," + text + "," + output("a"),
			`{"role":"assistant","content":"t","tool_calls":[` + chatCall("a") + `]},` + result("a")},
		"user message before the result": {call("a") + "," + user + "," + output("a"),
			`{"role":"assistant","tool_calls":[` + chatCall("a") + `]},` + result("a") + "," + chatUser},
		"late result of an earlier turn": {call("a") + "," + user + "," + call("b") + "," + output("b") + "," + output("a"),
			`{"role":"assistant","tool_calls":[` + chatCall("a") + `]},` + result("a") + "," + chatUser +
				`,{"role":"assistant","tool_calls":[` + chatCall("b") + `]},` + result("b")},
	} {
		if got := responsesMessages(t, c.in); !reflect.DeepEqual(got, decode(t, []byte("["+c.want+"]"))) {
			t.Errorf("%s: messages = %v", name, got)
		}
	}
}

func TestResponsesInvalid(t *testing.T) {
	item := func(s string) string { return `{"model":"m","input":[{"role":"user","content":"a"},` + s + `]}` }
	for name, c := range map[string]struct{ body, want string }{
		"previous response": {`{"model":"m","input":"a","previous_response_id":"private"}`, "previous_response_id"},
		"conversation":      {`{"model":"m","input":"a","conversation":{"id":"private"}}`, "conversation"},
		"no input":          {`{"model":"m","instructions":"private"}`, "input"},
		"only instructions": {`{"model":"m","instructions":"private","input":[]}`, "input"},
		"only a system":     {`{"model":"m","input":[{"role":"developer","content":"private"}]}`, "input"},
		"item reference":    {item(`{"type":"item_reference","id":"private"}`), "item_reference"},
		"unknown item":      {item(`{"type":"local_shell_call","x":"private"}`), "local_shell_call"},
		"compaction":        {item(`{"type":"compaction","encrypted_content":"private"}`), "compaction"},
		"unknown part":      {item(`{"role":"user","content":[{"type":"input_file","file_data":"private"}]}`), "input_file"},
		"image file":        {item(`{"role":"user","content":[{"type":"input_image","file_id":"private"}]}`), "image_url"},
		"role":              {item(`{"role":"tool","content":"private"}`), "role"},
		"no call id":        {item(`{"type":"function_call","name":"private"}`), "call_id"},
		"no output id":      {item(`{"type":"function_call_output","output":"private"}`), "call_id"},
		"no output":         {item(`{"type":"function_call_output","call_id":"private"}`), "content"},
		"text format":       {`{"model":"m","input":"a","text":{"format":{"type":"grammar"}}}`, "grammar"},
		"tool choice":       {`{"model":"m","input":"a","tool_choice":{"type":"allowed_tools"}}`, "allowed_tools"},
		"ambiguous tools": {`{"model":"m","input":"a","tools":[{"type":"function","name":"a__b"},
			{"type":"namespace","name":"a","tools":[{"type":"function","name":"b"}]}]}`, `tool "b" in namespace "a"`},
	} {
		_, err := Request(provider.Responses, provider.Chat, []byte(c.body), "up")
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), "private") {
			t.Errorf("%s: err = %v, want ErrInvalid with %q", name, err, c.want)
		}
	}
}

func TestResponsesToolChoice(t *testing.T) {
	for choice, want := range map[string]any{
		`"required"`:                         "required",
		`{"type":"custom","name":"p"}`:       map[string]any{"type": "function", "function": map[string]any{"name": "p"}},
		`{"type":"function","name":"other"}`: nil,
		`{"type":"web_search"}`:              nil,
	} {
		res, err := Request(provider.Responses, provider.Chat, []byte(`{"model":"m","input":"a","tool_choice":`+choice+
			`,"tools":[{"type":"custom","name":"p"},{"type":"web_search"}]}`), "up")
		if err != nil {
			t.Errorf("%s: %v", choice, err)
			continue
		}
		if got := decode(t, res.Body).(map[string]any)["tool_choice"]; !reflect.DeepEqual(got, want) {
			t.Errorf("%s: tool_choice = %v", choice, got)
		}
	}
}

func TestUpstreamToolName(t *testing.T) {
	long := strings.Repeat("n", 60)
	for _, c := range []struct{ namespace, name, want string }{
		{"", "f", "f"}, {"functions", "f", "f"}, {"mcp__a", "f", "mcp__a__f"}, {"mcp__a__b", "c", "mcp__a__b__c"},
	} {
		if got := upstreamToolName(c.namespace, c.name); got != c.want {
			t.Errorf("%s, %s: %s", c.namespace, c.name, got)
		}
	}
	// Joined without care, each group would give one name.
	for _, group := range [][]NamespacedTool{
		{{"mcp__a__b", "c"}, {"mcp__a", "b__c"}, {"mcp", "a__b__c"}},
		{{"a", "_b"}, {"a_", "b"}},
		{{"mcp__a", "f"}, {"mcp__a__", "f"}},
	} {
		seen := map[string]bool{}
		for _, tool := range group {
			seen[upstreamToolName(tool.Namespace, tool.Name)] = true
		}
		if len(seen) != len(group) {
			t.Errorf("%v: names = %v", group, seen)
		}
	}
	a, b := upstreamToolName("space a", long+"1"), upstreamToolName("space a", long+"2")
	if a == b || len(a) != 64 || cleanName(a) != a || a != upstreamToolName("space a", long+"1") {
		t.Errorf("long names: %s, %s", a, b)
	}
}

func TestNamespaceNames(t *testing.T) {
	res, err := Request(provider.Responses, provider.Chat, []byte(`{"model":"m",
		"input":[{"role":"user","content":"a"},{"type":"function_call","call_id":"c","namespace":"mcp__a","name":"b__c","arguments":"{}"}],
		"tools":[{"type":"function","name":"f"},{"type":"namespace","name":"functions","tools":[{"type":"function","name":"f"}]},
			{"type":"namespace","name":"mcp__a","tools":[{"type":"function","name":"b__c"}]},
			{"type":"namespace","name":"mcp__a__b","tools":[{"type":"function","name":"c"}]}]}`), "up")
	if err != nil {
		t.Fatal(err)
	}
	hashed := upstreamToolName("mcp__a", "b__c")
	if want := (map[string]NamespacedTool{hashed: {"mcp__a", "b__c"}, "mcp__a__b__c": {"mcp__a__b", "c"}}); !reflect.DeepEqual(res.Hints.Namespaced, want) {
		t.Errorf("Namespaced = %v", res.Hints.Namespaced)
	}
	if n := len(decode(t, res.Body).(map[string]any)["tools"].([]any)); n != 3 || strings.Count(string(res.Body), `"`+hashed+`"`) != 2 {
		t.Errorf("body = %s", res.Body)
	}
}

func TestAdditionalTools(t *testing.T) {
	res, err := Request(provider.Responses, provider.Chat, []byte(`{"model":"m","input":[
		{"type":"additional_tools","role":"developer","tools":[{"type":"custom","name":"p"},{"type":"function","name":"f"}]},
		{"type":"additional_tools","role":"developer","tools":[{"type":"function","name":"p"}]},
		{"role":"user","content":"a"}]}`), "up")
	if err != nil {
		t.Fatal(err)
	}
	if n := len(decode(t, res.Body).(map[string]any)["tools"].([]any)); n != 2 || len(res.Hints.CustomTools) != 0 {
		t.Errorf("Hints = %+v, body = %s", res.Hints, res.Body)
	}
}

func TestChatToResponses(t *testing.T) {
	body, usage, err := Response(provider.Chat, provider.Responses, fixture(t, "chat_to_responses", "tools.in.json"), "main", codexHints)
	if err != nil {
		t.Fatal(err)
	}
	// The IDs are numbered in the order of the stream: the response comes first.
	var v struct{ Output []map[string]any }
	if err := json.Unmarshal(body, &v); err != nil {
		t.Fatal(err)
	}
	ids := func(v any) any {
		m := v.(map[string]any)
		m["id"] = nil
		for _, item := range m["output"].([]any) {
			item.(map[string]any)["id"] = nil
		}
		return m
	}
	want := decode(t, fixture(t, "chat_to_responses", "tools.want.json"))
	if got := decode(t, []byte(canonical(string(body)))); !reflect.DeepEqual(ids(got), ids(want)) {
		t.Errorf("body = %s", body)
	}
	if usage != (Usage{100, 7}) {
		t.Errorf("usage = %+v", usage)
	}
}

func TestChatToResponsesStream(t *testing.T) {
	s := NewStream(provider.Chat, provider.Responses, "main", codexHints)
	got := pushAll(t, s, readEvents(t, fixture(t, "chat_to_responses_stream", "tools.in.sse")))
	compareEvents(t, got, readEvents(t, fixture(t, "chat_to_responses_stream", "tools.want.sse")))
	if s.Usage() != (Usage{100, 7}) || !s.HasContent() {
		t.Errorf("Usage = %+v, HasContent = %v", s.Usage(), s.HasContent())
	}
	if more := s.Finish(errors.New("x")); more != nil {
		t.Errorf("Finish after the end = %s", dump(more))
	}
}

func TestChatToResponsesHoldsStart(t *testing.T) {
	s := NewStream(provider.Chat, provider.Responses, "main", Hints{})
	if got := pushAll(t, s, dataEvents(chunkRole)); got != nil || s.HasContent() {
		t.Fatalf("before content: %s", dump(got))
	}
	if got := pushAll(t, s, dataEvents(chunkText)); !strings.HasPrefix(names(got), "response.created response.output_item.added") {
		t.Errorf("events:\n%s", dump(got))
	}
}

func TestChatToResponsesBroken(t *testing.T) {
	for name, c := range map[string]struct {
		chunks []string
		cause  error
	}{
		"nothing":     {nil, nil},
		"cut in text": {[]string{chunkText}, nil},
		"read error":  {[]string{chunkText, chunkStop}, errors.New("private")},
		"bad arguments": {[]string{toolChunk(`{"index":0,"id":"c","function":{"name":"f","arguments":"{"}}`),
			`{"choices":[{"delta":{},"finish_reason":"stop"}]}`}, nil},
	} {
		s := NewStream(provider.Chat, provider.Responses, "main", Hints{})
		pushAll(t, s, dataEvents(c.chunks...))
		checkErrorEvent(t, name, provider.Responses, s.Finish(c.cause))
	}
}

func TestResponsesFailureKeepsID(t *testing.T) {
	s := NewStream(provider.Responses, provider.Responses, "main", Hints{})
	pushAll(t, s, named(`{"type":"response.created","sequence_number":4,"response":{"id":"resp_up"}}`))
	got := dump(s.Finish(nil))
	if !strings.Contains(got, `"id":"resp_up"`) || !strings.Contains(got, `"sequence_number":5`) || !strings.Contains(got, `"model":"main"`) {
		t.Errorf("event = %s", got)
	}
}

func TestResponsesCutByLength(t *testing.T) {
	const good = `{"index":0,"id":"a","function":{"name":"f","arguments":"{}"}}`
	const length = `{"choices":[{"delta":{},"finish_reason":"length"}]}`
	const incomplete = ` response.incomplete`
	for name, c := range map[string]struct {
		chunks []string
		want   string // events after response.created
		status string // of the last item
	}{
		"text": {[]string{chunkText}, "response.output_item.added response.content_part.added response.output_text.delta " +
			"response.output_text.done response.content_part.done response.output_item.done", "incomplete"},
		// Codex would run a call that is reported as done.
		"function": {[]string{toolChunk(`{"index":0,"id":"a","function":{"name":"f","arguments":"{\"x"}}`)},
			"response.output_item.added response.function_call_arguments.delta", "incomplete"},
		"custom": {[]string{toolChunk(`{"index":0,"id":"a","function":{"name":"patch","arguments":"{\"input\":\"x"}}`)},
			"response.output_item.added", "incomplete"},
		"complete call": {[]string{toolChunk(good)}, "response.output_item.added response.function_call_arguments.delta " +
			"response.function_call_arguments.done response.output_item.done", "completed"},
	} {
		s := NewStream(provider.Chat, provider.Responses, "main", Hints{CustomTools: map[string]bool{"patch": true}})
		got := pushAll(t, s, dataEvents(append(c.chunks, length, "[DONE]")...))
		if names(got) != "response.created "+c.want+incomplete {
			t.Errorf("%s: %s", name, names(got))
			continue
		}
		var v struct {
			Response struct {
				Status  string
				Output  []struct{ Status string }
				Details struct{ Reason string } `json:"incomplete_details"`
			}
		}
		if err := json.Unmarshal(got[len(got)-1].Data, &v); err != nil {
			t.Fatal(err)
		}
		r := v.Response
		if r.Status != "incomplete" || r.Details.Reason != "max_output_tokens" || len(r.Output) != 1 || r.Output[0].Status != c.status {
			t.Errorf("%s: response = %+v", name, r)
		}
	}
}

func TestCustomToolInput(t *testing.T) {
	for arguments, want := range map[string]string{
		`{"input":"a\"\n"}`:          "a\"\n",
		`*** Begin Patch`:            `*** Begin Patch`,
		`{"patch":"x"}`:              `{"patch":"x"}`,
		`{"input":7}`:                `{"input":7}`,
		`["x"]`:                      `["x"]`,
		``:                           ``,
		` `:                          ``,
		`{"input":""}`:               ``,
		`{"input":"<b>` + "é" + `"}`: `<b>é`,
	} {
		quoted, _ := json.Marshal(arguments)
		call := `{"index":0,"id":"c","function":{"name":"p","arguments":` + string(quoted) + `}}`
		h := Hints{CustomTools: map[string]bool{"p": true}}
		s := NewStream(provider.Chat, provider.Responses, "main", h)
		if got := pushAll(t, s, dataEvents(toolChunk(call))); got != nil || s.HasContent() {
			t.Errorf("%q: sent before it was complete: %s", arguments, dump(got))
		}
		streamed, sawDone := "", false
		for _, e := range pushAll(t, s, dataEvents(chunkStop, "[DONE]")) {
			var v struct {
				Delta string
				Item  struct{ Type, Input string }
			}
			_ = json.Unmarshal(e.Data, &v)
			streamed += v.Delta
			if e.Name == "response.output_item.done" {
				sawDone = v.Item.Type == "custom_tool_call" && v.Item.Input == want
			}
		}
		if streamed != want || !sawDone {
			t.Errorf("%q: delta = %q, done = %v", arguments, streamed, sawDone)
		}
		body, _, err := Response(provider.Chat, provider.Responses, []byte(`{"choices":[{"message":{"tool_calls":[`+call+`]}}]}`), "main", h)
		var v struct{ Output []struct{ Input string } }
		if err != nil || json.Unmarshal(body, &v) != nil || len(v.Output) != 1 || v.Output[0].Input != want {
			t.Errorf("%q: body = %s, err = %v", arguments, body, err)
		}
	}
}

func TestChatToResponsesParallelWithoutIDs(t *testing.T) {
	const call = `{"function":{"name":"f","arguments":""}}`
	body, _, err := Response(provider.Chat, provider.Responses,
		[]byte(`{"choices":[{"message":{"tool_calls":[`+call+`,{},`+call+`]}}]}`), "main", Hints{})
	var v struct {
		Output []struct {
			CallID    string `json:"call_id"`
			Arguments string
		}
		Usage any
	}
	if err != nil || json.Unmarshal(body, &v) != nil || len(v.Output) != 2 || v.Output[0].CallID == v.Output[1].CallID ||
		v.Output[0].Arguments != "{}" || v.Usage != nil {
		t.Errorf("body = %s, err = %v", body, err)
	}
}

func TestResponsesBufferLimit(t *testing.T) {
	// The text is repeated at the end, so it counts although it was passed on.
	s := NewStream(provider.Chat, provider.Responses, "main", Hints{})
	chunk := sse.Event{Data: []byte(`{"choices":[{"delta":{"content":"` + strings.Repeat("a", 9<<20) + `"}}]}`)}
	if _, err := s.Push(chunk); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Push(chunk); err == nil {
		t.Error("18 MiB held without an error")
	}
}
