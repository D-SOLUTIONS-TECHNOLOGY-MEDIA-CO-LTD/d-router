package translate

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"drouter/internal/provider"
)

// decode keeps numbers as their literal text.
func decode(t *testing.T, b []byte) any {
	t.Helper()
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		t.Fatalf("decode %s: %v", b, err)
	}
	return v
}

func TestMessagesToChat(t *testing.T) {
	dropped := map[string][]string{
		"text":           {"metadata", "top_k"},
		"system_array":   {"cache_control"},
		"image":          nil,
		"one_tool":       nil,
		"parallel_tools": nil,
		"is_error":       nil,
		"tool_reference": {"defer_loading"},
		"server_tool": {"parallel_tool_calls", "server_tool_use", "tool:web_search_20250305",
			"tool_choice", "web_search_tool_result"},
		"thinking": {"cache_control", "context_management", "output_config", "redacted_thinking",
			"service_tier", "thinking"},
	}
	for name, wantDropped := range dropped {
		t.Run(name, func(t *testing.T) {
			read := func(suffix string) []byte {
				b, err := os.ReadFile(filepath.Join("testdata", "messages_to_chat", name+suffix))
				if err != nil {
					t.Fatal(err)
				}
				return b
			}
			res, err := Request(provider.Messages, provider.Chat, read(".in.json"), "up-model")
			if err != nil {
				t.Fatal(err)
			}
			if got, want := decode(t, res.Body), decode(t, read(".want.json")); !reflect.DeepEqual(got, want) {
				t.Errorf("body = %s", res.Body)
			}
			if !reflect.DeepEqual(res.Dropped, wantDropped) {
				t.Errorf("Dropped = %q, want %q", res.Dropped, wantDropped)
			}
		})
	}
}

func TestMessagesToChatInvalid(t *testing.T) {
	msg := func(content string) string {
		return `{"model":"m","messages":[{"role":"user","content":` + content + `}]}`
	}
	cases := map[string]string{
		"broken json":       `{"model":`,
		"not an object":     `[1]`,
		"trailing data":     msg(`"a"`) + `{}`,
		"no messages":       `{"model":"m"}`,
		"empty messages":    `{"model":"m","messages":[]}`,
		"nothing left":      `{"model":"m","messages":[{"role":"assistant","content":[{"type":"thinking","thinking":"a"}]}]}`,
		"only empty text":   msg(`""`),
		"only system":       `{"model":"m","system":"s","messages":[{"role":"user","content":""}]}`,
		"system messages":   `{"model":"m","messages":[{"role":"system","content":"s"}]}`,
		"bad role":          `{"model":"m","messages":[{"role":"tool","content":"a"}]}`,
		"content number":    msg(`1`),
		"tool_use no id":    `{"model":"m","messages":[{"role":"assistant","content":[{"type":"tool_use","name":"a"}]}]}`,
		"result no id":      msg(`[{"type":"tool_result","content":"a"}]`),
		"image file source": msg(`[{"type":"image","source":{"type":"file","file_id":"f"}}]`),
		"stream string":     `{"model":"m","stream":"yes","messages":[{"role":"user","content":"a"}]}`,
		"tool_choice type":  `{"model":"m","tool_choice":{"type":"x"},"messages":[{"role":"user","content":"a"}]}`,
		"tool no name":      `{"model":"m","tools":[{"input_schema":{}}],"messages":[{"role":"user","content":"a"}]}`,
	}
	for name, body := range cases {
		if _, err := Request(provider.Messages, provider.Chat, []byte(body), "up"); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", name, err)
		}
	}
	for block, body := range map[string]string{
		"document":     msg(`[{"type":"document","source":{"type":"text","data":"private"}}]`),
		"search_thing": msg(`[{"type":"tool_result","tool_use_id":"t","content":[{"type":"search_thing","x":"private"}]}]`),
	} {
		_, err := Request(provider.Messages, provider.Chat, []byte(body), "up")
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), block) {
			t.Errorf("%s: err = %v, want ErrInvalid naming the block", block, err)
		}
		if err != nil && strings.Contains(err.Error(), "private") {
			t.Errorf("%s: error leaks content: %v", block, err)
		}
	}
}

