package e2e

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"drouter/internal/provider"
	"drouter/internal/sse"
)

// Every provider has its own key.
const keyMark = "sk-provider-secret-"

// hosts are the real addresses of the providers. Requests to them go to the fake
// ones, requests to anything else fail.
var hosts = map[string]string{
	"api.anthropic.com": "anthropic", "api.openai.com": "openai", "generativelanguage.googleapis.com": "gemini",
}

var paths = map[string]provider.Format{
	"/v1/messages": provider.Messages, "/v1/responses": provider.Responses,
	"/v1/chat/completions": provider.Chat, "/v1beta/openai/chat/completions": provider.Chat,
}

// entry is one thing a provider sees in a request, whatever the format.
type entry struct{ kind, id, name, text string }

// upstream plays all providers. It checks every request.
type upstream struct {
	t      *testing.T
	server *httptest.Server

	mu     sync.Mutex
	script []answer // by turn
	seen   []seen
	fault  func(http.ResponseWriter, *http.Request, string) bool // answers itself if true
	agent  map[provider.Format]string                            // User-Agent of the tool, by its format
	refuse bool                                                  // a call without its data gets 400 and is no error of the test
}

type seen struct {
	provider string
	format   provider.Format
	stream   bool
	entries  []entry
}

func newUpstream(t *testing.T, script []answer) *upstream {
	u := &upstream{t: t, script: script, agent: map[provider.Format]string{}}
	u.server = httptest.NewServer(u)
	t.Cleanup(u.server.Close)
	return u
}

// RoundTrip leads the addresses of the catalogue to the fake server.
func (u *upstream) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Scheme != "https" || hosts[r.URL.Host] == "" {
		u.t.Errorf("request to %s", r.URL.Host)
		return nil, fmt.Errorf("no such host")
	}
	target, _ := url.Parse(u.server.URL)
	r = r.Clone(r.Context())
	r.Host = r.URL.Host
	r.URL.Scheme, r.URL.Host = "http", target.Host
	return http.DefaultTransport.RoundTrip(r)
}

func (u *upstream) requests() []seen {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]seen(nil), u.seen...)
}

func (u *upstream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	name := hosts[r.Host]
	u.checkHeader(name, r)
	if r.Method == http.MethodGet { // the list of models, to check a key
		io.WriteString(w, `{"data":[]}`)
		return
	}
	raw, _ := io.ReadAll(r.Body)
	var body object
	if err := json.Unmarshal(raw, &body); err != nil {
		u.t.Errorf("%s: %v", name, err)
	}
	format := paths[r.URL.Path]
	if format == "" || format == provider.Messages != (name == "anthropic") {
		u.t.Errorf("%s was called at %s", name, r.URL.Path)
	}
	for _, private := range privateValues {
		if strings.Contains(string(raw), private) {
			u.t.Errorf("%s: %q in the body", name, private)
		}
	}
	if body["model"] != "model-of-"+name {
		u.t.Errorf("%s: model %v", name, body["model"])
	}
	stream := body["stream"] == true
	entries := u.read(name, format, body)
	if u.refuse && slices.ContainsFunc(entries, func(e entry) bool { return e.kind == "unsigned" }) {
		w.WriteHeader(http.StatusBadRequest)
		io.WriteString(w, `{"error":{"code":400,"message":"a function call has no thought_signature","status":"INVALID_ARGUMENT"}}`)
		return
	}

	u.mu.Lock()
	u.seen = append(u.seen, seen{name, format, stream, entries})
	fault, script := u.fault, u.script
	u.mu.Unlock()
	if fault != nil && fault(w, r, name) {
		return
	}
	turn := 0
	for i, e := range entries {
		if e.kind == "result" && entries[i-1].kind != "result" { // the last one of the turn before
			turn++
		}
	}
	if turn >= len(script) {
		u.t.Errorf("%s: request number %d", name, turn+1)
		w.WriteHeader(http.StatusTeapot)
		return
	}
	if stream {
		w.Header().Set("Content-Type", "text/event-stream")
		streamAnswer(w, name, format, script[turn])
	} else {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(wholeAnswer(name, format, script[turn]))
	}
}

