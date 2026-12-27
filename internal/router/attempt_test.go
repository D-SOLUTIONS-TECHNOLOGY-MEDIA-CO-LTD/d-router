package router

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"drouter/internal/provider"
	"drouter/internal/secrets"
	"drouter/internal/version"
)

var toolHeader = http.Header{
	"Authorization": {"Bearer local"}, "X-Api-Key": {"local"}, "Api-Key": {"local"}, "X-Goog-Api-Key": {"local"},
	"Cookie": {"a=local"}, "Origin": {"local"}, "Referer": {"local"}, "Forwarded": {"local"},
	"X-Forwarded-For": {"local"}, "Proxy-Authorization": {"local"}, "Te": {"local"},
	"Connection": {"keep-alive, x-hop"}, "X-Hop": {"local"}, "Accept-Encoding": {"local"},
	"Content-Encoding": {"local"}, "Content-Length": {"99999"}, "Host": {"local"},
	"X-Corp-Auth": {"local"}, "X-Authentik-Jwt": {"local"}, "X-Amz-Security-Token": {"local"}, "X-Client-Secret": {"local"},
	"X-Apikey": {"local"}, "Session_id": {"local"}, "X-Cookies": {"local"}, "X-Db-Password": {"local"}, "Aws-Credentials": {"local"},
	"Anthropic-Beta": {"b1", "b2"}, "User-Agent": {"tool/1"}, "X-Custom": {"c"},
}

func TestHeaders(t *testing.T) {
	f := newFixture(t, "anthropic/a", second)
	f.handle("anthropic", reply(200, messagesOK))
	send := func(model string, extra ...string) http.Header {
		t.Helper()
		h := toolHeader.Clone()
		for i := 0; i < len(extra); i += 2 {
			h.Set(extra[i], extra[i+1])
		}
		if _, _, err := f.do(Call{Client: provider.Messages, Model: model, Body: []byte(messagesRequest), Header: h}); err != nil {
			t.Fatal(err)
		}
		id, _, _ := strings.Cut(model, "/")
		got := f.seen(id)[len(f.seen(id))-1].header
		for name, values := range got {
			if strings.Contains(strings.Join(values, " "), "local") {
				t.Errorf("%s: header %s = %v was passed on", model, name, values)
			}
		}
		return got
	}

	same := send("anthropic/a")
	if same.Get("X-Api-Key") != "key-anthropic" || same.Get("Authorization") != "" || same.Get("Anthropic-Version") != "2023-06-01" ||
		len(same["Anthropic-Beta"]) != 2 || same.Get("User-Agent") != "tool/1" || same.Get("X-Custom") != "c" ||
		same.Get("Content-Type") != "application/json" {
		t.Errorf("same format: %v", same)
	}
	if got := send("anthropic/a", "Anthropic-Version", "2030-01-01").Get("Anthropic-Version"); got != "2030-01-01" {
		t.Errorf("anthropic-version = %s", got)
	}

	other := send(second)
	if other.Get("Authorization") != "Bearer key-gemini" || other.Get("User-Agent") != "D-Router/"+version.Version ||
		other.Get("Anthropic-Beta") != "" || other.Get("X-Custom") != "" || other.Get("Accept") != "application/json" {
		t.Errorf("other format: %v", other)
	}
	if toolHeader.Get("Authorization") == "" {
		t.Error("the header of the call was modified")
	}
	if f.client.CheckRedirect != nil {
		t.Error("the HTTP client was modified")
	}
}

