package main

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"drouter/internal/config"
	"drouter/internal/engine"
	"drouter/internal/secrets"
	"drouter/internal/toolconfig"
)

type fakeHost struct {
	inPlace, autostart bool
	opened             string
}

func (h *fakeHost) InPlace() bool              { return h.inPlace }
func (h *fakeHost) MoveToApplications() error  { return nil }
func (h *fakeHost) Autostart() bool            { return h.autostart }
func (h *fakeHost) SetAutostart(on bool) error { h.autostart = on; return nil }
func (h *fakeHost) OpenURL(url string) error   { h.opened = url; return nil }
func (h *fakeHost) Language() string           { return "vi" }

const testKey = "sk-KEY-MARKER-9876"

// newAPI opens the app on a data directory without a window.
func newAPI(t *testing.T, dir string) (*API, *fakeHost, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("CODEX_HOME", "")
	h := &fakeHost{inPlace: true}
	a := &API{prefs: loadPrefs(dir), host: h}
	keys := secrets.NewMemory()
	a.session = startSession(func() (*engine.Engine, error) {
		return engine.Open(engine.Options{
			DataDir: dir, Secrets: keys, Tools: toolconfig.New(home, keys, dir), Log: slog.New(slog.NewTextHandler(openLog(dir), nil)),
		})
	}, a.opened, func() {})
	t.Cleanup(a.session.close)
	eventually(t, "running", func() bool { return a.View().Phase == PhaseRunning })
	return a, h, home
}

func company(t *testing.T) string {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Header.Get("Authorization") != "Bearer "+testKey:
			w.WriteHeader(401)
		case r.URL.Path == "/models":
			io.WriteString(w, `{"data":[{"id":"b"},{"id":"a"}]}`)
		default:
			io.WriteString(w, `{"id":"1","object":"chat.completion","model":"a","choices":[{"index":0,"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":2}}`)
		}
	}))
	t.Cleanup(s.Close)
	return s.URL
}

func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	if p, ok := errors.AsType[*Problem](err); !ok || p.Code != code {
		t.Errorf("error %v, want %s", err, code)
	}
}