func (u *upstream) checkHeader(name string, r *http.Request) {
	key := r.Header.Get("X-Api-Key")
	if name != "anthropic" {
		key = strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	} else if r.Header.Get("Authorization") != "" || r.Header.Get("Anthropic-Version") == "" {
		u.t.Errorf("anthropic: header %v", names(r.Header))
	}
	if key != keyMark+name {
		u.t.Errorf("%s got another key", name)
	}
	if r.Method == http.MethodPost {
		want := "D-Router/dev"
		if own := u.agent[paths[r.URL.Path]]; own != "" {
			want = own
		}
		if got := r.Header.Get("User-Agent"); got != want {
			u.t.Errorf("%s: User-Agent %q, want %q", name, got, want)
		}
	}
	for header, values := range r.Header {
		for _, private := range privateValues {
			if strings.Contains(strings.Join(values, " "), private) {
				u.t.Errorf("%s: a value of the tool in the header %s", name, header)
			}
		}
	}
}

func names(h http.Header) (all []string) {
	for name := range h {
		all = append(all, name)
	}
	return all
}

// fields are the top-level fields a provider may get besides the output limit. Real ones
// refuse, or silently ignore, what they do not know.
var fields = map[provider.Format][]string{
	provider.Messages:  {"model", "system", "messages", "tools", "stream", "cache_control"},
	provider.Chat:      {"model", "messages", "tools", "stream", "stream_options"},
	provider.Responses: {"model", "instructions", "input", "tools", "stream", "store", "include"},
}

// limitField is the name of the output limit. OpenAI has a newer one for Chat.
func limitField(name string, format provider.Format) string {
	switch {
	case format == provider.Responses:
		return "max_output_tokens"
	case format == provider.Chat && name == "openai":
		return "max_completion_tokens"
	}
	return "max_tokens"
}

// wantTools are the definitions of the tools, complete, as each format writes them.
func wantTools(format provider.Format) (all []any) {
	for _, t := range toolDefs {
		one := object{"name": t.name, "description": t.description}
		switch format {
		case provider.Messages:
			one["input_schema"] = schema(t.params)
		case provider.Chat:
			one["parameters"] = schema(t.params)
			one = object{"type": "function", "function": one}
		case provider.Responses:
			one["type"], one["strict"], one["parameters"] = "function", false, schema(t.params)
		}
		all = append(all, one)
	}
	return all
}

// read turns a request into entries. It fails the test if a field is not of the
// format, or if the tools or the output limit are not what the tool sent.
func (u *upstream) read(name string, format provider.Format, body object) (all []entry) {
	add := func(kind, id, tool, text string) { all = append(all, entry{kind, id, tool, text}) }
	limit := limitField(name, format)
	for field := range body {
		if field != limit && !slices.Contains(fields[format], field) {
			u.t.Errorf("%s: %s does not know the field %s", name, format, field)
		}
	}
	if body[limit] != float64(maxTokens) {
		u.t.Errorf("%s: %s is %v, want %d", name, limit, body[limit], maxTokens)
	}
	got, _ := json.Marshal(body["tools"])
	want, _ := json.Marshal(wantTools(format))
	if !sameJSON(string(got), string(want)) {
		u.t.Errorf("%s: tools %s, want %s", name, got, want)
	}
	switch format {
	case provider.Chat:
		for _, m := range list(body["messages"]) {
			role := str(at(m, "role"))
			if role == "developer" {
				role = "system"
			}
			if role == "tool" {
				add("result", str(at(m, "tool_call_id")), "", content(at(m, "content")))
				continue
			}
			if text := content(at(m, "content")); text != "" {
				add(role, "", "", text)
			}
			for _, one := range list(at(m, "tool_calls")) {
				id := str(at(one, "id"))
				add("call", id, str(at(one, "function", "name")), str(at(one, "function", "arguments")))
				// This provider refuses a call without the data it sent with it.
				if name == "gemini" && strings.HasPrefix(id, "gemini_") && at(one, "extra_content", "google", "thought_signature") != "sign-"+id {
					if u.refuse {
						add("unsigned", id, "", "")
						continue
					}
					u.t.Errorf("gemini: the signature of %s is missing", id)
				}
			}
		}
		if body["stream"] == true && at(body, "stream_options", "include_usage") != true {
			u.t.Errorf("%s: no usage asked for", name)
		}
	case provider.Responses:
		add("system", "", "", str(body["instructions"]))
		for _, item := range list(body["input"]) {
			switch at(item, "type") {
			case "function_call":
				add("call", str(at(item, "call_id")), str(at(item, "name")), str(at(item, "arguments")))
			case "function_call_output":
				add("result", str(at(item, "call_id")), "", content(at(item, "output")))
			case "message":
				add(str(at(item, "role")), "", "", content(at(item, "content")))
			case "reasoning":
			default:
				u.t.Errorf("%s: item %v", name, at(item, "type"))
			}
		}
	case provider.Messages:
		add("system", "", "", content(body["system"]))
		previous := ""
		for _, m := range list(body["messages"]) {
			role := str(at(m, "role"))
			if role == previous {
				u.t.Errorf("%s: two %s messages in a row", name, role)
			}
			previous = role
			if s, ok := at(m, "content").(string); ok {
				add(role, "", "", s)
			}
			for _, b := range list(at(m, "content")) {
				switch at(b, "type") {
				case "text":
					add(role, "", "", str(at(b, "text")))
				case "tool_use":
					input, _ := json.Marshal(at(b, "input"))
					add("call", str(at(b, "id")), str(at(b, "name")), string(input))
				case "tool_result":
					add("result", str(at(b, "tool_use_id")), "", content(at(b, "content")))
				case "thinking":
					if at(b, "signature") != "sign-anthropic" {
						u.t.Errorf("%s: thinking of someone else", name)
					}
				default:
					u.t.Errorf("%s: block %v", name, at(b, "type"))
				}
			}
		}
	}
	return all
}