func TestMidConversationSystemMessage(t *testing.T) {
	body := `{"model":"m","messages":[{"role":"user","content":"a"},{"role":"system","content":[{"type":"text","text":"s"}]}]}`
	res, err := Request(provider.Messages, provider.Chat, []byte(body), "up")
	if err != nil {
		t.Fatal(err)
	}
	want := `{"model":"up","messages":[{"role":"user","content":"a"},{"role":"system","content":"s"}]}`
	if !reflect.DeepEqual(decode(t, res.Body), decode(t, []byte(want))) {
		t.Errorf("body = %s", res.Body)
	}
}

func TestSameFormat(t *testing.T) {
	cases := []struct {
		name     string
		format   provider.Format
		in, want string
	}{
		{"only model changes", provider.Messages,
			"{ \"zeta\": 12345678901234567890,\n \"model\" : \"main\", \"nested\":{\"model\":\"keep\",\"s\":\"<a&\\u00e9>\"}, \"stream\":true }",
			"{ \"zeta\": 12345678901234567890,\n \"model\" : \"up/\\\"x\\\"\", \"nested\":{\"model\":\"keep\",\"s\":\"<a&\\u00e9>\"}, \"stream\":true }"},
		{"duplicate model", provider.Responses,
			`{"model":"a","stream":true,"model":null}`,
			`{"model":"up/\"x\"","stream":true,"model":"up/\"x\""}`},
		{"chat not streaming", provider.Chat,
			`{"model":"a","stream":false}`,
			`{"model":"up/\"x\"","stream":false}`},
		{"chat stream adds options", provider.Chat,
			`{"model":"a","stream":true}`,
			`{"model":"up/\"x\"","stream":true,"stream_options":{"include_usage":true}}`},
		{"chat stream null options", provider.Chat,
			`{"stream_options":null,"model":"a","stream":true}`,
			`{"stream_options":{"include_usage":true},"model":"up/\"x\"","stream":true}`},
		{"chat stream merges options", provider.Chat,
			`{"model":"a","stream_options":{"x":12345678901234567890},"stream":true}`,
			`{"model":"up/\"x\"","stream_options":{"x":12345678901234567890,"include_usage":true},"stream":true}`},
		{"chat stream overrides false", provider.Chat,
			`{"model":"a","stream_options":{ "include_usage": false, "x":1 },"stream":true}`,
			`{"model":"up/\"x\"","stream_options":{ "include_usage": true, "x":1 },"stream":true}`},
		{"chat stream empty options", provider.Chat,
			`{"model":"a","stream_options":{},"stream":true}`,
			`{"model":"up/\"x\"","stream_options":{"include_usage":true},"stream":true}`},
	}
	for _, c := range cases {
		res, err := Request(c.format, c.format, []byte(c.in), `up/"x"`)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if string(res.Body) != c.want {
			t.Errorf("%s: body = %s, want %s", c.name, res.Body, c.want)
		}
		if res.Dropped != nil {
			t.Errorf("%s: Dropped = %q", c.name, res.Dropped)
		}
	}
}

