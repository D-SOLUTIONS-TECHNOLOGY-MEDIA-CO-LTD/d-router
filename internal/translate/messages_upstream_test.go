package translate

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"drouter/internal/provider"
	"drouter/internal/sse"
)

func TestChatToMessagesRequest(t *testing.T) {
	compareRequest(t, provider.Chat, provider.Messages, "chat_to_messages_request", "full", []string{
		"detail", "frequency_penalty", "logprobs", "n", "presence_penalty", "reasoning_content", "reasoning_effort",
		"response_format", "seed", "strict", "user"})
}

func TestChatToMessagesOptions(t *testing.T) {
	const tool = `,"tools":[{"type":"function","function":{"name":"f"}}]`
	for _, c := range []struct{ in, key, want string }{
		{``, "max_tokens", `32000`},
		{`,"max_tokens":5`, "max_tokens", `5`},
		{`,"temperature":0.3`, "temperature", `0.3`},
		{`,"stop":["a"," "]`, "stop_sequences", `["a"]`},
		{`,"stop":"\n"`, "stop_sequences", `null`},
		{`,"tool_choice":"auto"`, "tool_choice", `null`},
		{`,"parallel_tool_calls":false`, "tool_choice", `null`},
		{tool + `,"tool_choice":"auto"`, "tool_choice", `{"type":"auto"}`},
		{tool + `,"parallel_tool_calls":true`, "tool_choice", `null`},
		{tool + `,"parallel_tool_calls":false`, "tool_choice", `{"type":"auto","disable_parallel_tool_use":true}`},
		{tool + `,"tool_choice":"none","parallel_tool_calls":false`, "tool_choice", `{"type":"none"}`},
		{tool + `,"tool_choice":{"type":"function","function":{"name":"f"}}`, "tool_choice", `{"type":"tool","name":"f"}`},
		{tool + `,"tool_choice":{"type":"function","function":{"name":"g"}}`, "tool_choice", `null`},
	} {
		body := `{"model":"m","messages":[{"role":"user","content":"a"}]` + c.in + `}`
		res, err := Request(provider.Chat, provider.Messages, []byte(body), "up")
		if err != nil {
			t.Errorf("%s: %v", c.in, err)
			continue
		}
		if got := decode(t, res.Body).(map[string]any)[c.key]; !reflect.DeepEqual(got, decode(t, []byte(c.want))) {
			t.Errorf("%s: %s = %v, want %s", c.in, c.key, got, c.want)
		}
	}
}

func TestChatToMessagesInvalid(t *testing.T) {
	with := func(s string) string { return `{"model":"m","messages":[{"role":"user","content":"a"}],` + s + `}` }
	msg := func(s string) string { return `{"model":"m","messages":[{"role":"user","content":"a"},` + s + `]}` }
	call := func(arguments string) string {
		return msg(`{"role":"assistant","tool_calls":[{"id":"private","function":{"name":"f","arguments":` + arguments + `}}]}`)
	}
	image := func(url string) string {
		return msg(`{"role":"user","content":[{"type":"image_url","image_url":{"url":"` + url + `"}}]}`)
	}
	for name, body := range map[string]string{
		"n":                    with(`"n":2`),
		"no messages":          `{"model":"m"}`,
		"only system":          `{"model":"m","messages":[{"role":"system","content":"private"}]}`,
		"arguments not string": call(`{"private":1}`),
		"legacy function call": msg(`{"role":"assistant","function_call":{"name":"private"}}`),
		"function role":        msg(`{"role":"function","content":"private"}`),
		"no call id":           msg(`{"role":"tool","content":"private"}`),
		"audio":                msg(`{"role":"user","content":[{"type":"input_audio","x":"private"}]}`),
		"ftp image":            image("ftp://private"),
		"plain data url":       image("data:image/svg+xml,private"),
		"tool choice":          with(`"tool_choice":"sometimes"`),
		"temperature":          with(`"temperature":"private"`),
		"stop":                 with(`"stop":1`),
	} {
		_, err := Request(provider.Chat, provider.Messages, []byte(body), "up")
		if !errors.Is(err, ErrInvalid) || strings.Contains(err.Error(), "private") {
			t.Errorf("%s: err = %v, want ErrInvalid", name, err)
		}
	}
}

func messagesTurns(t *testing.T, messages string) any {
	t.Helper()
	res, err := Request(provider.Chat, provider.Messages, []byte(`{"model":"m","messages":[`+messages+`]}`), "up")
	if err != nil {
		t.Fatal(err)
	}
	return decode(t, res.Body).(map[string]any)["messages"]
}

