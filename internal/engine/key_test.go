package engine

import (
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"

	"drouter/internal/config"
	"drouter/internal/provider"
	"drouter/internal/router"
	"drouter/internal/secrets"
)

// recorder is a server that accepts any key and remembers those it was sent.
type recorder struct {
	url  string
	mu   sync.Mutex
	seen []string
}

func newRecorder(t *testing.T) *recorder {
	r := &recorder{}
	r.url = serve(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		r.seen = append(r.seen, strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer "))
		r.mu.Unlock()
		io.WriteString(w, chatReply)
	}))
	return r
}

func (r *recorder) want(t *testing.T, keys ...string) {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.seen)+len(keys) > 0 && !reflect.DeepEqual(r.seen, keys) {
		t.Errorf("keys sent %q, want %q", r.seen, keys)
	}
}

func custom(id, url string) config.Provider {
	return config.Provider{ID: id, Preset: provider.PresetCustom, BaseURL: url}
}

func TestLeftoverKeyIsNotUsed(t *testing.T) {
	f := newFixture(t)
	f.add("up", upstream(t, answer))
	f.secrets.fault(nil, errors.New("locked"))
	if f.RemoveProvider("up") == nil {
		t.Fatal("the key was deleted")
	}
	f.secrets.fault(nil, nil)

	wantErr(t, f.AddProvider(t.Context(), config.Provider{ID: "up", Preset: "openai"}, ""), provider.ErrBadKey)
	other := newRecorder(t)
	if err := f.AddProvider(t.Context(), custom("up", other.url), ""); err != nil {
		t.Fatal(err)
	}
	other.want(t, "")
	if key, err := f.secrets.Get(secrets.ProviderKey("up")); key != "" || err != nil {
		t.Errorf("stored key %q, %v; want an empty one", key, err)
	}
}

func TestNewAddressNeedsKey(t *testing.T) {
	f := newFixture(t)
	f.add("up", upstream(t, answer))
	before := f.Settings()
	other := newRecorder(t)
	for _, p := range []config.Provider{custom("up", other.url), {ID: "up", Preset: "openai"}} {
		err := f.AddProvider(t.Context(), p, "")
		if err == nil || !strings.Contains(err.Error(), "enter the API key again") {
			t.Errorf("error %v", err)
		}
	}
	other.want(t)
	if got := f.Settings(); !reflect.DeepEqual(got, before) {
		t.Errorf("settings changed: %+v", got)
	}

	// Without a stored key there is nothing to protect.
	first, second := newRecorder(t), newRecorder(t)
	for _, r := range []*recorder{first, second} {
		if err := f.AddProvider(t.Context(), custom("local", r.url), ""); err != nil {
			t.Error(err)
		}
	}
}

// The provider moves after an update without a key has compared the address, and
// before it reads the key.
func TestMoveBeforeKeyIsReused(t *testing.T) {
	f := newFixture(t)
	first, second := newRecorder(t), newRecorder(t)
	f.add("up", first.url)
	f.secrets.beforeGet = func() {
		f.secrets.mu.Lock()
		f.secrets.beforeGet = nil
		f.secrets.mu.Unlock()
		if err := f.AddProvider(t.Context(), custom("up", second.url), "sk-second-key"); err != nil {
			t.Error(err)
		}
	}
	if f.AddProvider(t.Context(), custom("up", first.url), "") == nil {
		t.Error("the update succeeded")
	}
	first.want(t, providerKey)
	second.want(t, "sk-second-key")
}

// What an update without a key relies on must not change during the check.
func TestChangeDuringUpdate(t *testing.T) {
	for name, change := range map[string]func(*fixture) error{
		"key":     func(f *fixture) error { return f.secrets.Set(secrets.ProviderKey("up"), "sk-newer") },
		"removed": func(f *fixture) error { return f.RemoveProvider("up") },
	} {
		f := newFixture(t)
		var once sync.Once
		during := func() {}
		url := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { during() }))
		f.add("up", url)
		during = func() {
			once.Do(func() {
				if err := change(f); err != nil {
					t.Error(err)
				}
			})
		}
		if f.AddProvider(t.Context(), custom("up", url), "") == nil {
			t.Errorf("%s: the update succeeded", name)
		}
	}
}

func TestLocalKeyIsRefused(t *testing.T) {
	f := newFixture(t)
	other := newRecorder(t)
	err := f.AddProvider(t.Context(), custom("loop", other.url), " "+f.LocalKey()+"\n")
	if err == nil || !strings.Contains(err.Error(), "D-Router itself") || strings.Contains(err.Error(), f.LocalKey()) {
		t.Errorf("error %v", err)
	}
	other.want(t)
	if len(f.Settings().Providers) != 0 {
		t.Error("the provider was saved")
	}
}

