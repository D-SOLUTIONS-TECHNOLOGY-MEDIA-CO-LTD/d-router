package translate

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"drouter/internal/provider"
)

func TestChatToMessagesResponse(t *testing.T) {
	for _, name := range []string{"text", "parts", "tools", "empty"} {
		body, usage, err := Response(provider.Chat, provider.Messages,
			fixture(t, "chat_to_messages", name+".in.json"), "main", Hints{})
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		want := decode(t, fixture(t, "chat_to_messages", name+".want.json"))
		if !reflect.DeepEqual(normalizeID(t, decode(t, body)), want) {
			t.Errorf("%s: body = %s", name, body)
		}
		if usage != (Usage{100, 7}) {
			t.Errorf("%s: usage = %+v", name, usage)
		}
	}
}

func TestResponseGeneratesToolID(t *testing.T) {
	body, _, err := Response(provider.Chat, provider.Messages,
		[]byte(`{"choices":[{"message":{"tool_calls":[{"function":{"name":"f","arguments":"{}"}}]}}]}`), "main", Hints{})
	if err != nil {
		t.Fatal(err)
	}
	var v struct{ Content []struct{ ID string } }
	if err := json.Unmarshal(body, &v); err != nil || len(v.Content) != 1 ||
		!strings.HasPrefix(v.Content[0].ID, "toolu_") || len(v.Content[0].ID) < 20 {
		t.Errorf("body = %s, err = %v", body, err)
	}
}

func TestResponseCallCutByLength(t *testing.T) {
	const good = `{"id":"c","function":{"name":"f","arguments":"{\"a\":1}"}}`
	cut := func(args string) string { return `{"id":"d","function":{"name":"g","arguments":"` + args + `"}}` }
	respond := func(finish, calls string) ([]byte, error) {
		body, _, err := Response(provider.Chat, provider.Messages, []byte(`{"choices":[{"finish_reason":"`+finish+
			`","message":{"content":"hi","tool_calls":[`+calls+`]}}]}`), "main", Hints{})
		return body, err
	}
	want := decode(t, []byte(`[{"type":"text","text":"hi"},{"type":"tool_use","id":"c","name":"f","input":{"a":1}}]`))
	for _, args := range []string{`{\"b\":`, ``} {
		body, err := respond("length", good+","+cut(args))
		if err != nil {
			t.Errorf("%q: %v", args, err)
			continue
		}
		got := decode(t, body).(map[string]any)
		if got["stop_reason"] != "max_tokens" || !reflect.DeepEqual(got["content"], want) {
			t.Errorf("%q: body = %s", args, body)
		}
	}
	body, err := respond("length", cut("{")+`,{"function":{}},`+good+","+cut("{"))
	if err != nil || !reflect.DeepEqual(decode(t, body).(map[string]any)["content"], want) {
		t.Errorf("several calls cut: body = %s, err = %v", body, err)
	}
	for _, finish := range []string{"tool_calls", "stop", "content_filter"} {
		if body, err := respond(finish, good+","+cut("{")); err == nil {
			t.Errorf("%s: body = %s", finish, body)
		}
	}
}

func TestResponseBlankCalls(t *testing.T) {
	for _, call := range []string{`{}`, `{"function":{"name":"","arguments":" "}}`} {
		body, _, err := Response(provider.Chat, provider.Messages,
			[]byte(`{"choices":[{"finish_reason":"tool_calls","message":{"content":"hi","tool_calls":[`+call+`]}}]}`), "main", Hints{})
		if err != nil {
			t.Errorf("%s: %v", call, err)
			continue
		}
		got := decode(t, body).(map[string]any)
		if got["stop_reason"] != "end_turn" || len(got["content"].([]any)) != 1 {
			t.Errorf("%s: body = %s", call, body)
		}
	}
}

func TestResponseErrors(t *testing.T) {
	call := func(function string) string {
		return `{"choices":[{"message":{"tool_calls":[{"id":"c","function":` + function + `}]}}]}`
	}
	for name, body := range map[string]string{
		"not json":           `private`,
		"error object":       `{"error":{"message":"private"}}`,
		"no choices":         `{"choices":[],"private":1}`,
		"bad arguments":      call(`{"name":"f","arguments":"{\"private\":"}`),
		"arguments an array": call(`{"name":"f","arguments":"[\"private\"]"}`),
		"no tool name":       call(`{"arguments":"{\"private\":1}"}`),
		"only a tool id":     `{"choices":[{"message":{"tool_calls":[{"id":"private"}]}}]}`,
		"unknown part":       `{"choices":[{"message":{"content":[{"type":"private"}]}}]}`,
		"content number":     `{"choices":[{"message":{"content":1}}]}`,
	} {
		out, _, err := Response(provider.Chat, provider.Messages, []byte(body), "main", Hints{})
		if err == nil || out != nil || strings.Contains(err.Error(), "private") {
			t.Errorf("%s: body = %s, err = %v", name, out, err)
		}
	}
	if _, _, err := Response("other", provider.Messages, []byte(`{}`), "main", Hints{}); err == nil {
		t.Error("unsupported pair accepted")
	}
}

