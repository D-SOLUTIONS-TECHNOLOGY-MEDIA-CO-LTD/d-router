package server

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"drouter/internal/config"
	"drouter/internal/router"
	"drouter/internal/secrets"
)

func TestCalls(t *testing.T) {
	f := newFixture(t)
	for path, body := range map[string]string{
		messagesPath:  `{"model":"main","max_tokens":10,"messages":[{"role":"user","content":"hi"}]}`,
		chatPath:      chatRequest,
		responsesPath: `{"model":"up/extra","input":"hi"}`,
	} {
		w := f.do(request("POST", path, body))
		if w.Code != 200 || !strings.Contains(w.Body.String(), "hello") || w.Header().Get("Content-Type") != "application/json" {
			t.Errorf("%s: %d %s", path, w.Code, w.Body)
		}
	}
	f.wantDone(t, 3)
	for _, c := range f.calls {
		if c.outcome.Status != 200 || c.outcome.Usage.In != 5 || c.outcome.Usage.Out != 2 {
			t.Errorf("outcome %+v", c.outcome)
		}
	}

	w := f.do(request("POST", countPath, `{"model":"main","messages":[{"role":"user","content":"12345678"}]}`))
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"input_tokens":2}` {
		t.Errorf("count_tokens: %d %s", w.Code, w.Body)
	}
	f.wantDone(t, 3)
}

func TestErrorsOfTheRouter(t *testing.T) {
	f := newFixture(t)
	for _, path := range []string{messagesPath, countPath, chatPath, responsesPath} {
		m := wantError(t, f.do(request("POST", path, `{"model":"nope-MARKER"}`)), path, 404)
		if !strings.Contains(m, "up/extra") || strings.Contains(m, "MARKER") {
			t.Errorf("message %q", m)
		}
	}
	wantError(t, f.do(request("POST", responsesPath, `{"model":"main","input":7}`)), responsesPath, 400)

	f.upstream = func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(422)
		io.WriteString(w, `{"error":{"message":"bad field"}}`)
	}
	for path, body := range map[string]string{
		messagesPath: `{"model":"main","max_tokens":1,"messages":[{"role":"user","content":"hi"}]}`, chatPath: chatRequest,
	} {
		if m := wantError(t, f.do(request("POST", path, body)), path, 422); m != "bad field" {
			t.Errorf("message %q", m)
		}
	}
	f.upstream = func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) }
	if m := wantError(t, f.do(request("POST", chatPath, chatRequest)), chatPath, 500); !strings.Contains(m, "up/a/b: server error") {
		t.Errorf("message %q", m)
	}
	f.settings.Main = nil
	f.settings.Fast = nil
	wantError(t, f.do(request("POST", messagesPath, chatRequest)), messagesPath, 503)
	f.wantDone(t, 8)
}

func TestStream(t *testing.T) {
	f := newFixture(t)
	next := make(chan bool)
	f.upstream = func(w http.ResponseWriter, r *http.Request) {
		flush := http.NewResponseController(w).Flush
		io.WriteString(w, chunkText)
		flush()
		select {
		case <-next: // the first event must arrive while the upstream waits
		case <-r.Context().Done():
			return
		}
		io.WriteString(w, chunkStop+chunkDone)
	}
	s := httptest.NewServer(f)
	defer s.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	r, _ := http.NewRequestWithContext(ctx, "POST", s.URL+chatPath, strings.NewReader(chatStream))
	r.Header.Set("x-api-key", localKey)
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if h := resp.Header; h.Get("Content-Type") != "text/event-stream" || h.Get("Cache-Control") != "no-cache" {
		t.Errorf("header %v", h)
	}
	first := make([]byte, 6)
	if _, err := io.ReadFull(resp.Body, first); err != nil || string(first) != "data: " {
		t.Fatalf("%q %v", first, err)
	}
	close(next)
	rest, err := io.ReadAll(resp.Body)
	if err != nil || !strings.HasSuffix(string(rest), chunkDone) {
		t.Errorf("%q %v", rest, err)
	}
}

func TestInterruptedStream(t *testing.T) {
	f := newFixture(t)
	f.upstream = func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, chunkText) }
	w := f.do(request("POST", chatPath, chatStream))
	if n := strings.Count(w.Body.String(), `"error"`); w.Code != 200 || n != 1 {
		t.Errorf("%d error events: %s", n, w.Body)
	}
	f.wantDone(t, 1)
}

func TestCancelledCall(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	f.upstream = func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		cancel()
		<-r.Context().Done()
	}
	w := httptest.NewRecorder()
	func() {
		defer func() {
			if v := recover(); v != http.ErrAbortHandler {
				t.Errorf("recovered %v, want the connection to be aborted", v)
			}
		}()
		f.ServeHTTP(w, request("POST", chatPath, chatRequest).WithContext(ctx))
	}()
	if w.Body.Len() > 0 {
		t.Errorf("body %s", w.Body)
	}
	f.wantDone(t, 1)
	if f.log.Len() > 0 {
		t.Errorf("log %s", &f.log)
	}
}

func TestToolName(t *testing.T) {
	f := newFixture(t)
	for agent, want := range map[string]string{
		"claude-cli/2.1.0 (external, cli)": "claude-code", "Claude-CLI/1": "claude-code",
		"codex_cli_rs/0.90 (Mac OS)": "codex", "opencode/1.2": "opencode",
		"curl/8 codex": "other", "": "other",
	} {
		r := request("POST", chatPath, chatRequest)
		r.Header.Set("User-Agent", agent)
		f.calls = nil
		f.do(r)
		if len(f.calls) != 1 || f.calls[0].tool != want {
			t.Errorf("%q: %+v, want %s", agent, f.calls, want)
		}
	}
}

func TestPanic(t *testing.T) {
	f := newFixture(t)
	f.options.Settings = func() config.Settings { panic("PROMPT-MARKER") }
	f.options.Router = router.New(router.Deps{Settings: f.options.Settings, Secrets: secrets.NewMemory()})
	f.Handler = Handler(f.options)
	wantError(t, f.do(request("GET", modelsPath, "")), modelsPath, 500)
	wantError(t, f.do(request("POST", messagesPath, chatRequest)), messagesPath, 500)
	if f.wantDone(t, 1); f.calls[0].outcome.Status != 500 {
		t.Errorf("outcome %+v", f.calls[0].outcome)
	}
	log := f.log.String()
	if strings.Contains(log, "MARKER") || !strings.Contains(log, "type=string") || !strings.Contains(log, "server.TestPanic") {
		t.Errorf("log %s", log)
	}
}

func TestPanicAfterStart(t *testing.T) {
	f := newFixture(t)
	f.options.OnDone = func(string, router.Outcome, time.Duration) { panic("x") }
	s := httptest.NewServer(Handler(f.options))
	defer s.Close()
	f.upstream = func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, chunkText+chunkStop+chunkDone) }
	r, _ := http.NewRequest("POST", s.URL+chatPath, strings.NewReader(chatStream))
	r.Header.Set("x-api-key", localKey)
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if body, err := io.ReadAll(resp.Body); err == nil {
		t.Errorf("a broken answer ended as if it was complete: %s", body)
	}
}