// Models write blank text before tool calls, and clients send it back.
func TestBlankTextIsSkipped(t *testing.T) {
	const blank = `{"type":"text","text":" \n"}`
	res, err := Request(provider.Chat, provider.Messages, []byte(`{"model":"m","messages":[
		{"role":"system","content":"\n"},{"role":"system","content":[`+blank+`]},
		{"role":"user","content":[`+blank+`,{"type":"text","text":" a "}]},
		{"role":"assistant","content":"\n\n","refusal":" ","tool_calls":[{"id":"c","function":{"name":"f","arguments":"{}"}}]},
		{"role":"tool","tool_call_id":"c","content":"\n"},
		{"role":"assistant","content":"\n\n"},
		{"role":"user","content":"\t"},{"role":"user","content":"b"}]}`), "up")
	if err != nil {
		t.Fatal(err)
	}
	want := `{"model":"up","max_tokens":32000,"cache_control":{"type":"ephemeral"},"messages":[
		{"role":"user","content":[{"type":"text","text":" a "}]},
		{"role":"assistant","content":[{"type":"tool_use","id":"c","name":"f","input":{}}]},
		{"role":"user","content":[{"type":"tool_result","tool_use_id":"c"},{"type":"text","text":"b"}]}]}`
	if !reflect.DeepEqual(decode(t, res.Body), decode(t, []byte(want))) {
		t.Errorf("body = %s", res.Body)
	}
	if _, err := Request(provider.Chat, provider.Messages, []byte(`{"messages":[{"role":"user","content":"\n"}]}`), "up"); !errors.Is(err, ErrInvalid) {
		t.Errorf("nothing left: err = %v, want ErrInvalid", err)
	}
}

func TestInvalidArgumentsInHistory(t *testing.T) {
	for arguments, want := range map[string]string{
		`{"n":12345678901234567890}`: `{"n":12345678901234567890}`,
		` `:                          `{}`,
		`{"a":`:                      `{"arguments":"{\"a\":"}`,
		`[1]`:                        `{"arguments":"[1]"}`,
		"rm <x>\n":                   `{"arguments":"rm <x>\n"}`,
	} {
		quoted, _ := json.Marshal(arguments)
		got := messagesTurns(t, `{"role":"assistant","tool_calls":[{"id":"c","function":{"name":"f","arguments":`+string(quoted)+`}}]}`)
		turns := decode(t, []byte(`[{"role":"assistant","content":[{"type":"tool_use","id":"c","name":"f","input":`+want+`}]}]`))
		if !reflect.DeepEqual(got, turns) {
			t.Errorf("%q: messages = %v", arguments, got)
		}
	}
}

func TestToolCallIDs(t *testing.T) {
	long := strings.Repeat("a", 80)
	seen := map[string]bool{}
	for _, id := range []string{"x_1", "x.1", "x:1", long + "1", long + "2", long + ".1"} {
		turns := messagesTurns(t, `{"role":"assistant","tool_calls":[{"id":"`+id+`","function":{"name":"f"}}]},{"role":"tool","tool_call_id":"`+id+`","content":"r"}`).([]any)
		block := func(i int) map[string]any { return turns[i].(map[string]any)["content"].([]any)[0].(map[string]any) }
		got := block(0)["id"].(string)
		if got != block(1)["tool_use_id"] || seen[got] || len(got) > 64 || cleanName(got) != got {
			t.Errorf("%s: call %s, result %v", id, got, block(1)["tool_use_id"])
		}
		seen[got] = true
	}
	if !seen["x_1"] {
		t.Error("a valid ID was changed")
	}
}