// Every format has a provider that gets the tool's header.
func TestHeadersInAllFormats(t *testing.T) {
	const responsesOK = `{"id":"r","object":"response","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"hi"}]}]}`
	for _, c := range []struct {
		client              provider.Format
		id, request, answer string
		beta                string // a header the provider knows
	}{
		{provider.Messages, "anthropic", messagesRequest, messagesOK, "Anthropic-Beta"},
		{provider.Chat, "openai", chatRequest, chatOK, "Openai-Beta"},
		{provider.Responses, "openai", `{"model":"main","input":"hi"}`, responsesOK, "Openai-Beta"},
	} {
		for _, stream := range []bool{false, true} {
			f := newFixture(t, c.id+"/a")
			f.handle(c.id, reply(200, c.answer))
			h := http.Header{"X-Corp-Auth": {"secret"}, "x-corp-auth": {"secret"}, "X-Custom": {"c"}, c.beta: {"b"}}
			// The answer to a streaming call has the wrong form here. Only the request counts.
			_, _, err := f.do(Call{Client: c.client, Model: "main", Body: []byte(c.request), Header: h, Stream: stream})
			if err != nil && !stream {
				t.Fatalf("%s: %v", c.client, err)
			}
			seen := f.seen(c.id)
			if len(seen) == 0 {
				t.Fatalf("%s: no request", c.client)
			}
			if got := seen[0].header; got.Get("X-Corp-Auth") != "" || got.Get(c.beta) != "b" || got.Get("X-Custom") != "c" {
				t.Errorf("%s stream=%v: %v", c.client, stream, got)
			}
		}
	}
}

func TestResponseHeader(t *testing.T) {
	f := newFixture(t, first)
	f.handle("deepseek", reply(200, chatOK, "Set-Cookie", "a=b", "X-Request-Id", "r1", "Content-Type", "application/json; x=y"))
	_, s, err := f.chat("main")
	if err != nil {
		t.Fatal(err)
	}
	if len(s.header) != 2 || s.header.Get("X-Request-Id") != "r1" || s.header.Get("Content-Type") != "application/json" {
		t.Errorf("header = %v", s.header)
	}
	if string(s.body) != chatOK {
		t.Errorf("body = %s", s.body)
	}
	f.handle("deepseek", streamed(chatOKStream))
	_, s, _ = f.do(Call{Client: provider.Chat, Model: "main", Body: []byte(chatStream), Stream: true})
	if s.header.Get("Content-Type") != "text/event-stream" {
		t.Errorf("header = %v", s.header)
	}
}

func TestKeylessProvider(t *testing.T) {
	f := newFixture(t, first)
	f.secrets.Set(secrets.ProviderKey("deepseek"), "")
	if _, _, err := f.chat("main"); err != nil {
		t.Fatal(err)
	}
	if got := f.seen("deepseek")[0].header["Authorization"]; got != nil {
		t.Errorf("Authorization = %v", got)
	}
}

func TestUpstreamFormat(t *testing.T) {
	for _, c := range []struct {
		client provider.Format
		model  string
		path   string
	}{
		{provider.Responses, "openai/a", "/v1/responses"},
		{provider.Chat, "openai/a", "/v1/chat/completions"},
		{provider.Messages, "openai/a", "/v1/chat/completions"},
		{provider.Messages, "anthropic/a", "/v1/messages"},
		{provider.Responses, "anthropic/a", "/v1/messages"},
		{provider.Responses, "deepseek/a", "/chat/completions"},
	} {
		f := newFixture(t, c.model)
		body := map[provider.Format]string{
			provider.Messages: messagesRequest, provider.Chat: chatRequest, provider.Responses: `{"model":"m","input":"hi"}`,
		}[c.client]
		f.do(Call{Client: c.client, Model: "main", Body: []byte(body)})
		id, _, _ := strings.Cut(c.model, "/")
		if got := f.seen(id); len(got) != 1 || got[0].path != c.path {
			t.Errorf("%s to %s: %+v", c.client, c.model, got)
		}
	}
}

func TestMaxTokensName(t *testing.T) {
	for id, want := range map[string]string{"openai": `"max_completion_tokens":10`, "deepseek": `"max_tokens":10`} {
		f := newFixture(t, id+"/a")
		f.do(Call{Client: provider.Messages, Model: "main", Body: []byte(messagesRequest)})
		wantContains(t, f.seen(id)[0].body, want)
	}
}

