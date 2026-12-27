package engine

import (
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"drouter/internal/router"
	"drouter/internal/secrets"
)

func (f *fixture) changed() bool {
	select {
	case <-f.Changes():
		return true
	default:
		return false
	}
}

func (f *fixture) wantChange(what string) {
	f.t.Helper()
	eventually(f.t, "a change after "+what, f.changed)
}

func TestChanges(t *testing.T) {
	f, _, home := withTools(t)
	write(t, home+"/.claude/settings.json", claudeBefore)
	if f.changed() {
		t.Error("a change after opening")
	}
	step := func(what string, do func()) {
		t.Helper()
		do()
		f.wantChange(what)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	step("adding a provider", func() { f.add("up", upstream(t, answer)) })
	step("new routes", func() { f.route("up/m") })
	step("starting", f.start)
	step("pausing", func() { f.SetPaused(true) })
	step("going on", func() { f.SetPaused(false) })
	step("connecting", func() { must(f.ConnectTool("claude-code")) })
	step("disconnecting", func() { must(f.DisconnectTool("claude-code")) })
	step("a request", func() { f.send(f.request(chatRequest)) })
	step("a refusal", func() {
		r := f.request(chatRequest)
		r.Header.Set("x-api-key", "wrong")
		f.send(r)
	})
	step("a new port", func() { must(f.SetPort(freePort(t))) })
	step("trying a provider again", func() { must(f.RetryProvider("up")) })
	step("stopping", f.stop)
	step("removing", func() { must(f.RemoveProvider("up")) })

	for range 100 { // nobody reads
		f.SetPaused(true)
	}
	if !f.changed() || f.changed() {
		t.Error("want exactly one change")
	}
}

func TestLastErrors(t *testing.T) {
	var broken atomic.Bool
	broken.Store(true)
	f := newFixture(t)
	f.add("a", upstream(t, func(w http.ResponseWriter, r *http.Request) {
		if broken.Load() {
			w.WriteHeader(500)
			return
		}
		answer(w, r)
	}))
	f.add("b", upstream(t, answer))
	f.route("a/m", "b/m")
	f.start()
	f.send(f.request(chatRequest))
	eventually(t, "the error of a", func() bool { return len(f.Status().LastErrors) == 1 })
	if got := f.Status().LastErrors["a"]; got.Status != 500 || got.Model != "m" || got.Reason == "" || got.At.IsZero() {
		t.Errorf("last error %+v", got)
	}
	broken.Store(false)
	if err := f.RetryProvider("a"); err != nil {
		t.Fatal(err)
	}
	if n := len(f.Status().LastErrors); n != 0 {
		t.Errorf("%d errors after a retry", n)
	}

	broken.Store(true)
	f.send(f.request(chatRequest))
	eventually(t, "the second error", func() bool { return len(f.Status().LastErrors) == 1 })
	broken.Store(false)
	r := f.request(strings.ReplaceAll(chatRequest, `"main"`, `"a/m"`)) // goes there in spite of the cooldown
	if status, body := f.send(r); status != 200 {
		t.Fatal(status, body)
	}
	eventually(t, "no error after an answer", func() bool { return len(f.Status().LastErrors) == 0 })
}

func TestRetryProvider(t *testing.T) {
	f := newFixture(t)
	f.add("bad", upstream(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(401) }))
	f.route("bad/m")
	f.start()
	f.send(f.request(chatRequest))
	if got := f.Status().Providers["bad"]; got != router.StateCheckKey {
		t.Fatalf("state %q", got)
	}
	if err := f.RetryProvider("bad"); err != nil {
		t.Fatal(err)
	}
	if got := f.Status().Providers["bad"]; got != router.StateOK {
		t.Errorf("state %q", got)
	}
	if f.RetryProvider("nobody") == nil {
		t.Error("an unknown provider was accepted")
	}
}

func TestRefusals(t *testing.T) {
	f := newFixture(t)
	f.add("up", upstream(t, answer))
	f.route("up/m")
	f.start()
	send := func(key, path string) {
		r := f.request(chatRequest)
		r.Header.Set("x-api-key", key)
		r.Header.Set("User-Agent", "codex_exec/1.0 AGENT-MARKER")
		if path != "" {
			r.URL.Path = path
		}
		f.send(r)
	}
	send(f.LocalKey(), "/v1/PATH-MARKER") // tools do that in normal use
	if got := f.Status().LastRefusal; got != nil {
		t.Errorf("refusal %+v", got)
	}
	for range 5 {
		send("KEY-MARKER", "")
	}
	if got := f.Status().LastRefusal; got == nil || got.Tool != "codex" || got.At.IsZero() {
		t.Errorf("refusal %+v", got)
	}
	send(f.LocalKey(), "")
	eventually(t, "no refusal after an answer", func() bool { return f.Status().LastRefusal == nil })

	log := f.log.String()
	if n := strings.Count(log, "msg=refused"); n != 2 { // one per reason
		t.Errorf("%d lines about refusals:\n%s", n, log)
	}
	if !strings.Contains(log, `reason="wrong key"`) || strings.Contains(log, "MARKER") {
		t.Errorf("log %s", log)
	}
}

func TestKeyHint(t *testing.T) {
	f := newFixture(t)
	f.add("up", upstream(t, answer))
	for key, want := range map[string]string{"sk-abcdef1234": "1234", "12345678": "", "123456789": "6789", "": ""} {
		if err := f.secrets.Set(secrets.ProviderKey("up"), key); err != nil {
			t.Fatal(err)
		}
		if got, err := f.KeyHint("up"); err != nil || got != want {
			t.Errorf("%q: hint %q, %v", key, got, err)
		}
	}
	if _, err := f.KeyHint("nobody"); err == nil {
		t.Error("an unknown provider has a hint")
	}
}

func TestToolsAndPreview(t *testing.T) {
	f, _, home := withTools(t)
	path := home + "/.claude/settings.json"
	write(t, path, claudeBefore)
	if len(f.Tools()) != 3 {
		t.Errorf("tools %+v", f.Tools())
	}
	changes, _, err := f.PreviewTool("claude-code")
	if err != nil || len(changes) == 0 {
		t.Error(changes, err)
	}
	for _, c := range changes {
		if strings.Contains(c.Before+c.After, "user-token-0123") || strings.Contains(c.After, f.LocalKey()) {
			t.Errorf("a secret in %+v", c)
		}
	}
	if read(t, path) != claudeBefore {
		t.Error("the preview changed the file")
	}

	none := newFixture(t)
	if none.Tools() != nil {
		t.Error("tools without a manager")
	}
	if _, _, err := none.PreviewTool("codex"); err == nil {
		t.Error("a preview without a manager")
	}
}

func TestRefusalEnds(t *testing.T) {
	f, _, _ := withTools(t, realPorts)
	f.start()
	refuse := func() {
		t.Helper()
		r := f.request(chatRequest)
		r.Header.Set("x-api-key", "wrong")
		r.Header.Set("User-Agent", "codex_exec/1.0")
		f.send(r)
		if f.Status().LastRefusal == nil {
			t.Fatal("no refusal")
		}
	}
	refuse()
	if err := f.ConnectTool("codex"); err != nil { // it has the right key now
		t.Fatal(err)
	}
	if got := f.Status().LastRefusal; got != nil {
		t.Errorf("after connecting: %+v", got)
	}
	f.refusalKept = 50 * time.Millisecond
	refuse()
	for {
		select {
		case <-f.Changes():
			if f.Status().LastRefusal == nil {
				return
			}
		case <-time.After(5 * time.Second):
			t.Fatal("it stays, or nobody is told")
		}
	}
}
