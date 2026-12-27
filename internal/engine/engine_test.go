package engine

import (
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"drouter/internal/config"
	"drouter/internal/provider"
	"drouter/internal/router"
	"drouter/internal/secrets"
	"drouter/internal/store"
)

func TestOpen(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a", "b")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	keys := secrets.NewMemory()
	e, err := Open(Options{DataDir: dir, Secrets: keys}) // without a log
	if err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(dir); runtime.GOOS != "windows" && info.Mode().Perm() != 0o700 {
		t.Errorf("mode %v", info.Mode())
	}
	if _, err := os.Stat(filepath.Join(dir, "drouter.db")); err != nil {
		t.Error(err)
	}
	key := e.LocalKey()
	if saved, _ := keys.Get(secrets.LocalKey); key == "" || saved != key {
		t.Errorf("local key %q, saved %q", key, saved)
	}
	if got := e.Settings(); got.Port != 20777 {
		t.Errorf("settings %+v", got)
	}
	if err := errors.Join(e.Close(), e.Close()); err != nil {
		t.Error(err)
	}
	if e.Start() == nil {
		t.Error("a closed engine was started")
	}
	if e, err = Open(Options{DataDir: dir, Secrets: keys}); err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if e.LocalKey() != key {
		t.Error("the local key has changed")
	}
}

func TestOpenErrors(t *testing.T) {
	locked := errors.New("locked")
	broken := &failing{Store: secrets.NewMemory(), get: locked}
	_, err := Open(Options{DataDir: t.TempDir(), Secrets: broken})
	if wantErr(t, err, locked); !strings.Contains(err.Error(), "keychain") {
		t.Errorf("error %v", err)
	}
	if _, err := Open(Options{Secrets: secrets.NewMemory()}); err == nil {
		t.Error("no data directory was accepted")
	}
	if _, err := Open(Options{DataDir: t.TempDir()}); err == nil {
		t.Error("no secret store was accepted")
	}

	dir := t.TempDir()
	s, err := store.Open(filepath.Join(dir, databaseName))
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(s.Save(config.Settings{Port: 1}), s.Close()); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(Options{DataDir: dir, Secrets: secrets.NewMemory()}); err == nil {
		t.Error("invalid saved settings were accepted")
	}
}

func TestPrune(t *testing.T) {
	f := newFixture(t)
	addOld := func() {
		for _, days := range []int{29, 31} {
			if err := f.store.AddUsage(store.Usage{At: time.Now().AddDate(0, 0, -days)}); err != nil {
				t.Fatal(err)
			}
		}
	}
	count := func() int {
		u, err := f.Usage(time.Time{})
		if err != nil {
			t.Fatal(err)
		}
		return len(u)
	}
	addOld()
	f.Close()
	f.open(func(h *hooks) { h.pruneEvery = 20 * time.Millisecond })
	if n := count(); n != 1 {
		t.Errorf("%d records after Open, want 1", n)
	}
	addOld()
	eventually(t, "pruning while open", func() bool { return count() == 2 })
}

func TestAddProvider(t *testing.T) {
	f := newFixture(t)
	url := upstream(t, answer)
	p := config.Provider{ID: "up", Preset: "custom", BaseURL: url}
	key := func() string {
		k, err := f.secrets.Get(secrets.ProviderKey("up"))
		if err != nil {
			return err.Error()
		}
		return k
	}
	none := secrets.ErrNotFound.Error()

	for name, c := range map[string]struct {
		p    config.Provider
		key  string
		want error
	}{
		"wrong key":      {p, "sk-wrong", provider.ErrBadKey},
		"no key":         {p, "", provider.ErrBadKey},
		"offline":        {config.Provider{ID: "up", Preset: "custom", BaseURL: "http://127.0.0.1:1"}, providerKey, provider.ErrOffline},
		"catalog no key": {config.Provider{ID: "up", Preset: "openai"}, " \n", provider.ErrBadKey},
		"bad ID":         {config.Provider{ID: "a/b", Preset: "custom", BaseURL: url}, providerKey, nil},
		"bad preset":     {config.Provider{ID: "up", Preset: "nope"}, providerKey, nil},
	} {
		err := f.AddProvider(t.Context(), c.p, c.key)
		if err == nil || c.want != nil && !errors.Is(err, c.want) {
			t.Errorf("%s: error %v, want %v", name, err, c.want)
		}
		if len(f.Settings().Providers) != 0 || key() != none {
			t.Fatalf("%s: something was saved", name)
		}
	}

	if err := f.AddProvider(t.Context(), p, " "+providerKey+"\n"); err != nil {
		t.Fatal(err)
	}
	if key() != providerKey {
		t.Error("the key was not trimmed")
	}
	f.route("up/m")

	// An update keeps the position, the routes and, without a new one, the key.
	other := upstream(t, answer)
	p.BaseURL = other + " "
	if err := f.AddProvider(t.Context(), p, ""); err != nil {
		t.Fatal(err)
	}
	got := f.Settings()
	if len(got.Providers) != 1 || got.Providers[0].BaseURL != other || len(got.Main) != 1 || key() != providerKey {
		t.Errorf("after the update: %+v", got)
	}
	wantErr(t, f.AddProvider(t.Context(), p, "sk-wrong"), provider.ErrBadKey)
	if key() != providerKey {
		t.Error("a rejected key was saved")
	}
}