// content joins the text of a string or of a list of parts.
func content(v any) string {
	text := str(v)
	for _, part := range list(v) {
		text += str(at(part, "text"))
	}
	return text
}

// wholeAnswer is the answer of a provider without streaming. The calls get IDs of the
// provider.
func wholeAnswer(name string, format provider.Format, a answer) object {
	usage := object{"prompt_tokens": 11, "completion_tokens": 7, "total_tokens": 18}
	switch format {
	case provider.Chat:
		message := object{"role": "assistant", "content": nil}
		reason := "stop"
		if a.text != "" {
			message["content"] = a.text
		}
		var calls []any
		for _, c := range a.calls {
			calls, reason = append(calls, chatCall(name, c)), "tool_calls"
		}
		if calls != nil {
			message["tool_calls"] = calls
		}
		return object{"id": "c1", "object": "chat.completion", "created": 1, "model": "m", "usage": usage,
			"choices": []any{object{"index": 0, "message": message, "finish_reason": reason}}}
	case provider.Responses:
		return object{"id": "resp_1", "object": "response", "created_at": 1, "status": "completed", "model": "m",
			"output": responseItems(name, a), "usage": object{"input_tokens": 11, "output_tokens": 7, "total_tokens": 18}}
	}
	reason := "end_turn"
	blocks := []any{object{"type": "thinking", "thinking": "hm", "signature": "sign-anthropic"}}
	if a.text != "" {
		blocks = append(blocks, object{"type": "text", "text": a.text})
	}
	for _, c := range a.calls {
		blocks, reason = append(blocks, object{"type": "tool_use", "id": name + c.id, "name": c.name, "input": json.RawMessage(c.args)}), "tool_use"
	}
	return object{"id": "msg_1", "type": "message", "role": "assistant", "model": "m", "content": blocks,
		"stop_reason": reason, "stop_sequence": nil, "usage": object{"input_tokens": 11, "output_tokens": 7}}
}

func chatCall(name string, c call) object {
	one := object{"id": name + c.id, "type": "function", "function": object{"name": c.name, "arguments": c.args}}
	if name == "gemini" {
		one["extra_content"] = object{"google": object{"thought_signature": "sign-" + name + c.id}}
	}
	return one
}

func responseItems(name string, a answer) []any {
	var items []any
	if a.text != "" {
		items = append(items, object{"type": "message", "id": "m1", "role": "assistant", "status": "completed",
			"content": []any{object{"type": "output_text", "text": a.text, "annotations": []any{}}}})
	}
	for _, c := range a.calls {
		items = append(items, object{"type": "function_call", "id": "fc" + c.id, "call_id": name + c.id, "name": c.name,
			"arguments": c.args, "status": "completed"})
	}
	return items
}