// A call that waits for an earlier entry still has the old address of the next one.
func TestFailoverAfterMove(t *testing.T) {
	for name, change := range map[string]func(f *fixture, url string) error{
		"moved": func(f *fixture, url string) error {
			return f.AddProvider(f.t.Context(), custom("up", url), "sk-new-key")
		},
		"replaced": func(f *fixture, url string) error {
			return errors.Join(f.RemoveProvider("up"), f.AddProvider(f.t.Context(), custom("up", url), "sk-new-key"))
		},
		"removed": func(f *fixture, _ string) error { return f.RemoveProvider("up") },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			old, moved, last := newRecorder(t), newRecorder(t), newRecorder(t)
			f.add("slow", upstream(t, func(w http.ResponseWriter, r *http.Request) {
				if err := change(f, moved.url); err != nil {
					t.Error(err)
				}
				w.WriteHeader(500)
			}))
			f.add("up", old.url)
			f.add("last", last.url)
			f.route("slow/m", "up/m", "last/m")
			f.start()
			if status, body := f.send(f.request(chatRequest)); status != 200 {
				t.Errorf("%d %s", status, body)
			}
			old.want(t, providerKey) // of the check, no call
			last.want(t, providerKey, providerKey)
			f.stop()
			if !strings.Contains(f.log.String(), "up/m: provider was changed (0)") {
				t.Errorf("log %s", f.log)
			}
			if s := f.Status().Providers; s["up"] != router.StateOK && name != "removed" || s["up/m"] != router.StateOK && name == "moved" {
				t.Errorf("states %v", s)
			}
		})
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (rt roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return rt(r) }

// The provider moves right after count_tokens has read its key.
func TestCountTokensAfterMove(t *testing.T) {
	var mu sync.Mutex
	var counted []string
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		body := `{"data":[]}`
		if strings.HasSuffix(r.URL.Path, "/count_tokens") {
			mu.Lock()
			counted = append(counted, r.Header.Get("X-Api-Key"))
			mu.Unlock()
			body = `{"input_tokens":777}`
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}
	f := newFixture(t)
	f.client = client
	f.router = router.New(router.Deps{Settings: f.Settings, Secrets: f.secrets, Key: f.keyFor, HTTP: client})
	if err := f.AddProvider(t.Context(), config.Provider{ID: "up", Preset: "anthropic"}, providerKey); err != nil {
		t.Fatal(err)
	}
	f.route("up/m")
	count := func() string {
		t.Helper()
		b, err := f.router.CountTokens(t.Context(), []byte(`{"model":"main","messages":[]}`), "main", nil)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if got := count(); !strings.Contains(got, "777") {
		t.Errorf("before: %s", got)
	}
	f.secrets.mu.Lock()
	f.secrets.onGet = func(string) {
		f.secrets.mu.Lock()
		f.secrets.onGet = nil
		f.secrets.mu.Unlock()
		if err := f.AddProvider(t.Context(), custom("up", "https://other.invalid"), "sk-new-key"); err != nil {
			t.Error(err)
		}
	}
	f.secrets.mu.Unlock()
	if got := count(); strings.Contains(got, "777") {
		t.Errorf("after: %s", got)
	}
	if !reflect.DeepEqual(counted, []string{providerKey}) {
		t.Errorf("keys sent %q", counted)
	}
}

// Between storing the key and publishing the address nobody may read the key.
func TestKeyWhileMoving(t *testing.T) {
	f := newFixture(t)
	old := custom("up", newRecorder(t).url)
	f.add("up", old.BaseURL)
	next := custom("up", newRecorder(t).url)
	f.secrets.onSet = func() {
		for _, p := range []config.Provider{old, next} {
			if key, err := f.keyFor(p); !errors.Is(err, router.ErrProviderChanged) {
				t.Errorf("read %q, %v", key, err)
			}
		}
	}
	if err := f.AddProvider(t.Context(), next, "sk-new-key"); err != nil {
		t.Fatal(err)
	}
	f.secrets.onSet = nil
	if key, err := f.keyFor(next); key != "sk-new-key" || err != nil {
		t.Errorf("read %q, %v", key, err)
	}
	if _, err := f.keyFor(old); !errors.Is(err, router.ErrProviderChanged) {
		t.Errorf("error %v", err)
	}

	// The settings cannot be saved: the old pair works again if the key was restored.
	f.secrets.onSet = func() { f.store.Close() }
	if f.AddProvider(t.Context(), old, providerKey) == nil {
		t.Fatal("the update succeeded")
	}
	if key, err := f.keyFor(next); key != "sk-new-key" || err != nil {
		t.Errorf("after a failure: read %q, %v", key, err)
	}
	f.secrets.onSet = func() { f.secrets.fault(errors.New("locked"), nil) }
	if f.AddProvider(t.Context(), old, providerKey) == nil {
		t.Fatal("the update succeeded")
	}
	f.secrets.fault(nil, nil)
	if _, err := f.keyFor(next); !errors.Is(err, router.ErrProviderChanged) {
		t.Errorf("after an unclear failure: error %v", err)
	}
}