func TestMessagesToChatResponse(t *testing.T) {
	body, usage, err := Response(provider.Messages, provider.Chat, fixture(t, "messages_to_chat_response", "tools.in.json"), "main", Hints{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(decode(t, []byte(canonical(string(body)))), decode(t, fixture(t, "messages_to_chat_response", "tools.want.json"))) {
		t.Errorf("body = %s", body)
	}
	if usage != (Usage{100, 7}) {
		t.Errorf("usage = %+v", usage)
	}
	for name, body := range map[string]string{
		"not json":      `private`,
		"error":         `{"type":"error","error":{"message":"private"}}`,
		"no content":    `{"private":1}`,
		"unknown block": `{"content":[{"type":"private"}]}`,
		"bad input":     `{"content":[{"type":"tool_use","id":"a","name":"f","input":["private"]}]}`,
		"no name":       `{"content":[{"type":"tool_use","id":"private","input":{}}]}`,
	} {
		out, _, err := Response(provider.Messages, provider.Chat, []byte(body), "main", Hints{})
		if err == nil || out != nil || strings.Contains(err.Error(), "private") {
			t.Errorf("%s: body = %s, err = %v", name, out, err)
		}
	}
}

func messagesToChatClient() Stream {
	return NewStream(provider.Messages, provider.Chat, "main", Hints{})
}

func TestMessagesToChatStream(t *testing.T) {
	s := messagesToChatClient()
	in := readEvents(t, fixture(t, "messages_to_chat_stream", "tools.in.sse"))
	got := pushAll(t, s, in[:3])
	if got != nil || s.HasContent() {
		t.Errorf("before content: %s", dump(got))
	}
	got = pushAll(t, s, in[3:])
	compareEvents(t, got, readEvents(t, fixture(t, "messages_to_chat_stream", "tools.want.sse")))
	if s.Usage() != (Usage{100, 7}) || !s.HasContent() {
		t.Errorf("Usage = %+v, HasContent = %v", s.Usage(), s.HasContent())
	}
	if more := s.Finish(errors.New("x")); more != nil {
		t.Errorf("Finish after the end = %s", dump(more))
	}
}

const (
	textStart = `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":"hi"}}`
	toolStart = `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"t","name":"f","input":{}}}`
)

func partialJSON(s string) string {
	return `{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"` + s + `"}}`
}

func stopWith(reason string) string {
	return `{"type":"message_delta","delta":{"stop_reason":"` + reason + `"}}`
}

func TestFinishReasons(t *testing.T) {
	for _, c := range []struct{ block, stop, want string }{
		{textStart, "end_turn", "stop"}, {textStart, "stop_sequence", "stop"}, {textStart, "pause_turn", "stop"},
		{textStart, "max_tokens", "length"}, {textStart, "model_context_window_exceeded", "length"},
		{textStart, "refusal", "content_filter"}, {toolStart, "tool_use", "tool_calls"}, {toolStart, "max_tokens", "length"},
	} {
		// Without message_stop the stop_reason alone completes the response.
		s := messagesToChatClient()
		got := pushAll(t, s, dataEvents(c.block, stopWith(c.stop)))
		got = append(got, s.Finish(nil)...)
		if out := dump(got); !strings.Contains(out, `"finish_reason":"`+c.want+`"`) || !strings.HasSuffix(out, "data: [DONE]\n\n") {
			t.Errorf("%s: %s", c.stop, out)
		}
	}
}

func TestMessagesToChatArguments(t *testing.T) {
	for name, c := range map[string]struct {
		events []string
		stop   string
		want   string // joined arguments
		fails  bool
	}{
		"none":           {[]string{toolStart}, "tool_use", `{}`, false},
		"blank":          {[]string{toolStart, partialJSON(" "), partialJSON("")}, "tool_use", `{}`, false},
		"in the start":   {[]string{strings.Replace(toolStart, `"input":{}`, `"input":{"a":12345678901234567890}`, 1)}, "tool_use", `{"a":12345678901234567890}`, false},
		"cut":            {[]string{toolStart, partialJSON(`{\"a`)}, "max_tokens", `{"a`, false},
		"cut before any": {[]string{toolStart}, "max_tokens", ``, false},
		"invalid":        {[]string{toolStart, partialJSON(`{\"a`)}, "tool_use", ``, true},
		"not an object":  {[]string{toolStart, partialJSON(`[1]`)}, "end_turn", ``, true},
	} {
		s := messagesToChatClient()
		got := pushAll(t, s, dataEvents(append(c.events, stopWith(c.stop))...))
		end, err := s.Push(sse.Event{Data: []byte(`{"type":"message_stop"}`)})
		if c.fails {
			if err == nil {
				t.Errorf("%s: accepted", name)
			}
			checkErrorEvent(t, name, provider.Chat, s.Finish(err))
			continue
		}
		var arguments string
		for _, e := range append(got, end...) {
			if string(e.Data) != "[DONE]" {
				chunk, err := decodeChatReply(e.Data)
				if err != nil {
					t.Fatal(err)
				}
				for _, choice := range chunk.Choices {
					for _, call := range choice.Delta.ToolCalls {
						arguments += call.Function.Arguments
					}
				}
			}
		}
		if err != nil || arguments != c.want {
			t.Errorf("%s: arguments = %q, err = %v", name, arguments, err)
		}
	}
}

func TestMessagesToChatBroken(t *testing.T) {
	for name, events := range map[string][]string{"nothing": nil, "cut": {textStart}, "tool cut": {toolStart}} {
		s := messagesToChatClient()
		pushAll(t, s, dataEvents(events...))
		checkErrorEvent(t, name, provider.Chat, s.Finish(nil))
	}
	for _, data := range []string{`private`, `{"type":"error","error":{"message":"private"}}`, partialJSON("private"),
		`{"type":"content_block_start","content_block":{"type":"private"}}`, `{"type":"message_delta","delta":"private"}`,
		`{"type":"content_block_start","content_block":{"type":"tool_use","id":"private"}}`} {
		for _, client := range []provider.Format{provider.Chat, provider.Responses} {
			s := NewStream(provider.Messages, client, "main", Hints{})
			got, err := s.Push(sse.Event{Data: []byte(data)})
			if err == nil || got != nil || strings.Contains(err.Error(), "private") || s.HasContent() {
				t.Errorf("%s: Push = %s, %v", data, dump(got), err)
			}
			checkErrorEvent(t, data, client, s.Finish(nil))
		}
	}
}

func TestMessagesToChatBufferLimit(t *testing.T) {
	s := messagesToChatClient()
	pushAll(t, s, dataEvents(toolStart, partialJSON(strings.Repeat("a", 1<<20))))
	if _, err := s.Push(sse.Event{Data: []byte(partialJSON(strings.Repeat("a", 16<<20)))}); err == nil {
		t.Error("17 MiB held without an error")
	}

	// Finished text blocks take no memory.
	s = messagesToChatClient()
	for range maxBuffered/blockCost + 1 {
		pushAll(t, s, dataEvents(textStart, `{"type":"content_block_stop","index":0}`))
	}
}