// The key must not change between the check and the saving.
func TestKeyChangedDuringUpdate(t *testing.T) {
	f := newFixture(t)
	p := config.Provider{ID: "up", Preset: "custom", BaseURL: upstream(t, answer)}
	f.add(p.ID, p.BaseURL)
	before := f.Settings()
	p.BaseURL = serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.secrets.Set(secrets.ProviderKey("up"), "sk-newer")
	}))
	if f.AddProvider(t.Context(), p, "") == nil {
		t.Error("a key that was not checked is used")
	}
	if got := f.Settings(); !reflect.DeepEqual(got, before) {
		t.Errorf("settings changed: %+v", got)
	}
}

func TestAddProviderWithoutKey(t *testing.T) {
	f := newFixture(t)
	local := http.NewServeMux()
	local.HandleFunc("/models", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `{"data":null}`) })
	local.HandleFunc("/chat/completions", answer)
	p := config.Provider{ID: "local", Preset: "custom", BaseURL: serve(t, local)}
	for range 2 { // new, then an update
		if err := f.AddProvider(t.Context(), p, ""); err != nil {
			t.Fatal(err)
		}
	}
	f.route("local/m")
	f.start()
	if status, body := f.send(f.request(chatRequest)); status != 200 {
		t.Errorf("%d %s", status, body)
	}
}

// A failure while saving must leave no trace.
func TestSaveFails(t *testing.T) {
	f := newFixture(t)
	f.add("up", upstream(t, answer))
	f.route("up/m")
	before := f.Settings()

	p := before.Providers[0]
	f.secrets.onSet = func() { f.store.Close() } // after the key was stored
	if f.AddProvider(t.Context(), config.Provider{ID: "new", Preset: "custom", BaseURL: p.BaseURL}, providerKey) == nil {
		t.Error("AddProvider succeeded")
	}
	f.secrets.onSet = nil
	if _, err := f.secrets.Get(secrets.ProviderKey("new")); !errors.Is(err, secrets.ErrNotFound) {
		t.Error("the new key was left behind")
	}

	f.secrets.Set(secrets.ProviderKey("up"), "sk-old")
	if f.AddProvider(t.Context(), p, providerKey) == nil {
		t.Error("AddProvider succeeded")
	}
	if key, _ := f.secrets.Get(secrets.ProviderKey("up")); key != "sk-old" {
		t.Error("the old key was not restored")
	}
	if f.RemoveProvider("up") == nil || f.SetRoutes(nil, nil, nil) == nil || f.SetPort(23456) == nil {
		t.Error("a change that was not saved succeeded")
	}
	if key, _ := f.secrets.Get(secrets.ProviderKey("up")); key != "sk-old" {
		t.Error("the key of a provider that is still there was deleted")
	}
	if got := f.Settings(); !reflect.DeepEqual(got, before) {
		t.Errorf("settings changed: %+v", got)
	}
}

func TestRemoveProvider(t *testing.T) {
	f := newFixture(t)
	url := upstream(t, answer)
	f.add("a", url)
	f.add("b", url)
	if err := f.SetRoutes(refs("a/1", "b/1"), refs("a/2"), refs("b/2", "a/3")); err != nil {
		t.Fatal(err)
	}
	locked := errors.New("locked")
	f.secrets.fault(nil, locked)
	wantErr(t, f.RemoveProvider("a"), locked)
	got := f.Settings()
	if len(got.Providers) != 1 || !reflect.DeepEqual([][]config.ModelRef{got.Main, got.Extra}, [][]config.ModelRef{refs("b/1"), refs("b/2")}) || len(got.Fast) != 0 {
		t.Errorf("settings %+v", got)
	}
	f.secrets.fault(nil, nil)
	if err := f.RemoveProvider("a"); err != nil { // again, for the key
		t.Error(err)
	}
	if _, err := f.secrets.Get(secrets.ProviderKey("a")); !errors.Is(err, secrets.ErrNotFound) {
		t.Error("the key is still there")
	}
	if f.RemoveProvider("a") == nil {
		t.Error("an unknown provider was removed")
	}

	f.secrets.Delete(secrets.ProviderKey("b"))
	if err := f.RemoveProvider("b"); err != nil {
		t.Errorf("missing key: %v", err)
	}
	if got := f.Settings(); len(got.Main)+len(got.Extra)+len(got.Providers) != 0 {
		t.Errorf("settings %+v", got)
	}
}

