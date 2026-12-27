package toolconfig

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"drouter/internal/secrets"
)

func TestSymlinks(t *testing.T) {
	forTools(t, func(e *env, c toolCase) {
		// settings -> hop -> dotfiles/real, relative and through a linked directory
		real := e.write("dotfiles/sub/real.json", c.existing)
		e.ok(os.Symlink(e.path("dotfiles/sub"), e.path("linked")))
		e.ok(os.Symlink("sub/real.json", e.path("dotfiles/hop")))
		e.ok(os.MkdirAll(filepath.Dir(e.path(c.file)), 0o755))
		e.ok(os.Symlink(e.path("linked")+"/../hop", e.path(c.file)))
		e.connect(c.id)
		if fi, err := os.Lstat(e.path(c.file)); err != nil || fi.Mode()&os.ModeSymlink == 0 {
			e.Fatalf("link replaced: %v %v", fi, err)
		}
		b, err := os.ReadFile(real)
		e.ok(err)
		if !strings.Contains(string(b), "127.0.0.1") {
			e.Errorf("target not edited: %s", b)
		}
		e.disconnect(c.id)
		e.equal("dotfiles/sub/real.json", c.existing)

		// a link to nothing: the target is made and removed again, the link stays
		e.ok(os.Remove(e.path(c.file)))
		e.ok(os.Symlink(e.path("dotfiles/new/later.json"), e.path(c.file)))
		e.connect(c.id)
		if fi, err := os.Lstat(e.path("dotfiles/new/later.json")); err != nil || !fi.Mode().IsRegular() {
			e.Fatalf("no target: %v", err)
		}
		e.disconnect(c.id)
		e.missing("dotfiles/new")
		if _, err := os.Readlink(e.path(c.file)); err != nil {
			e.Error(err)
		}

		e.ok(os.Remove(e.path(c.file)))
		e.ok(os.Symlink(e.path(c.file), e.path(c.file)))
		if e.m.Connect(c.id, endpoint) == nil {
			e.Error("a link to itself was accepted")
		}
	})
}

func TestModeIsKept(t *testing.T) {
	for _, mode := range []os.FileMode{0o600, 0o644, 0o640, 0o444} {
		e := newEnv(t)
		p := e.write(claudeFile, toolCases[0].existing)
		e.ok(os.Chmod(p, mode))
		for _, step := range []func(string){e.connect, e.disconnect} {
			step("claude-code")
			if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != mode {
				t.Errorf("mode %v, want %v", fi.Mode(), mode)
			}
		}
	}
}

func TestDataDirectoryHoldsNoSecret(t *testing.T) {
	forTools(t, func(e *env, c toolCase) {
		e.write(c.file, c.existing)
		e.connect(c.id)
		e.edit(c.file, c.edit[0], c.edit[1])
		e.connect(c.id)
		got := files(e.T, e.data)
		if len(got) < 2 {
			e.Fatalf("files: %v", got)
		}
		for name, text := range got {
			if strings.Contains(text, userKey) || strings.Contains(text, testKey) {
				e.Errorf("secret in %s", name)
			}
			if fi, _ := os.Stat(name); fi.Mode().Perm() != 0o600 {
				e.Errorf("%s has mode %v", name, fi.Mode())
			}
		}
	})
}

func TestBackups(t *testing.T) {
	e := newEnv(t)
	var texts []string
	for i := range 5 {
		text := fmt.Sprintf(`{"n": %d}`, i)
		texts = append(texts, text)
		e.write(claudeFile, text)
		e.connect("claude-code")
		e.connect("claude-code") // our own version is not worth a backup
		e.disconnect("claude-code")
	}
	got, err := e.m.vault.backups("claude-code")
	e.ok(err)
	if len(got) != backupsKept {
		t.Fatalf("%d backups", len(got))
	}
	for i, name := range got {
		b, err := e.m.vault.readBackup("claude-code", name)
		if err != nil || string(b) != texts[i+2] {
			t.Errorf("%s: %s, %v", name, b, err)
		}
		if _, err := e.m.vault.readBackup("opencode", name); err == nil {
			t.Error("a backup opens for another tool")
		}
	}
}

// crash is the panic of a hook that stands for the program dying: no error handling
// runs after it.
type crash struct{}

func crashing(f func() error) (crashed bool) {
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(crash); !ok {
				panic(r)
			}
			crashed = true
		}
	}()
	_ = f()
	return false
}

