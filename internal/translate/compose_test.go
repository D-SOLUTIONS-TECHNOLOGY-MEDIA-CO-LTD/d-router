package translate

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"drouter/internal/provider"
)

// A conversation of Codex with two parallel tools, one of them free text, sent to
// an Anthropic upstream and answered with two more calls.
func TestResponsesOverMessages(t *testing.T) {
	const request = `{"model":"m","stream":true,"instructions":"Be brief.","store":false,"reasoning":{"effort":"high"},
		"tools":[{"type":"function","name":"run","parameters":{"type":"object"}},
			{"type":"custom","name":"patch","description":"Edit","format":{"type":"grammar","syntax":"lark","definition":"start: x"}}],
		"tool_choice":"auto","parallel_tool_calls":true,
		"input":[{"role":"user","content":[{"type":"input_text","text":"Go"}]},
			{"type":"function_call","call_id":"a","name":"run","arguments":"{\"n\":12345678901234567890}"},
			{"type":"custom_tool_call","call_id":"b","name":"patch","input":"x\ny"},
			{"type":"function_call_output","call_id":"b","output":"B"},
			{"type":"function_call_output","call_id":"a","output":[{"type":"input_text","text":"A"},{"type":"input_image","image_url":"data:image/png;base64,AA=="}]}]}`
	const want = `{"model":"up","stream":true,"max_tokens":32000,"cache_control":{"type":"ephemeral"},"system":"Be brief.","tool_choice":{"type":"auto"},
		"tools":[{"name":"run","input_schema":{"type":"object"}},
			{"name":"patch","description":"Edit\n\nThe input must match this lark grammar:\nstart: x",
				"input_schema":{"type":"object","properties":{"input":{"type":"string"}},"required":["input"],"additionalProperties":false}}],
		"messages":[{"role":"user","content":[{"type":"text","text":"Go"}]},
			{"role":"assistant","content":[{"type":"tool_use","id":"a","name":"run","input":{"n":12345678901234567890}},
				{"type":"tool_use","id":"b","name":"patch","input":{"input":"x\ny"}}]},
			{"role":"user","content":[{"type":"tool_result","tool_use_id":"b","content":[{"type":"text","text":"B"}]},
				{"type":"tool_result","tool_use_id":"a","content":[{"type":"text","text":"A"}]},
				{"type":"image","source":{"type":"base64","media_type":"image/png","data":"AA=="}}]}]}`
	res, err := Request(provider.Responses, provider.Messages, []byte(request), "up")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(decode(t, res.Body), decode(t, []byte(want))) {
		t.Errorf("body = %s", res.Body)
	}
	if want := []string{"reasoning_effort", "store"}; !reflect.DeepEqual(res.Dropped, want) {
		t.Errorf("Dropped = %q, want %q", res.Dropped, want)
	}
	if !res.Hints.CustomTools["patch"] {
		t.Errorf("Hints = %+v", res.Hints)
	}

	block := func(index, id, name, partial string) []string {
		return []string{`{"type":"content_block_start","index":` + index + `,"content_block":{"type":"tool_use","id":"` + id + `","name":"` + name + `","input":{}}}`,
			`{"type":"content_block_delta","index":` + index + `,"delta":{"type":"input_json_delta","partial_json":"` + partial + `"}}`,
			`{"type":"content_block_stop","index":` + index + `}`}
	}
	events := []string{`{"type":"message_start","message":{"usage":{"input_tokens":4,"cache_read_input_tokens":5}}}`}
	events = append(events, block("0", "c", "run", `{\"n\":12345678901234567890}`)...)
	events = append(events, block("1", "d", "patch", `{\"input\":\"z\"}`)...)
	events = append(events, `{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":6}}`, `{"type":"message_stop"}`)
	s := NewStream(provider.Messages, provider.Responses, "main", res.Hints)
	if got := pushAll(t, s, named(events[0])); got != nil || s.HasContent() {
		t.Errorf("before content: %s", dump(got))
	}
	stream := pushAll(t, s, named(events[1:]...))
	const calls = `[{"type":"function_call","call_id":"c","name":"run","arguments":"{\"n\":12345678901234567890}","status":"completed"},
		{"type":"custom_tool_call","call_id":"d","name":"patch","input":"z","status":"completed"}]`
	withoutIDs := func(output any) any {
		for _, item := range output.([]any) {
			delete(item.(map[string]any), "id")
		}
		return output
	}
	last := decode(t, stream[len(stream)-1].Data).(map[string]any)
	if last["type"] != "response.completed" ||
		!reflect.DeepEqual(withoutIDs(last["response"].(map[string]any)["output"]), decode(t, []byte(calls))) {
		t.Errorf("last event = %s", stream[len(stream)-1].Data)
	}
	if s.Usage() != (Usage{9, 6}) || !s.HasContent() || s.Finish(errors.New("late")) != nil {
		t.Errorf("Usage = %+v, HasContent = %v", s.Usage(), s.HasContent())
	}

	body, usage, err := Response(provider.Messages, provider.Responses, []byte(`{"stop_reason":"tool_use","usage":{"input_tokens":4,"cache_read_input_tokens":5,"output_tokens":6},
		"content":[{"type":"tool_use","id":"c","name":"run","input":{"n":12345678901234567890}},{"type":"tool_use","id":"d","name":"patch","input":{"input":"z"}}]}`), "main", res.Hints)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(withoutIDs(decode(t, body).(map[string]any)["output"]), decode(t, []byte(calls))) || usage != (Usage{9, 6}) {
		t.Errorf("body = %s, usage = %+v", body, usage)
	}
}

func TestChainedStreamEnds(t *testing.T) {
	create := func() Stream { return NewStream(provider.Messages, provider.Responses, "main", Hints{}) }
	// The upstream closes after the stop reason.
	s := create()
	events := pushAll(t, s, dataEvents(textStart, stopWith("end_turn")))
	events = append(events, s.Finish(nil)...)
	if !strings.HasSuffix(names(events), "response.output_item.done response.completed") {
		t.Errorf("events = %s", names(events))
	}
	for name, c := range map[string]struct {
		events []string
		cause  error
	}{
		"nothing":                {nil, nil},
		"cut":                    {[]string{textStart}, nil},
		"cause wins":             {[]string{textStart, stopWith("end_turn")}, errors.New("private")},
		"invalid call at finish": {[]string{toolStart, partialJSON("{"), stopWith("tool_use")}, nil},
	} {
		s := create()
		pushAll(t, s, dataEvents(c.events...))
		content := s.HasContent()
		checkErrorEvent(t, name, provider.Responses, s.Finish(c.cause))
		if s.HasContent() != content || s.Finish(nil) != nil {
			t.Errorf("%s: changed after the end", name)
		}
	}
}

func TestChainErrors(t *testing.T) {
	// Either half may reject the request.
	for _, body := range []string{`{"input":"a","previous_response_id":"r"}`,
		`{"input":[{"role":"user","content":[{"type":"input_image","image_url":"ftp://x"}]}]}`} {
		if _, err := Request(provider.Responses, provider.Messages, []byte(body), "up"); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v", body, err)
		}
	}
	if _, _, err := Response(provider.Messages, provider.Responses, []byte(`{"error":"private"}`), "main", Hints{}); !errors.Is(err, errUpstream) {
		t.Errorf("err = %v", err)
	}
}