func TestUnsignedThinking(t *testing.T) {
	request := func(messages string) string {
		return "{ \"model\":\"a\", \"messages\" : " + messages + " , \"n\":12345678901234567890 }"
	}
	const signed = `{ "type":"thinking","thinking":"b","signature":"s" }`
	const user = `{"role":"user", "content":[{"type":"thinking"}]}`
	const plain = `{"role":"assistant","content":"x"}`
	const empty = `{"role":"assistant","content":[]}`
	for name, c := range map[string]struct {
		in, want string
		dropped  bool
	}{
		"nothing to drop": {"[ " + user + ", {\"role\":\"assistant\", \"content\":[ " + signed + " ]} , " + plain + "," + empty + "]",
			"[ " + user + ", {\"role\":\"assistant\", \"content\":[ " + signed + " ]} , " + plain + "," + empty + "]", false},
		"not an array": {`"x"`, `"x"`, false},
		"unsigned": {`[` + user + `, {"role":"assistant", "content":[{"type":"thinking","thinking":"a"}, ` + signed +
			`,{"type":"thinking","signature":""},{"type":"tool_use","input":{"a":12345678901234567890}}], "x":1}]`,
			`[` + user + `,{"role":"assistant", "content":[` + signed + `,{"type":"tool_use","input":{"a":12345678901234567890}}], "x":1}]`, true},
		"message left empty": {`[` + user + `,{"role":"assistant","content":[{"type":"thinking","signature":null}]},` + user + `]`,
			`[` + user + `,` + user + `]`, true},
	} {
		res, err := Request(provider.Messages, provider.Messages, []byte(request(c.in)), "a")
		if err != nil || string(res.Body) != request(c.want) {
			t.Errorf("%s: err = %v, body = %s", name, err, res.Body)
		}
		if dropped := reflect.DeepEqual(res.Dropped, []string{"thinking"}); dropped != c.dropped || !dropped && res.Dropped != nil {
			t.Errorf("%s: Dropped = %q", name, res.Dropped)
		}
	}
	only := request(`[{"role":"assistant","content":[{"type":"thinking","thinking":"a"}]}]`)
	if _, err := Request(provider.Messages, provider.Messages, []byte(only), "a"); !errors.Is(err, ErrInvalid) {
		t.Errorf("nothing left: err = %v, want ErrInvalid", err)
	}
}

func TestSameFormatInvalid(t *testing.T) {
	for _, body := range []string{``, `{"model":`, `[]`, `null`, `{"messages":[]}`, `{"model":"a"} x`,
		`{"model":"a","stream":true,"stream_options":1}`} {
		if _, err := Request(provider.Chat, provider.Chat, []byte(body), "up"); !errors.Is(err, ErrInvalid) {
			t.Errorf("%q: err = %v, want ErrInvalid", body, err)
		}
	}
}

func TestUnsupportedPair(t *testing.T) {
	_, err := Request(provider.Chat, provider.Responses, []byte(`{"model":"a"}`), "up")
	if err == nil || errors.Is(err, ErrInvalid) {
		t.Errorf("err = %v, want a non-ErrInvalid error", err)
	}
}

func TestUnknownBlocksOutsideUserContent(t *testing.T) {
	assistant := func(kind string) string {
		return `{"model":"m","messages":[{"role":"user","content":"a"},
			{"role":"assistant","content":[{"type":"` + kind + `","x":"private"}]}]}`
	}
	system := func(kind string) string {
		return `{"model":"m","system":[{"type":"` + kind + `","x":"private"}],"messages":[{"role":"user","content":"a"}]}`
	}
	for where, body := range map[string]func(string) string{"assistant": assistant, "system": system} {
		for _, kind := range []string{"document", "image", "tool_us", "made_up_tool_result"} {
			_, err := Request(provider.Messages, provider.Chat, []byte(body(kind)), "up")
			want := `unsupported content block "` + kind + `"`
			if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), want) {
				t.Errorf("%s %s: err = %v, want ErrInvalid with %s", where, kind, err, want)
			}
		}
		for _, kind := range []string{"thinking", "redacted_thinking", "server_tool_use", "mcp_tool_use",
			"mcp_tool_result", "web_search_tool_result", "web_fetch_tool_result", "code_execution_tool_result",
			"bash_code_execution_tool_result", "text_editor_code_execution_tool_result", "tool_search_tool_result"} {
			res, err := Request(provider.Messages, provider.Chat, []byte(body(kind)), "up")
			if err != nil || !reflect.DeepEqual(res.Dropped, []string{kind}) {
				t.Errorf("%s %s: err = %v, Dropped = %q", where, kind, err, res.Dropped)
			}
		}
	}
}