func TestCrashBeforeWrite(t *testing.T) {
	forTools(t, func(e *env, c toolCase) {
		for _, connected := range []bool{false, true} {
			for _, next := range []string{"disconnect", "connect"} {
				e.write(c.file, c.existing)
				if connected {
					e.connect(c.id)
				}
				before := e.read(c.file)
				e.m.beforeWrite = func(string) { panic(crash{}) }
				if !crashing(func() error { return e.m.Connect(c.id, Endpoint{Port: 5000, Key: "k2"}) }) {
					e.Fatal("no crash")
				}
				e.equal(c.file, before)
				e.m = e.newManager()
				if next == "connect" {
					e.ok(e.m.Connect(c.id, Endpoint{Port: 6000, Key: "k3"}))
					if !strings.Contains(e.read(c.file), "127.0.0.1:6000") {
						e.Error("not connected after a crash")
					}
				}
				if connected {
					e.edit(c.file, c.edit[0], c.edit[1])
				}
				e.disconnect(c.id)
				want := c.existing
				if connected {
					want = strings.Replace(want, c.edit[0], c.edit[1], 1)
				}
				e.equal(c.file, want)
			}
		}
	})
}

func TestCrashDuringDisconnect(t *testing.T) {
	forTools(t, func(e *env, c toolCase) {
		e.write(c.file, c.existing)
		e.connect(c.id)
		record := e.m.vault.recordPath(c.id)
		saved, err := os.ReadFile(record)
		e.ok(err)
		e.disconnect(c.id)
		e.ok(os.WriteFile(record, saved, 0o600)) // as if it had not been removed
		e.disconnect(c.id)
		e.equal(c.file, c.existing)
	})
}

func TestConcurrentChange(t *testing.T) {
	e := newEnv(t)
	e.write(claudeFile, `{"n": 0}`)
	n := 0
	e.m.beforeWrite = func(string) {
		if n++; n <= 2 {
			e.write(claudeFile, fmt.Sprintf(`{"n": %d}`, n))
		}
	}
	e.connect("claude-code")
	if v := fmt.Sprint(get(t, e.read(claudeFile), "n")); v != "2" || n != 3 {
		t.Errorf("n is %s after %d tries", v, n)
	}
	e.disconnect("claude-code")
	e.equal(claudeFile, `{"n": 2}`)

	// It never settles: nothing is written and nothing is remembered.
	e.m.beforeWrite = func(string) { n++; e.write(claudeFile, fmt.Sprintf(`{"n": %d}`, n)) }
	if err := e.m.Connect("claude-code", endpoint); !errors.Is(err, errChanged) {
		t.Errorf("got %v", err)
	}
	e.equal(claudeFile, fmt.Sprintf(`{"n": %d}`, n))
	if s := e.status("claude-code"); s.Connected || s.UserModified {
		t.Errorf("status %+v", s)
	}
	if entries, _ := os.ReadDir(e.path(".claude")); len(entries) != 1 {
		t.Errorf("temporary files left: %v", entries)
	}
}

func TestWriteFails(t *testing.T) {
	e := newEnv(t)
	e.write(".claude", "a file where the directory should be")
	if e.m.Connect("claude-code", endpoint) == nil {
		t.Fatal("no error")
	}
	if s := e.status("claude-code"); s.Connected || s.UserModified {
		t.Errorf("status %+v", s)
	}
}

func TestLostKey(t *testing.T) {
	forTools(t, func(e *env, c toolCase) {
		lose := map[string]func(){
			"key gone":      func() { e.ok(e.secrets.Delete(keyName)) },
			"other key":     func() { e.ok(e.secrets.Set(keyName, strings.Repeat("A", 43)+"=")) },
			"bad key":       func() { e.ok(e.secrets.Set(keyName, "x")) },
			"broken record": func() { e.ok(os.WriteFile(e.m.vault.recordPath(c.id), []byte("x"), 0o600)) },
		}
		for name, f := range lose {
			e.write(c.file, c.existing)
			e.connect(c.id)
			f()
			before := e.read(c.file)
			if s := e.status(c.id); name != "broken record" && (!s.Connected || s.UserModified) {
				e.Errorf("%s: status %+v", name, s)
			}
			if err := e.m.Connect(c.id, endpoint); !errors.Is(err, ErrOriginalsLost) {
				e.Errorf("%s: connect: %v", name, err)
			}
			e.equal(c.file, before)
			if err := e.m.Disconnect(c.id); !errors.Is(err, ErrOriginalsLost) {
				e.Errorf("%s: disconnect: %v", name, err)
			}
			got := e.read(c.file)
			if strings.Contains(got, "127.0.0.1") || strings.Contains(got, testKey) || strings.Contains(got, `"main"`) || strings.Contains(got, "d-router") {
				e.Errorf("%s: left behind: %s", name, got)
			}
			if !strings.Contains(got, c.edit[0]) {
				e.Errorf("%s: user settings are gone: %s", name, got)
			}
			e.disconnect(c.id)
			e.connect(c.id) // and it works again
			e.disconnect(c.id)
			e.equal(c.file, got)
		}
	})
}