// OpenRouter takes Messages for all models, but not all that Claude Code sends.
func TestOpenRouterFormats(t *testing.T) {
	for _, c := range []struct {
		client     provider.Format
		model, end string
	}{
		{provider.Messages, "anthropic/claude-x", "/messages"},
		{provider.Messages, "~anthropic/claude-latest", "/messages"},
		{provider.Messages, "openai/gpt-x", "/chat/completions"},
		{provider.Chat, "anthropic/claude-x", "/chat/completions"},
		{provider.Responses, "anthropic/claude-x", "/chat/completions"},
	} {
		f := newFixture(t, "openrouter/"+c.model)
		body := map[provider.Format]string{provider.Messages: messagesRequest,
			provider.Chat:      `{"model":"main","messages":[{"role":"user","content":"x"}]}`,
			provider.Responses: `{"model":"main","input":"x"}`}[c.client]
		f.do(Call{Client: c.client, Model: "main", Body: []byte(body)})
		if got := f.seen("openrouter")[0].path; got != "/api/v1"+c.end {
			t.Errorf("%s, %s: sent to %s, want %s", c.client, c.model, got, c.end)
		}
	}
}

// A tool loop that another provider began has no reasoning of DeepSeek.
func TestForeignToolLoop(t *testing.T) {
	const body = `{"model":"main","max_tokens":10,"messages":[{"role":"user","content":"x"},` +
		`{"role":"assistant","content":[{"type":"tool_use","id":"foreign","name":"read","input":{}}]},` +
		`{"role":"user","content":[{"type":"tool_result","tool_use_id":"foreign","content":"y"}]}]}`
	for id, want := range map[string]bool{"deepseek": true, "openrouter": false} {
		f := newFixture(t, id+"/a")
		f.do(Call{Client: provider.Messages, Model: "main", Body: []byte(body)})
		if got := strings.Contains(f.seen(id)[0].body, `"reasoning_content":""`); got != want {
			t.Errorf("%s: empty reasoning_content %v, want %v", id, got, want)
		}
	}
}

func errorBody(t *testing.T, err error) (message, code string) {
	t.Helper()
	var rejected *RejectedError
	if !errors.As(err, &rejected) {
		t.Fatalf("err = %v", err)
	}
	var v struct {
		Error struct{ Message, Code string }
	}
	if err := json.Unmarshal(rejected.Body(), &v); err != nil {
		t.Fatal(err)
	}
	return v.Error.Message, v.Error.Code
}

