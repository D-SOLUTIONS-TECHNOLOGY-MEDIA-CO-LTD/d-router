package main

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"drouter/internal/config"
	"drouter/internal/engine"
	"drouter/internal/secrets"
	"drouter/internal/store"
)

// hanging is a keychain that answers only once it is open.
type hanging struct {
	secrets.Store
	open chan struct{}
}

func (h hanging) Get(name string) (string, error) {
	<-h.open
	return h.Store.Get(name)
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("not in time: " + what)
		}
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

// dataDir returns a data directory whose settings have a free port.
func dataDir(t *testing.T) (dir string, port int) {
	t.Helper()
	dir, port = t.TempDir(), freePort(t)
	db, err := store.Open(filepath.Join(dir, "drouter.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	settings, err := db.Load()
	if err != nil {
		t.Fatal(err)
	}
	settings.Port = port
	if err := db.Save(settings); err != nil {
		t.Fatal(err)
	}
	return dir, port
}

func opener(dir string, s secrets.Store) func() (*engine.Engine, error) {
	return func() (*engine.Engine, error) { return engine.Open(engine.Options{DataDir: dir, Secrets: s}) }
}

func wantPhase(t *testing.T, s *session, want Phase) {
	t.Helper()
	eventually(t, string(want), func() bool { phase, _, _ := s.state(); return phase == want })
}

func TestKeychainMakesUsWait(t *testing.T) {
	dir, _ := dataDir(t)
	keychain := hanging{secrets.NewMemory(), make(chan struct{})}
	begin := time.Now()
	s := startSession(opener(dir, keychain), nil, func() {})
	defer s.close()
	if phase, _, e := s.state(); phase != PhaseOpening || e != nil || time.Since(begin) > 500*time.Millisecond {
		t.Errorf("%s after %v", phase, time.Since(begin))
	}
	wantPhase(t, s, PhaseKeychain)
	if d := time.Since(begin); d < keychainAfter {
		t.Errorf("waiting after %v", d)
	}
	close(keychain.open)
	wantPhase(t, s, PhaseRunning)
}

func TestInUse(t *testing.T) {
	dir, _ := dataDir(t)
	other, err := opener(dir, secrets.NewMemory())()
	if err != nil {
		t.Fatal(err)
	}
	s := startSession(opener(dir, secrets.NewMemory()), nil, func() {})
	defer s.close()
	wantPhase(t, s, PhaseInUse)
	s.again()
	time.Sleep(50 * time.Millisecond)
	wantPhase(t, s, PhaseInUse)
	other.Close()
	s.again()
	wantPhase(t, s, PhaseRunning)
}

func TestPortBusy(t *testing.T) {
	dir, port := dataDir(t)
	ln, err := net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		t.Fatal(err)
	}
	s := startSession(opener(dir, secrets.NewMemory()), nil, func() {})
	defer s.close()
	wantPhase(t, s, PhasePortBusy)
	_, err, e := s.state()
	if !strings.Contains(err.Error(), strconv.Itoa(port)) || e == nil {
		t.Errorf("error %v, engine %v", err, e)
	}
	ln.Close()
	s.again()
	wantPhase(t, s, PhaseRunning)
	e.SetPaused(true)
	wantPhase(t, s, PhasePaused)
}

func TestOpenFails(t *testing.T) {
	broken := errors.New("broken")
	s := startSession(func() (*engine.Engine, error) { return nil, broken }, nil, func() {})
	defer s.close()
	wantPhase(t, s, PhaseFailed)
	if _, err, _ := s.state(); !errors.Is(err, broken) {
		t.Error(err)
	}
}

func TestCloseWhileOpening(t *testing.T) {
	dir, _ := dataDir(t)
	keychain := hanging{secrets.NewMemory(), make(chan struct{})}
	open, late := opener(dir, keychain), make(chan struct{})
	s := startSession(func() (*engine.Engine, error) {
		defer close(late)
		return open()
	}, nil, func() {})
	begin := time.Now()
	s.close()
	if d := time.Since(begin); d > time.Second {
		t.Errorf("took %v", d)
	}
	close(keychain.open)
	<-late // the engine that has opened now is closed again
	eventually(t, "a free data directory", func() bool {
		e, err := opener(dir, secrets.NewMemory())()
		if err != nil {
			return false
		}
		return e.Close() == nil
	})
}

func TestChangesAreLimited(t *testing.T) {
	dir, _ := dataDir(t)
	var n atomic.Int32
	s := startSession(opener(dir, secrets.NewMemory()), nil, func() { n.Add(1) })
	defer s.close()
	wantPhase(t, s, PhaseRunning)
	time.Sleep(2 * changePause)
	n.Store(0)
	_, _, e := s.state()
	for begin := time.Now(); time.Since(begin) < time.Second; time.Sleep(time.Millisecond) {
		e.SetPaused(true)
	}
	if got := n.Load(); got < 3 || got > 5 {
		t.Errorf("%d calls in a second", got)
	}
	// The last change is told as well.
	time.Sleep(2 * changePause)
	n.Store(0)
	time.Sleep(2 * changePause)
	if got := n.Load(); got != 0 {
		t.Errorf("%d calls without a change", got)
	}
}

func TestCloseDoesNotWaitForAnAnswer(t *testing.T) {
	asked := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/models" {
			io.WriteString(w, `{"data":[{"id":"a"}]}`)
			return
		}
		io.Copy(io.Discard, r.Body)
		close(asked)
		<-r.Context().Done()
	}))
	defer slow.Close()
	dir, port := dataDir(t)
	a, _, _ := newAPI(t, dir)
	if err := a.SaveProvider(t.Context(), ProviderInput{Preset: "custom", BaseURL: slow.URL, Key: testKey}); err != nil {
		t.Fatal(err)
	}
	if err := a.SetRoutes([]config.ModelRef{{Provider: "custom", Model: "a"}}, nil); err != nil {
		t.Fatal(err)
	}
	_, _, e := a.session.state()
	r, err := http.NewRequest("POST", fmt.Sprintf("http://127.0.0.1:%d/v1/chat/completions", port), strings.NewReader(`{"model":"main","messages":[{"role":"user","content":"hi"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Authorization", "Bearer "+e.LocalKey())
	r.Header.Set("Content-Type", "application/json")
	go func() {
		if resp, err := http.DefaultClient.Do(r); err == nil {
			resp.Body.Close()
		}
	}()
	<-asked
	begin := time.Now()
	a.session.close()
	if d := time.Since(begin); d > 3*time.Second {
		t.Errorf("took %v", d)
	}
}