func TestLostKeySparesUserGateway(t *testing.T) {
	e := newEnv(t)
	e.connect("claude-code")
	e.edit(claudeFile, "http://127.0.0.1:20777", "https://mine.example")
	e.edit(claudeFile, testKey, "my-token")
	e.ok(e.secrets.Delete(keyName))
	if err := e.m.Disconnect("claude-code"); !errors.Is(err, ErrOriginalsLost) {
		t.Fatal(err)
	}
	want := map[string]any{"env": map[string]any{"ANTHROPIC_BASE_URL": "https://mine.example", "ANTHROPIC_AUTH_TOKEN": "my-token"}}
	if got := decoded(t, e.read(claudeFile)); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("got %v", got)
	}
}

type lockedStore struct {
	secrets.Store
	locked bool
}

var errLocked = errors.New("keychain is locked")

func (s *lockedStore) Get(name string) (string, error) {
	if s.locked {
		return "", errLocked
	}
	return s.Store.Get(name)
}

func TestLockedKeychain(t *testing.T) {
	forTools(t, func(e *env, c toolCase) {
		store := &lockedStore{Store: e.secrets}
		e.secrets = store
		e.m = e.newManager()
		e.write(c.file, c.existing)
		e.connect(c.id)
		before := e.read(c.file)
		store.locked = true
		if s := e.status(c.id); !s.Connected || s.UserModified {
			e.Errorf("status %+v", s)
		}
		if err := e.m.Connect(c.id, endpoint); !errors.Is(err, errLocked) {
			e.Errorf("connect: %v", err)
		}
		if err := e.m.Disconnect(c.id); !errors.Is(err, errLocked) {
			e.Errorf("disconnect: %v", err)
		}
		e.equal(c.file, before)
		store.locked = false
		e.disconnect(c.id)
		e.equal(c.file, c.existing)
	})
}

// The data directory was deleted while connected: our own values must not become
// the originals.
func TestConnectOverLeftovers(t *testing.T) {
	forTools(t, func(e *env, c toolCase) {
		e.connect(c.id)
		file := e.status(c.id).File
		e.ok(os.RemoveAll(e.data))
		for range 2 {
			e.ok(e.m.Connect(c.id, Endpoint{Port: 9999, Key: testKey}))
		}
		if err := e.m.Disconnect(c.id); !errors.Is(err, ErrOriginalsLost) {
			e.Errorf("got %v", err)
		}
		e.disconnect(c.id) // said once
		b, err := os.ReadFile(file)
		e.ok(err)
		if got := decodedAs(e.T, file, string(b)); fmt.Sprint(got) != "map[]" {
			e.Errorf("got %s", b)
		}
	})
}

// Another local gateway is a setting of the user.
func TestUsersLocalGateway(t *testing.T) {
	e := newEnv(t)
	text := `{"env": {"ANTHROPIC_BASE_URL": "http://127.0.0.1:4000", "ANTHROPIC_AUTH_TOKEN": "sk-litellm"}}`
	e.write(claudeFile, text)
	e.connect("claude-code")
	e.edit(claudeFile, "{", `{"a": 1,`)
	e.disconnect("claude-code")
	e.has(claudeFile, map[string]any{"env/ANTHROPIC_BASE_URL": "http://127.0.0.1:4000", "env/ANTHROPIC_AUTH_TOKEN": "sk-litellm"})
}

func TestFailedConnectLeavesNothing(t *testing.T) {
	e := newEnv(t)
	e.m.beforeWrite = func(target string) { // makes the rename fail
		names, err := filepath.Glob(filepath.Join(filepath.Dir(target), ".drouter-*"))
		if err != nil || len(names) != 1 {
			t.Fatal(names, err)
		}
		e.ok(os.Remove(names[0]))
	}
	if e.m.Connect("claude-code", endpoint) == nil {
		t.Fatal("no error")
	}
	e.missing(".claude")

	// A directory that a crash left behind is still ours.
	e.m.beforeWrite = func(string) { panic(crash{}) }
	if !crashing(func() error { return e.m.Connect("claude-code", endpoint) }) {
		t.Fatal("no crash")
	}
	e.m = e.newManager()
	e.connect("claude-code")
	e.disconnect("claude-code")
	e.missing(".claude")
}

func TestTamperedHeader(t *testing.T) {
	e := newEnv(t)
	e.write(claudeFile, toolCases[0].existing)
	e.connect("claude-code")
	path := e.m.vault.recordPath("claude-code")
	b, err := os.ReadFile(path)
	e.ok(err)
	var s sealed
	e.ok(json.Unmarshal(b, &s))
	s.Header = []byte(strings.Replace(string(s.Header), "ANTHROPIC_MODEL", "OTHER", 1) + " ")
	b, err = json.Marshal(s)
	e.ok(err)
	e.ok(os.WriteFile(path, b, 0o600))
	if _, err := e.m.vault.load("claude-code"); !errors.Is(err, ErrOriginalsLost) {
		t.Errorf("got %v", err)
	}
}