func TestContextOverflow(t *testing.T) {
	const (
		anthropic = `{"type":"error","error":{"type":"invalid_request_error","message":"prompt is too long: 9 tokens > 8 maximum"}}`
		openai    = `{"error":{"message":"Too much.","type":"invalid_request_error","code":"context_length_exceeded"}}`
		deepseek  = `{"error":{"message":"This model's maximum context length is 8 tokens.","code":"invalid_request_error"}}`
		gemini    = `[{"error":{"code":400,"message":"The input token count (9) exceeds the maximum number of tokens allowed (8).","status":"INVALID_ARGUMENT"}}]`
	)
	const (
		router = `{"error":{"code":400,"message":"Provider returned error","metadata":{"raw":"{\"error\":{\"message\":\"maximum context length is 8\"}}"}}}`
		llama  = `{"error":{"code":400,"message":"too big","type":"exceed_context_size_error"}}`
		output = `{"type":"error","error":{"message":"input length and max_tokens exceed context limit: 9 + 1 > 8"}}`
	)
	failed := "event: response.failed\ndata: {\"type\":\"response.failed\",\"response\":{\"error\":{\"code\":\"context_length_exceeded\",\"message\":\"Too much.\"}}}\n\n"
	for _, c := range []struct {
		name    string
		client  provider.Format
		model   string
		handler http.HandlerFunc
		message string
	}{
		{"same", provider.Messages, "anthropic/a", reply(400, anthropic), "prompt is too long: 9 tokens > 8 maximum"},
		{"code", provider.Messages, "openai/a", reply(400, openai), "prompt is too long: Too much."},
		{"message", provider.Messages, "deepseek/a", reply(400, deepseek), "prompt is too long: This model's maximum context length is 8 tokens."},
		{"array", provider.Chat, "gemini/a", reply(400, gemini), "The input token count (9) exceeds the maximum number of tokens allowed (8)."},
		{"translated", provider.Responses, "anthropic/a", reply(400, anthropic), "prompt is too long: 9 tokens > 8 maximum"},
		{"event", provider.Responses, "openai/a", streamed(failed), "Too much."},
		{"wrapped", provider.Messages, "deepseek/a", reply(400, router), "prompt is too long: maximum context length is 8"},
		{"wrapped in 200", provider.Messages, "deepseek/a", reply(200, router), "prompt is too long: maximum context length is 8"},
		{"size", provider.Chat, "deepseek/a", reply(400, llama), "too big"},
		{"limit", provider.Messages, "anthropic/a", reply(400, output), "prompt is too long: input length and max_tokens exceed context limit: 9 + 1 > 8"},
		{"200 body", provider.Messages, "deepseek/a", reply(200, openai), "prompt is too long: Too much."},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t, c.model, "deepseek/other")
			id, _, _ := strings.Cut(c.model, "/")
			f.handle(id, c.handler)
			call := Call{Client: c.client, Model: "main", Body: []byte(messagesRequest)}
			switch {
			case c.client == provider.Chat:
				call.Body = []byte(chatRequest)
			case c.client == provider.Responses:
				call.Body, call.Stream = []byte(responsesStream), true
			}
			out, _, err := f.do(call)
			message, code := errorBody(t, err)
			wantCode := "context_length_exceeded"
			if c.client == provider.Messages {
				wantCode = ""
			}
			if message != c.message || code != wantCode || out.Status != 400 {
				t.Errorf("message %q, code %q, outcome %+v", message, code, out)
			}
			f.wantCalls(map[string]int{id: 1})
			f.wantState(c.model, StateOK)
		})
	}
}

func TestRejectedMessage(t *testing.T) {
	long := strings.Repeat("é", 995) + "key-deepseek" + "tail"
	for body, want := range map[string]string{
		`{"error":{"message":"bad key-deepseek here"}}`: "bad [redacted] here",
		`{"error":"plain"}`:                             "plain",
		`{"message":"top"}`:                             "top",
		`{"detail":"fastapi"}`:                          "fastapi",
		`<html>`:                                        "The provider rejected the request (HTTP 400).",
		`{"detail":[{"msg":"x"}]}`:                      "The provider rejected the request (HTTP 400).",
		`{"error":{"message":"` + long + `"}}`:          strings.Repeat("é", 995) + "[reda",
	} {
		f := newFixture(t, first)
		f.handle("deepseek", reply(400, body))
		_, _, err := f.chat("main")
		if got, _ := errorBody(t, err); got != want {
			t.Errorf("%.60s: %q", body, got)
		}
	}
}

func TestRedact(t *testing.T) {
	const key = `ab/c+d&"e f"`
	for _, form := range []string{
		key, `ab%2Fc%2Bd%26%22e+f%22`, `ab%2Fc+d&%22e%20f%22`, `ab/c+d&\"e f\"`, `ab/c+d\u0026\"e f\"`,
	} {
		if got := redact("bad <"+form+">", key); got != "bad <[redacted]>" {
			t.Errorf("%s: %s", form, got)
		}
	}
	if got := redact("ollama is not valid", "ollama"); got != "ollama is not valid" {
		t.Errorf("short key: %s", got)
	}
}