func TestSameFormatResponse(t *testing.T) {
	for _, c := range []struct {
		format provider.Format
		body   string
		usage  Usage
	}{
		{provider.Chat, "{ \"model\":\"up\", \"usage\":{\"prompt_tokens\":3,\"completion_tokens\":2} }\n", Usage{3, 2}},
		{provider.Messages, `{"model":"up","usage":{"input_tokens":1,"cache_read_input_tokens":2,"cache_creation_input_tokens":4,"output_tokens":5}}`, Usage{7, 5}},
		{provider.Responses, `{"model":"up","error":null,"usage":{"input_tokens":8,"output_tokens":9}}`, Usage{8, 9}},
		{provider.Chat, `{"model":"up"}`, Usage{}},
	} {
		body, usage, err := Response(c.format, c.format, []byte(c.body), "main", Hints{})
		if err != nil || string(body) != c.body || usage != c.usage {
			t.Errorf("%s: body = %s, usage = %+v, err = %v", c.format, body, usage, err)
		}
	}
	for _, body := range []string{`private`, `{"error":{"message":"private"}}`} {
		if _, _, err := Response(provider.Chat, provider.Chat, []byte(body), "main", Hints{}); err == nil ||
			strings.Contains(err.Error(), "private") {
			t.Errorf("%s: err = %v", body, err)
		}
	}
}

func TestErrorBody(t *testing.T) {
	for _, c := range []struct {
		format provider.Format
		status int
		want   string
	}{
		{provider.Messages, 400, `{"type":"error","error":{"type":"invalid_request_error","message":"<m>"}}`},
		{provider.Messages, 401, `{"type":"error","error":{"type":"authentication_error","message":"<m>"}}`},
		{provider.Messages, 402, `{"type":"error","error":{"type":"billing_error","message":"<m>"}}`},
		{provider.Messages, 403, `{"type":"error","error":{"type":"permission_error","message":"<m>"}}`},
		{provider.Messages, 404, `{"type":"error","error":{"type":"not_found_error","message":"<m>"}}`},
		{provider.Messages, 413, `{"type":"error","error":{"type":"request_too_large","message":"<m>"}}`},
		{provider.Messages, 422, `{"type":"error","error":{"type":"invalid_request_error","message":"<m>"}}`},
		{provider.Messages, 429, `{"type":"error","error":{"type":"rate_limit_error","message":"<m>"}}`},
		{provider.Messages, 502, `{"type":"error","error":{"type":"api_error","message":"<m>"}}`},
		{provider.Messages, 504, `{"type":"error","error":{"type":"timeout_error","message":"<m>"}}`},
		{provider.Messages, 529, `{"type":"error","error":{"type":"overloaded_error","message":"<m>"}}`},
		{provider.Chat, 400, `{"error":{"message":"<m>","type":"invalid_request_error","param":null,"code":null}}`},
		{provider.Chat, 401, `{"error":{"message":"<m>","type":"invalid_request_error","param":null,"code":"invalid_api_key"}}`},
		{provider.Responses, 429, `{"error":{"message":"<m>","type":"rate_limit_error","param":null,"code":"rate_limit_exceeded"}}`},
		{provider.Responses, 502, `{"error":{"message":"<m>","type":"server_error","param":null,"code":null}}`},
	} {
		got := ErrorBody(c.format, c.status, "<m>")
		if !reflect.DeepEqual(decode(t, got), decode(t, []byte(c.want))) {
			t.Errorf("%s %d: %s, want %s", c.format, c.status, got, c.want)
		}
	}
}

func TestErrorBodyWithCode(t *testing.T) {
	for format, want := range map[provider.Format]string{
		provider.Messages:  `{"type":"error","error":{"type":"invalid_request_error","message":"m"}}`,
		provider.Chat:      `{"error":{"message":"m","type":"invalid_request_error","param":null,"code":"c"}}`,
		provider.Responses: `{"error":{"message":"m","type":"invalid_request_error","param":null,"code":"c"}}`,
	} {
		if got := ErrorBodyWithCode(format, 400, "m", "c"); !reflect.DeepEqual(decode(t, got), decode(t, []byte(want))) {
			t.Errorf("%s: %s", format, got)
		}
	}
}