func TestSetRoutes(t *testing.T) {
	f := newFixture(t)
	f.add("up", upstream(t, answer))
	main := refs("up/1", "up/2")
	if err := f.SetRoutes(main, refs("up/1"), nil); err != nil { // the same model in two lists
		t.Fatal(err)
	}
	main[0].Model = "changed"
	f.Settings().Main[0].Model = "changed"
	want := f.Settings()
	if want.Main[0].Model != "1" {
		t.Error("the settings share memory with the caller")
	}
	for _, bad := range [][]config.ModelRef{refs("nope/1"), refs("up/1", "up/2", "up/1"), {{Provider: "up"}}} {
		for i := range 3 {
			lists := make([][]config.ModelRef, 3)
			lists[i] = bad
			if f.SetRoutes(lists[0], lists[1], lists[2]) == nil {
				t.Errorf("%v was accepted", bad)
			}
		}
	}
	if got := f.Settings(); !reflect.DeepEqual(got, want) {
		t.Errorf("settings changed: %+v", got)
	}
	f.Close()
	f.open()
	if got := f.Settings(); !reflect.DeepEqual(got.Main, want.Main) {
		t.Errorf("saved %+v, want %+v", got, want)
	}
}

func TestStatus(t *testing.T) {
	f := newFixture(t)
	f.add("bad", upstream(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(401) }))
	f.add("up", upstream(t, answer))
	f.route("bad/m", "up/m")

	now := time.Now()
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	for _, u := range []store.Usage{
		{At: midnight.Add(-time.Millisecond), InTokens: 1000, Switched: true},
		{At: midnight, InTokens: 10, OutTokens: 1},
	} {
		if err := f.store.AddUsage(u); err != nil {
			t.Fatal(err)
		}
	}
	if s := f.Status(); s.Running || s.Paused || s.Port != 20777 || s.Requests != 1 || s.Tokens != 11 || s.Switched != 0 {
		t.Errorf("status %+v", s)
	}
	f.start()
	r := f.request(chatRequest)
	r.Header.Set("User-Agent", "codex_exec/1.0 SECRET-AGENT")
	f.send(r)                      // by the second
	f.send(f.request(chatRequest)) // the first is skipped now
	f.SetPaused(true)
	if status, _ := f.send(f.request(chatRequest)); status != 503 {
		t.Errorf("status %d while paused", status)
	}
	if s := f.Status(); !s.Running || !s.Paused {
		t.Errorf("status %+v", s)
	}
	f.stop()
	s := f.Status()
	if s.Running || s.Requests != 3 || s.Tokens != 11+14 || s.Switched != 1 ||
		s.Providers["bad"] != router.StateCheckKey || s.Providers["up"] != router.StateOK {
		t.Errorf("status %+v", s)
	}
	u, err := f.Usage(midnight.Add(time.Millisecond))
	if err != nil || len(u) != 2 {
		t.Fatal(u, err)
	}
	first := u[0]
	if !first.Switched {
		first = u[1]
	}
	if first.Tool != "codex" || first.Provider != "up" || first.Model != "m" || first.Status != 200 || first.InTokens != 5 || first.OutTokens != 2 {
		t.Errorf("usage %+v", first)
	}

	// A new key takes the provider back in.
	if err := f.AddProvider(t.Context(), f.Settings().Providers[0], ""); err != nil {
		t.Fatal(err)
	}
	if got := f.Status().Providers["bad"]; got != router.StateOK {
		t.Errorf("state %q", got)
	}
}

func TestSwitched(t *testing.T) {
	a, b := ref("a/m"), ref("b/m")
	failed := func(refs ...config.ModelRef) (out []router.Attempt) {
		for _, r := range refs {
			out = append(out, router.Attempt{Ref: r})
		}
		return out
	}
	for name, c := range map[string]struct {
		o    router.Outcome
		want bool
	}{
		"first":                {router.Outcome{Ref: a, Status: 200}, false},
		"second":               {router.Outcome{Ref: b, Status: 200, Attempts: failed(a)}, true},
		"first, interrupted":   {router.Outcome{Ref: a, Status: 200, Attempts: failed(a)}, false},
		"second, interrupted":  {router.Outcome{Ref: b, Status: 200, Attempts: failed(a, b)}, true},
		"rejected by second":   {router.Outcome{Ref: b, Status: 400, Attempts: failed(a, b)}, false},
		"none":                 {router.Outcome{Status: 502, Attempts: failed(a, b)}, false},
		"cancelled for second": {router.Outcome{Ref: b, Attempts: failed(a)}, false},
	} {
		if got := switched(c.o); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}
