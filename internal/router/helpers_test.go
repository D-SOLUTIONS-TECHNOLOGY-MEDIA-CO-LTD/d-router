package router

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"drouter/internal/config"
	"drouter/internal/provider"
	"drouter/internal/secrets"
	"drouter/internal/sse"
	"drouter/internal/translate"
)

// Hosts of the providers used in the tests; the preset is also the provider ID.
var hosts = map[string]string{
	"openai":     "api.openai.com",
	"anthropic":  "api.anthropic.com",
	"deepseek":   "api.deepseek.com",
	"openrouter": "openrouter.ai",
	"gemini":     "generativelanguage.googleapis.com",
}

const (
	chatOK     = `{"id":"1","object":"chat.completion","model":"up","choices":[{"index":0,"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":2}}`
	messagesOK = `{"id":"1","type":"message","role":"assistant","model":"up","content":[{"type":"text","text":"hello"}],"stop_reason":"end_turn","usage":{"input_tokens":5,"output_tokens":2}}`

	chatRequest     = `{"model":"main","messages":[{"role":"user","content":"hi"}]}`
	chatStream      = `{"model":"main","stream":true,"messages":[{"role":"user","content":"hi"}]}`
	messagesRequest = `{"model":"main","max_tokens":10,"messages":[{"role":"user","content":"hi"}]}`
	messagesStream  = `{"model":"main","max_tokens":10,"stream":true,"messages":[{"role":"user","content":"hi"}]}`
	responsesStream = `{"model":"main","stream":true,"input":"hi"}`

	chunkRole    = "data: {\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"\"}}]}\n\n"
	chunkText    = "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hello\"}}]}\n\n"
	chunkStop    = "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n"
	chunkUsage   = "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":5,\"completion_tokens\":2}}\n\n"
	chunkDone    = "data: [DONE]\n\n"
	chatOKStream = chunkRole + chunkText + chunkStop + chunkUsage + chunkDone
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type seen struct {
	path   string
	header http.Header
	body   string
}

// fixture is a Router whose providers are local servers.
type fixture struct {
	*Router
	t        *testing.T
	clock    *clock
	secrets  secrets.Store
	client   *http.Client
	settings config.Settings
	servers  map[string]*httptest.Server

	mu       sync.Mutex
	upload   func(sent int) // called before each read of a request body
	unread   bool           // handlers get the body unread
	dial     http.RoundTripper
	handlers map[string]http.HandlerFunc
	requests map[string][]seen // by provider
}

type watchedBody struct {
	io.ReadCloser
	before func(sent int)
	sent   int
}

func (b *watchedBody) Read(p []byte) (int, error) {
	b.before(b.sent)
	n, err := b.ReadCloser.Read(p)
	b.sent += n
	return n, err
}

type rewrite struct{ f *fixture }

func (rw rewrite) RoundTrip(r *http.Request) (*http.Response, error) {
	for id, host := range hosts {
		if r.URL.Host == host && r.URL.Scheme == "https" {
			u, _ := url.Parse(rw.f.servers[id].URL)
			r = r.Clone(r.Context())
			r.URL.Scheme, r.URL.Host = u.Scheme, u.Host
			if rw.f.upload != nil {
				r.Body = &watchedBody{ReadCloser: r.Body, before: rw.f.upload}
			}
			return rw.f.dial.RoundTrip(r)
		}
	}
	rw.f.t.Errorf("request to %s", r.URL.Host)
	return nil, errors.New("unexpected host")
}

// newFixture sets up main with these models. All providers have a key.
func newFixture(t *testing.T, main ...string) *fixture {
	t.Helper()
	f := &fixture{
		t: t, dial: http.DefaultTransport, clock: &clock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)},
		secrets: secrets.NewMemory(), settings: config.Default(),
		servers: map[string]*httptest.Server{}, handlers: map[string]http.HandlerFunc{}, requests: map[string][]seen{},
	}
	for id := range hosts {
		f.settings.Providers = append(f.settings.Providers, config.Provider{ID: id, Preset: id})
		f.secrets.Set(secrets.ProviderKey(id), "key-"+id)
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body []byte
			if !f.unread {
				body, _ = io.ReadAll(r.Body)
			}
			f.mu.Lock()
			f.requests[id] = append(f.requests[id], seen{r.URL.Path, r.Header, string(body)})
			h := f.handlers[id]
			f.mu.Unlock()
			h(w, r)
		}))
		t.Cleanup(s.Close)
		f.servers[id] = s
		f.handle(id, reply(200, chatOK))
	}
	f.settings.Main = refs(t, main...)
	f.client = &http.Client{Transport: rewrite{f}}
	f.Router = New(Deps{
		Settings: func() config.Settings { return f.settings },
		Secrets:  f.secrets, HTTP: f.client, Now: f.clock.now,
		Reasoning: translate.NewReasoningCache(time.Hour, 1<<20, f.clock.now),
	})
	return f
}

