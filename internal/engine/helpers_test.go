package engine

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"drouter/internal/config"
	"drouter/internal/secrets"
	"drouter/internal/store"
)

const (
	providerKey = "sk-provider-0123456789"

	chatRequest = `{"model":"main","messages":[{"role":"user","content":"hi"}]}`
	chatStream  = `{"model":"main","stream":true,"messages":[{"role":"user","content":"hi"}]}`
	chatReply   = `{"id":"1","object":"chat.completion","model":"up","choices":[{"index":0,"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":2}}`
	chunkText   = "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hello\"}}]}\n\n"
	chunkEnd    = "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"
)

// safeBuffer is a log that can be read while it is written.
type safeBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *safeBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *safeBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// failing is a secret store with faults.
type failing struct {
	secrets.Store
	mu          sync.Mutex
	get, delete error
	onSet       func()
	beforeGet   func()
	onGet       func(name string) // called after the value was read
}

func (f *failing) fault(get, del error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.get, f.delete = get, del
}

func (f *failing) Get(name string) (string, error) {
	f.mu.Lock()
	fault, beforeGet, onGet := f.get, f.beforeGet, f.onGet
	f.mu.Unlock()
	if fault != nil {
		return "", fault
	}
	if beforeGet != nil {
		beforeGet()
	}
	value, err := f.Store.Get(name)
	if onGet != nil {
		onGet(name)
	}
	return value, err
}

func (f *failing) Set(name, value string) error {
	err := f.Store.Set(name, value)
	if f.onSet != nil {
		f.onSet()
	}
	return err
}

func (f *failing) Delete(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.delete != nil {
		return f.delete
	}
	return f.Store.Delete(name)
}

type fixture struct {
	*Engine
	t       *testing.T
	dir     string
	secrets *failing
	log     *safeBuffer
}

// newFixture opens an engine that listens on any free port.
func newFixture(t *testing.T, adjust ...func(*hooks)) *fixture {
	t.Helper()
	f := &fixture{t: t, dir: t.TempDir(), secrets: &failing{Store: secrets.NewMemory()}, log: &safeBuffer{}}
	f.open(adjust...)
	return f
}

func (f *fixture) open(adjust ...func(*hooks)) {
	f.t.Helper()
	h := defaultHooks()
	h.listen = func(int) (net.Listener, error) { return listen(0) }
	h.stopLimit = 5 * time.Second
	for _, a := range adjust {
		a(&h)
	}
	log := slog.New(slog.NewTextHandler(f.log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	e, err := open(Options{DataDir: f.dir, Secrets: f.secrets, Log: log}, h)
	if err != nil {
		f.t.Fatal(err)
	}
	f.Engine = e
	f.t.Cleanup(func() { e.Close() })
}

// upstream is a provider that lists its models and answers calls with h.
func upstream(t *testing.T, h http.HandlerFunc) string {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if key := r.Header.Get("Authorization"); r.URL.Path == "/models" {
			if key != "Bearer "+providerKey {
				w.WriteHeader(http.StatusUnauthorized)
			}
			io.WriteString(w, `{"data":[]}`)
			return
		}
		h(w, r)
	}))
	t.Cleanup(s.Close)
	return s.URL
}

// modelList answers with a list if the key is right.
func modelList(list string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+providerKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		io.WriteString(w, list)
	}
}

func portOf(ln net.Listener) int { return ln.Addr().(*net.TCPAddr).Port }

func answer(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, chatReply) }

func (f *fixture) add(id, url string) {
	f.t.Helper()
	if err := f.AddProvider(f.t.Context(), config.Provider{ID: id, Preset: "custom", BaseURL: url}, providerKey); err != nil {
		f.t.Fatal(err)
	}
}

func ref(s string) config.ModelRef {
	r, err := config.ParseModelRef(s)
	if err != nil {
		panic(err)
	}
	return r
}

func refs(names ...string) (out []config.ModelRef) {
	for _, n := range names {
		out = append(out, ref(n))
	}
	return out
}

func (f *fixture) route(main ...string) {
	f.t.Helper()
	if err := f.SetRoutes(refs(main...), nil, nil); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) start() {
	f.t.Helper()
	if err := f.Start(); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) address() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.current.listener.Addr().String()
}

func (f *fixture) request(body string) *http.Request {
	r, err := http.NewRequest("POST", "http://"+f.address()+"/v1/chat/completions", strings.NewReader(body))
	if err != nil {
		f.t.Fatal(err)
	}
	r.Header.Set("x-api-key", f.LocalKey())
	return r
}

func (f *fixture) send(r *http.Request) (int, string) {
	f.t.Helper()
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		f.t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

// stream sends a streaming request and returns once the first event has arrived.
func (f *fixture) stream() *http.Response {
	f.t.Helper()
	resp, err := http.DefaultClient.Do(f.request(chatStream))
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { resp.Body.Close() })
	if _, err := io.ReadFull(resp.Body, make([]byte, 5)); err != nil {
		f.t.Fatal(err)
	}
	return resp
}

// SetPort is for tests that have no tools.
func (f *fixture) SetPort(port int) error {
	_, err := f.Engine.SetPort(port)
	return err
}

func (f *fixture) stop() {
	f.t.Helper()
	if err := f.Stop(context.Background()); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) usage() []store.Usage {
	f.t.Helper()
	u, err := f.Usage(time.Now().Add(-time.Hour))
	if err != nil {
		f.t.Fatal(err)
	}
	return u
}

func wantErr(t *testing.T, got, want error) {
	t.Helper()
	if !errors.Is(got, want) {
		t.Errorf("error %v, want %v", got, want)
	}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("not in time: " + what)
		}
	}
}
