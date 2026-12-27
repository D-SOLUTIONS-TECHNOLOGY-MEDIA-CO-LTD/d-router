package server

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"drouter/internal/config"
	"drouter/internal/router"
	"drouter/internal/secrets"
)

const (
	localKey = "dr-local"

	messagesPath  = "/v1/messages"
	countPath     = "/v1/messages/count_tokens"
	chatPath      = "/v1/chat/completions"
	responsesPath = "/v1/responses"
	modelsPath    = "/v1/models"

	chatRequest = `{"model":"main","messages":[{"role":"user","content":"hi"}]}`
	chatStream  = `{"model":"main","stream":true,"messages":[{"role":"user","content":"hi"}]}`
	chatReply   = `{"id":"1","object":"chat.completion","model":"up","choices":[{"index":0,"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":2}}`
	chunkText   = "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hello\"}}]}\n\n"
	chunkStop   = "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n"
	chunkDone   = "data: [DONE]\n\n"
)

type done struct {
	tool    string
	outcome router.Outcome
}

// fixture is a handler whose provider "up" is a local server.
type fixture struct {
	http.Handler
	options  Options
	settings config.Settings
	upstream http.HandlerFunc
	log      bytes.Buffer

	mu    sync.Mutex
	calls []done
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{upstream: func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, chatReply) }}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { f.upstream(w, r) }))
	t.Cleanup(up.Close)
	ref := func(model string) config.ModelRef { return config.ModelRef{Provider: "up", Model: model} }
	f.settings = config.Settings{
		Port:      20000,
		Providers: []config.Provider{{ID: "up", Preset: "custom", BaseURL: up.URL}},
		Main:      []config.ModelRef{ref("a/b")},
		Fast:      []config.ModelRef{ref("small"), ref("a/b")},
		Extra:     []config.ModelRef{ref("extra")},
	}
	keys := secrets.NewMemory()
	keys.Set(secrets.ProviderKey("up"), "sk-provider")
	settings := func() config.Settings { return f.settings }
	f.options = Options{
		Router:   router.New(router.Deps{Settings: settings, Secrets: keys}),
		LocalKey: func() string { return localKey },
		Settings: settings,
		OnDone: func(tool string, o router.Outcome, d time.Duration) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.calls = append(f.calls, done{tool, o})
		},
		Log: slog.New(slog.NewTextHandler(&f.log, nil)),
	}
	f.Handler = Handler(f.options)
	return f
}

// request returns one that is authenticated.
func request(method, path, body string) *http.Request {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Host = "127.0.0.1:20777"
	r.Header.Set("Authorization", "Bearer "+localKey)
	return r
}

func (f *fixture) do(r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	f.ServeHTTP(w, r)
	return w
}

func (f *fixture) wantDone(t *testing.T, n int) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) != n {
		t.Errorf("OnDone was called %d times, want %d", len(f.calls), n)
	}
}

// wantError checks the status and that the body has the shape of the API.
func wantError(t *testing.T, w *httptest.ResponseRecorder, path string, status int) string {
	t.Helper()
	if w.Code != status {
		t.Fatalf("status %d, want %d: %s", w.Code, status, w.Body)
	}
	if got := w.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type %q", got)
	}
	var body struct {
		Type  string
		Error map[string]any
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	_, hasCode := body.Error["code"]
	if messages := strings.HasPrefix(path, messagesPath); messages != (body.Type == "error") || messages == hasCode {
		t.Errorf("wrong shape for %s: %s", path, w.Body)
	}
	message, _ := body.Error["message"].(string)
	if message == "" {
		t.Errorf("no message: %s", w.Body)
	}
	return message
}