func TestDroppedNames(t *testing.T) {
	const body = `{"model":"main","max_tokens":10,"x_secret":"zq9","messages":[{"role":"user","content":"hi"}]}`
	f := newFixture(t, first, "anthropic/a")
	call := Call{Client: provider.Messages, Model: "main", Body: []byte(body)}
	if out, _, err := f.do(call); err != nil || len(out.Dropped) != 1 || out.Dropped[0] != "x_secret" {
		t.Errorf("%+v, %v", out, err)
	}
	// Those of an entry that did not end the call are left out.
	f.handle("deepseek", reply(500, ""))
	f.handle("anthropic", reply(200, messagesOK))
	if out, _, err := f.do(call); err != nil || out.Dropped != nil {
		t.Errorf("%+v, %v", out, err)
	}
	f.handle("deepseek", reply(422, ""))
	if out, _, err := f.do(Call{Client: provider.Messages, Model: first, Body: []byte(body)}); err == nil || len(out.Dropped) != 1 {
		t.Errorf("rejected: %+v, %v", out, err)
	}
}

// Data that the client's format cannot carry goes back with the tool result.
func TestReasoningIsRestored(t *testing.T) {
	const message = `{"role":"assistant","reasoning_content":"think","tool_calls":[{"index":0,"id":"c1","type":"function","function":{"name":"f","arguments":"{}"},"extra_content":{"sig":"s"}}]}`
	const next = `{"model":"main","max_tokens":10,"messages":[{"role":"user","content":"hi"},` +
		`{"role":"assistant","content":[{"type":"tool_use","id":"c1","name":"f","input":{}}]},` +
		`{"role":"user","content":[{"type":"tool_result","tool_use_id":"c1","content":"ok"}]}]}`
	head := `data: {"choices":[{"index":0,"delta":` + message + "}]}\n\n"
	for name, c := range map[string]struct {
		handler http.HandlerFunc
		stream  bool
		stored  bool
	}{
		"body":          {reply(200, `{"choices":[{"index":0,"message":`+message+`,"finish_reason":"tool_calls"}]}`), false, true},
		"stream":        {streamed(head + strings.Replace(chunkStop, `"stop"`, `"tool_calls"`, 1) + chunkDone), true, true},
		"broken stream": {streamed(head), true, false},
	} {
		f := newFixture(t, first)
		f.handle("deepseek", c.handler)
		body := messagesRequest
		if c.stream {
			body = messagesStream
		}
		if _, _, err := f.do(Call{Client: provider.Messages, Model: "main", Body: []byte(body), Stream: c.stream}); (err == nil) != c.stored {
			t.Fatalf("%s: %v", name, err)
		}
		f.do(Call{Client: provider.Messages, Model: "main", Body: []byte(next)})
		sent := f.seen("deepseek")[1].body
		if strings.Contains(sent, `"reasoning_content":"think"`) != c.stored || strings.Contains(sent, `"extra_content":{"sig":"s"}`) != c.stored {
			t.Errorf("%s: sent %s", name, sent)
		}
		f.deps.Reasoning = nil
		f.do(Call{Client: provider.Messages, Model: "main", Body: []byte(body), Stream: c.stream})
	}
}

// Only silence of the upstream counts, not the time the tool takes to read.
func TestIdleLimit(t *testing.T) {
	f := newFixture(t, first)
	f.limits.idle = 200 * time.Millisecond
	f.handle("deepseek", func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, chunkText)
		w.(http.Flusher).Flush()
		time.Sleep(100 * time.Millisecond)
		io.WriteString(w, chunkStop+chunkDone)
	})
	s := &sink{t: t, onEvent: func(n int) error {
		if n == 1 {
			time.Sleep(300 * time.Millisecond)
		}
		return nil
	}}
	if _, err := f.Do(context.Background(), Call{Client: provider.Chat, Model: "main", Body: []byte(chatStream), Stream: true}, s); err != nil {
		t.Fatal(err)
	}
}