func TestFirstSteps(t *testing.T) {
	dir, port := dataDir(t)
	a, h, home := newAPI(t, dir)
	var seen []string // everything that went to the interface
	see := func(v any) {
		t.Helper()
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		seen = append(seen, string(b))
	}
	view := func() View { v := a.View(); see(v); return v }
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	if v := view(); !v.Welcome || v.Port != port || v.Language != "vi" || len(v.Tools) != 3 || v.Providers == nil {
		t.Errorf("at first: %+v", v)
	}
	_, err := a.Try(t.Context())
	wantCode(t, err, "no_model")

	in := ProviderInput{Preset: "custom", BaseURL: company(t), Key: "sk-wrong-MARKER"}
	err = a.SaveProvider(t.Context(), in)
	wantCode(t, err, "bad_key")
	see(err)
	in.Key = testKey
	must(a.SaveProvider(t.Context(), in))
	list, err := a.Models(t.Context(), "custom")
	must(err)
	see(list)
	if !slices.Equal(list.Models, []string{"a", "b"}) || list.SuggestedMain != "" {
		t.Errorf("models %+v", list)
	}
	hint, err := a.KeyHint("custom")
	if must(err); hint != "9876" {
		t.Errorf("hint %q", hint)
	}
	if v := view(); !v.Welcome || len(v.Providers) != 1 || v.Providers[0].State != "ok" {
		t.Errorf("after the key: %+v", v)
	}

	must(a.SetRoutes([]config.ModelRef{{Provider: "custom", Model: "a"}}, nil))
	if v := view(); len(v.Main) != 1 || v.Main[0] != (ModelView{"custom", "a", "ok"}) {
		t.Errorf("after the model: %+v", v)
	}

	settings := filepath.Join(home, ".claude", "settings.json")
	must(errors.Join(os.MkdirAll(filepath.Dir(settings), 0o755), os.WriteFile(settings, []byte(`{"theme":"dark"}`), 0o600)))
	p, err := a.PreviewTool("claude-code")
	must(err)
	see(p)
	if len(p.Changes) == 0 {
		t.Error("an empty preview")
	}
	connected := func() bool {
		i := slices.IndexFunc(view().Tools, func(v ToolView) bool { return v.ID == "claude-code" })
		return view().Tools[i].Connected
	}
	h.inPlace = false
	wantCode(t, a.SetTool("claude-code", true), "not_in_place")
	wantCode(t, a.SetAutostart(true), "not_in_place")
	h.inPlace = true
	must(a.SetTool("claude-code", true))
	if !connected() {
		t.Error("not connected")
	}

	trial, err := a.Try(t.Context())
	must(err)
	see(trial)
	if trial.Model != "a" {
		t.Errorf("trial %+v", trial)
	}
	eventually(t, "today's numbers", func() bool { return view().Today == TodayView{1, 7, 0} })
	h.inPlace = false // disconnecting is always possible
	must(a.SetTool("claude-code", false))
	if connected() {
		t.Error("still connected")
	}
	must(a.FinishWelcome())
	if view().Welcome {
		t.Error("the first steps are not finished")
	}
	must(a.SetPaused(true))
	if got := view().Phase; got != PhasePaused {
		t.Errorf("phase %s", got)
	}
	must(a.RemoveProvider("custom"))
	if v := view(); len(v.Providers)+len(v.Main) != 0 || v.Welcome {
		t.Errorf("after removing: %+v", v)
	}

	_, _, e := a.session.state()
	key := e.LocalKey()
	a.session.close()
	must(filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(path)
		seen = append(seen, string(b))
		return err
	}))
	if len(seen) < 15 || !strings.Contains(strings.Join(seen, ""), "msg=request") {
		t.Errorf("only %d texts", len(seen))
	}
	for _, text := range seen {
		if strings.Contains(text, "MARKER") || strings.Contains(text, key) {
			t.Errorf("a key in %.300s", text)
		}
	}
}

func TestPrefs(t *testing.T) {
	dir, _ := dataDir(t)
	path := filepath.Join(dir, prefsName)
	if err := os.WriteFile(path, []byte(`{"language":"en","welcome":tru`), 0o600); err != nil {
		t.Fatal(err)
	}
	a, _, _ := newAPI(t, dir)
	if v := a.View(); v.Language != "vi" || !v.Welcome {
		t.Errorf("with a broken file: %+v", v)
	}
	wantCode(t, a.SetLanguage("xx"), "unknown")
	if err := errors.Join(a.SetLanguage("en"), a.FinishWelcome()); err != nil {
		t.Fatal(err)
	}
	if got := loadPrefs(dir).get(); got.Language != "en" || *got.Welcome {
		t.Errorf("saved %+v", got)
	}
	if left, _ := filepath.Glob(path + ".*"); left != nil {
		t.Errorf("left over: %v", left)
	}
}

func TestKeyPage(t *testing.T) {
	h := &fakeHost{}
	a := &API{host: h}
	if len(a.Presets()) != 5 {
		t.Errorf("presets %+v", a.Presets())
	}
	for _, p := range a.Presets() {
		if err := a.OpenKeyPage(p.ID); err != nil || h.opened != p.KeyURL || p.Name == "" {
			t.Errorf("%+v: %q, %v", p, h.opened, err)
		}
	}
	h.opened = ""
	for _, bad := range []string{"", "custom", "https://evil.example", "file:///etc"} {
		if a.OpenKeyPage(bad) == nil || h.opened != "" {
			t.Errorf("%q was opened", bad)
		}
	}
}

func TestLogIsLimited(t *testing.T) {
	dir := t.TempDir()
	w := openLog(dir)
	line := []byte(strings.Repeat("x", 1<<16))
	for range 100 {
		w.Write(line)
	}
	for _, name := range []string{logName, logName + ".old"} {
		if info, err := os.Stat(filepath.Join(dir, name)); err != nil || info.Size() > logSize || info.Size() == 0 {
			t.Errorf("%s: %v, %v", name, info, err)
		}
	}
}