func refs(t *testing.T, names ...string) []config.ModelRef {
	t.Helper()
	var out []config.ModelRef
	for _, name := range names {
		ref, err := config.ParseModelRef(name)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, ref)
	}
	return out
}

func (f *fixture) handle(id string, h http.HandlerFunc) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.handlers[id] = h
}

func (f *fixture) seen(id string) []seen {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.requests[id]
}

func (f *fixture) wantCalls(want map[string]int) {
	f.t.Helper()
	for id := range hosts {
		if got := len(f.seen(id)); got != want[id] {
			f.t.Errorf("%s got %d requests, want %d", id, got, want[id])
		}
	}
}

func (f *fixture) wantState(key string, want State) {
	f.t.Helper()
	if got := f.States()[key]; got != want {
		f.t.Errorf("state of %s = %q, want %q", key, got, want)
	}
}

// chat sends a Chat request without streaming to a model.
func (f *fixture) chat(model string) (Outcome, *sink, error) {
	f.t.Helper()
	return f.do(Call{Client: provider.Chat, Model: model, Body: []byte(chatRequest)})
}

func (f *fixture) do(c Call) (Outcome, *sink, error) {
	f.t.Helper()
	s := &sink{t: f.t}
	out, err := f.Do(context.Background(), c, s)
	return out, s, err
}

func reply(status int, body string, header ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		for i := 0; i < len(header); i += 2 {
			w.Header().Set(header[i], header[i+1])
		}
		w.WriteHeader(status)
		io.WriteString(w, body)
	}
}

func streamed(body string) http.HandlerFunc {
	return reply(200, body, "Content-Type", "text/event-stream")
}

// sink records an answer and checks the order of the calls.
type sink struct {
	t       *testing.T
	starts  int
	status  int
	header  http.Header
	events  []sse.Event
	body    []byte
	onEvent func(n int) error
}

func (s *sink) Start(status int, h http.Header) {
	s.starts++
	s.status, s.header = status, h
	if s.starts > 1 {
		s.t.Error("Start called twice")
	}
}

func (s *sink) Event(e sse.Event) error {
	if s.starts == 0 {
		s.t.Error("Event before Start")
	}
	s.events = append(s.events, e)
	if s.onEvent != nil {
		return s.onEvent(len(s.events))
	}
	return nil
}

func (s *sink) Body(b []byte) error {
	if s.starts == 0 || s.body != nil {
		s.t.Error("Body before Start or twice")
	}
	s.body = b
	return nil
}

// text returns the stream as it goes over the wire.
func (s *sink) text() string {
	var b bytes.Buffer
	for _, e := range s.events {
		sse.Write(&b, e)
	}
	return b.String()
}

func wantContains(t *testing.T, got string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(got, part) {
			t.Errorf("%q lacks %q", got, part)
		}
	}
}