// pieces cuts a text into parts of three characters.
func pieces(s string) (all []string) {
	for r := []rune(s); len(r) > 0; {
		n := min(3, len(r))
		all, r = append(all, string(r[:n])), r[n:]
	}
	return all
}

// trickle cuts the stream into small writes that do not respect characters.
type trickle struct{ w http.ResponseWriter }

func (t trickle) Write(p []byte) (int, error) {
	for rest := p; len(rest) > 0; {
		n := min(41, len(rest))
		if _, err := t.w.Write(rest[:n]); err != nil {
			return 0, err
		}
		http.NewResponseController(t.w).Flush()
		rest = rest[n:]
	}
	return len(p), nil
}

func streamAnswer(rw http.ResponseWriter, name string, format provider.Format, a answer) {
	w := trickle{rw}
	send := func(event string, data object) {
		if event != "" {
			data["type"] = event
		}
		raw, _ := json.Marshal(data)
		sse.Write(w, sse.Event{Name: event, Data: raw})
	}
	whole := wholeAnswer(name, format, a)
	switch format {
	case provider.Chat:
		chunk := func(delta object, reason any) {
			send("", object{"id": "c1", "object": "chat.completion.chunk", "created": 1, "model": "m",
				"choices": []any{object{"index": 0, "delta": delta, "finish_reason": reason}}})
		}
		chunk(object{"role": "assistant", "content": ""}, nil)
		for _, p := range pieces(a.text) {
			chunk(object{"content": p}, nil)
		}
		for i, c := range a.calls {
			first := chatCall(name, c)
			first["index"] = i
			first["function"].(object)["arguments"] = ""
			chunk(object{"tool_calls": []any{first}}, nil)
			for _, p := range pieces(c.args) {
				chunk(object{"tool_calls": []any{object{"index": i, "function": object{"arguments": p}}}}, nil)
			}
		}
		chunk(object{}, at(whole["choices"], 0, "finish_reason"))
		send("", object{"id": "c1", "object": "chat.completion.chunk", "created": 1, "model": "m", "choices": []any{}, "usage": whole["usage"]})
		io.WriteString(w, "data: [DONE]\n\n")
	case provider.Responses:
		send("response.created", object{"response": object{"id": "resp_1", "status": "in_progress", "output": []any{}}})
		for i, item := range responseItems(name, a) {
			send("response.output_item.added", object{"output_index": i, "item": item})
			for _, p := range pieces(a.text) {
				send("response.output_text.delta", object{"output_index": i, "content_index": 0, "item_id": "m1", "delta": p})
			}
			send("response.output_item.done", object{"output_index": i, "item": item})
		}
		send("response.completed", object{"response": whole})
	case provider.Messages:
		send("message_start", object{"message": object{"id": "msg_1", "type": "message", "role": "assistant", "model": "m",
			"content": []any{}, "stop_reason": nil, "usage": object{"input_tokens": 11, "output_tokens": 1}}})
		for i, b := range whole["content"].([]any) {
			b := b.(object)
			delta := func(d object) { send("content_block_delta", object{"index": i, "delta": d}) }
			start := func(block object) { send("content_block_start", object{"index": i, "content_block": block}) }
			switch b["type"] {
			case "thinking":
				start(object{"type": "thinking", "thinking": "", "signature": ""})
				delta(object{"type": "thinking_delta", "thinking": b["thinking"]})
				delta(object{"type": "signature_delta", "signature": b["signature"]})
			case "text":
				start(object{"type": "text", "text": ""})
				for _, p := range pieces(a.text) {
					delta(object{"type": "text_delta", "text": p})
				}
			case "tool_use":
				start(object{"type": "tool_use", "id": b["id"], "name": b["name"], "input": object{}})
				for _, p := range pieces(string(b["input"].(json.RawMessage))) {
					delta(object{"type": "input_json_delta", "partial_json": p})
				}
			}
			send("content_block_stop", object{"index": i})
		}
		send("message_delta", object{"delta": object{"stop_reason": whole["stop_reason"], "stop_sequence": nil}, "usage": object{"output_tokens": 7}})
		send("message_stop", object{})
	}
}

// sameJSON compares arguments as values: layout and order may differ.
func sameJSON(a, b string) bool {
	var x, y any
	return json.Unmarshal([]byte(a), &x) == nil && json.Unmarshal([]byte(b), &y) == nil && reflect.DeepEqual(x, y)
}