func TestSplitParallelToolResults(t *testing.T) {
	image := `{"type":"image","source":{"type":"url","url":"http://i"}}`
	body := `{"model":"m","messages":[
		{"role":"assistant","content":[{"type":"tool_use","id":"a","name":"f","input":{}},
			{"type":"tool_use","id":"b","name":"f","input":{}},{"type":"tool_use","id":"c","name":"f","input":{}}]},
		{"role":"user","content":[{"type":"tool_result","tool_use_id":"a","content":[` + image + `]}]},
		{"role":"user","content":[{"type":"tool_result","tool_use_id":"b","content":"2"}]},
		{"role":"user","content":[{"type":"tool_result","tool_use_id":"c","content":"3"},{"type":"text","text":"go"}]}]}`
	res, err := Request(provider.Messages, provider.Chat, []byte(body), "up")
	if err != nil {
		t.Fatal(err)
	}
	call := func(id string) string {
		return `{"id":"` + id + `","type":"function","function":{"name":"f","arguments":"{}"}}`
	}
	want := `{"model":"up","messages":[
		{"role":"assistant","tool_calls":[` + call("a") + `,` + call("b") + `,` + call("c") + `]},
		{"role":"tool","tool_call_id":"a","content":""},
		{"role":"tool","tool_call_id":"b","content":"2"},
		{"role":"tool","tool_call_id":"c","content":"3"},
		{"role":"user","content":[{"type":"image_url","image_url":{"url":"http://i"}}]},
		{"role":"user","content":"go"}]}`
	if !reflect.DeepEqual(decode(t, res.Body), decode(t, []byte(want))) {
		t.Errorf("body = %s", res.Body)
	}
}

func TestErrorsClipTypes(t *testing.T) {
	long := strings.Repeat("é", 65)
	for name, body := range map[string]string{
		"block":       `{"model":"m","messages":[{"role":"user","content":[{"type":"` + long + `"}]}]}`,
		"assistant":   `{"model":"m","messages":[{"role":"assistant","content":[{"type":"` + long + `"}]}]}`,
		"image":       `{"model":"m","messages":[{"role":"user","content":[{"type":"image","source":{"type":"` + long + `"}}]}]}`,
		"tool_choice": `{"model":"m","tool_choice":{"type":"` + long + `"},"messages":[{"role":"user","content":"a"}]}`,
	} {
		_, err := Request(provider.Messages, provider.Chat, []byte(body), "up")
		if err == nil || strings.Count(err.Error(), "é") != 64 {
			t.Errorf("%s: err = %v, want the type cut to 64 characters", name, err)
		}
	}
}

func TestToolChoiceNamesDroppedTool(t *testing.T) {
	body := `{"model":"m","messages":[{"role":"user","content":"a"}],
		"tools":[{"type":"bash_20250124","name":"bash"},{"name":"f","input_schema":{"type":"object"}}],
		"tool_choice":{"type":"tool","name":"bash"}}`
	res, err := Request(provider.Messages, provider.Chat, []byte(body), "up")
	if err != nil {
		t.Fatal(err)
	}
	want := `{"model":"up","messages":[{"role":"user","content":"a"}],
		"tools":[{"type":"function","function":{"name":"f","parameters":{"type":"object"}}}]}`
	if !reflect.DeepEqual(decode(t, res.Body), decode(t, []byte(want))) {
		t.Errorf("body = %s", res.Body)
	}
	if want := []string{"tool:bash_20250124", "tool_choice"}; !reflect.DeepEqual(res.Dropped, want) {
		t.Errorf("Dropped = %q, want %q", res.Dropped, want)
	}
}

func TestRenameMaxTokens(t *testing.T) {
	for in, want := range map[string]string{
		`{ "a":{"max_tokens":1} , "max_tokens" : 5,"z":1.0}`: `{ "a":{"max_tokens":1} , "max_completion_tokens" : 5,"z":1.0}`,
		`{"max\u005ftokens":5}`:                              `{"max_completion_tokens":5}`,
		`{"max_tokens":5,"max_completion_tokens":6}`:         `{"max_tokens":5,"max_completion_tokens":6}`,
		`{"model":"max_tokens"}`:                             `{"model":"max_tokens"}`,
		`{}`:                                                 `{}`,
		`[1]`:                                                `[1]`,
	} {
		if got := RenameMaxTokens([]byte(in)); string(got) != want {
			t.Errorf("%s: got %s", in, got)
		}
	}
}
