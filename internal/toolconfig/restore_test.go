package toolconfig

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const gatewayConfig = `{
  "env": {
    "ANTHROPIC_BASE_URL": "https://gateway.example",
    "ANTHROPIC_AUTH_TOKEN": "gateway-token",
    "ANTHROPIC_API_KEY": "` + userKey + `"
  },
  "a": 1
}
`

// A connected file from an earlier port comes back, for example from a dotfiles
// repository.
func TestOlderConnectedFile(t *testing.T) {
	forTools(t, func(e *env, c toolCase) {
		for _, again := range []bool{false, true} {
			e.write(c.file, c.existing)
			e.connect(c.id)
			old := e.read(c.file)
			for _, port := range []int{30000, 30001} {
				e.ok(e.m.Connect(c.id, Endpoint{Port: port, Key: testKey}))
			}
			e.write(c.file, old)
			if s := e.status(c.id); !s.Connected || !s.UserModified {
				e.Errorf("status %+v", s)
			}
			if again {
				e.ok(e.m.Connect(c.id, Endpoint{Port: 30002, Key: testKey}))
			}
			e.disconnect(c.id)
			e.equal(c.file, c.existing)
		}
	})
}

func TestTwoDataDirectories(t *testing.T) {
	forTools(t, func(e *env, c toolCase) {
		e.write(c.file, c.existing)
		a := e.m
		e.data = filepath.Join(filepath.Dir(e.data), "other")
		b := e.newManager()
		portA, portB := Endpoint{Port: 20777, Key: testKey}, Endpoint{Port: 20888, Key: "dr-" + strings.Repeat("b", 64)}
		e.ok(a.Connect(c.id, portA))
		e.ok(b.Connect(c.id, portB))
		e.ok(a.Connect(c.id, portA))
		e.ok(a.Disconnect(c.id))
		e.equal(c.file, c.existing)
		e.ok(b.Disconnect(c.id))
		e.equal(c.file, c.existing)
	})
}

// A list that is not in the record any more, in an older file of ours.
func TestOlderFileWithForgottenKey(t *testing.T) {
	e := newEnv(t)
	e.write(claudeFile, `{"availableModels": ["sonnet"], "a": 1}`)
	e.connect("claude-code")
	old := e.read(claudeFile)
	e.edit(claudeFile, `"availableModels"`, `"x"`)
	e.connect("claude-code")
	e.write(claudeFile, old)
	e.disconnect("claude-code")
	if got := fmt.Sprint(decoded(t, e.read(claudeFile))); got != "map[a:1]" {
		t.Errorf("got %s", got)
	}
}

func TestLostKeyKeepsUsersLocalGateway(t *testing.T) {
	for _, brokenHeader := range []bool{false, true} {
		e := newEnv(t)
		e.connect("claude-code")
		e.edit(claudeFile, "http://127.0.0.1:20777", "http://127.0.0.1:4000")
		e.edit(claudeFile, testKey, "sk-litellm-user")
		if brokenHeader {
			e.ok(os.WriteFile(e.m.vault.recordPath("claude-code"), []byte("x"), 0o600))
		} else {
			e.ok(e.secrets.Delete(keyName))
		}
		if err := e.m.Disconnect("claude-code"); !errors.Is(err, ErrOriginalsLost) {
			t.Errorf("got %v", err)
		}
		e.has(claudeFile, map[string]any{
			"env/ANTHROPIC_BASE_URL": "http://127.0.0.1:4000", "env/ANTHROPIC_AUTH_TOKEN": "sk-litellm-user",
		})
	}
}

// The hashes in the header also know a key that has not the usual form.
func TestLostKeyUsesHeader(t *testing.T) {
	e := newEnv(t)
	e.write(claudeFile, `{"a": 1}`)
	e.ok(e.m.Connect("claude-code", Endpoint{Port: 5000, Key: "odd-key"}))
	e.ok(e.secrets.Delete(keyName))
	if err := e.m.Disconnect("claude-code"); !errors.Is(err, ErrOriginalsLost) {
		t.Errorf("got %v", err)
	}
	e.equal(claudeFile, `{"a": 1}`)

	// With another token only the header can tell that the address is ours.
	e.connect("claude-code")
	e.edit(claudeFile, testKey, "users-token")
	e.ok(e.secrets.Delete(keyName))
	if err := e.m.Disconnect("claude-code"); !errors.Is(err, ErrOriginalsLost) {
		t.Errorf("got %v", err)
	}
	if got := fmt.Sprint(decoded(t, e.read(claudeFile))); got != "map[a:1 env:map[ANTHROPIC_AUTH_TOKEN:users-token]]" {
		t.Errorf("got %s", got)
	}
}

func TestDataDirectoryDeleted(t *testing.T) {
	forTools(t, func(e *env, c toolCase) {
		e.write(c.file, c.existing)
		e.connect(c.id)
		connected := e.read(c.file)
		e.ok(os.RemoveAll(e.data))
		if s := e.status(c.id); !s.Connected || s.UserModified {
			e.Errorf("status %+v", s)
		}
		if err := e.m.Disconnect(c.id); !errors.Is(err, ErrOriginalsLost) {
			e.Errorf("got %v", err)
		}
		got := e.read(c.file)
		if strings.Contains(got, "127.0.0.1") || strings.Contains(got, testKey) || !strings.Contains(got, c.edit[0]) {
			e.Errorf("got %s", got)
		}
		if s := e.status(c.id); s.Connected {
			e.Errorf("status %+v", s)
		}
		names, err := e.m.vault.backups(c.id)
		if err != nil || len(names) != 1 {
			e.Fatalf("backups %v, %v", names, err)
		}
		if b, err := e.m.vault.readBackup(c.id, names[0]); err != nil || string(b) != connected {
			e.Errorf("backup: %v", err)
		}
		e.disconnect(c.id) // nothing of ours is left

		// A broken file is an error only if our key is in it.
		e.write(c.file, "{")
		e.disconnect(c.id)
		e.write(c.file, connected[:len(connected)-3])
		if err := e.m.Disconnect(c.id); !errors.Is(err, ErrUnparsable) {
			e.Errorf("got %v", err)
		}
	})
}

func TestIgnoredFile(t *testing.T) {
	e := newEnv(t)
	for _, text := range []string{"{ // x\n}", `{"a": 1,}`, "\ufeff{/* x */}"} {
		e.write(claudeFile, text)
		err := e.m.Connect("claude-code", endpoint)
		_, perr := e.m.Preview("claude-code", endpoint)
		for _, err := range []error{err, perr} {
			if !errors.Is(err, ErrIgnoredByTool) || !errors.Is(err, ErrUnparsable) || !strings.Contains(err.Error(), "comments") {
				t.Errorf("%s: %v", text, err)
			}
		}
		e.equal(claudeFile, text)
	}
	if len(files(t, e.data)) != 0 {
		t.Error("data written")
	}

	// A comment that came later does not stop Disconnect.
	e.write(claudeFile, gatewayConfig)
	e.connect("claude-code")
	e.edit(claudeFile, "{\n", "{\n  // mine\n")
	if s := e.status("claude-code"); s.Connected || !s.UserModified {
		t.Errorf("status %+v", s)
	}
	e.disconnect("claude-code")
	e.equal(claudeFile, strings.Replace(gatewayConfig, "{\n", "{\n  // mine\n", 1))
}

func TestCredentialsStayWithTheirAddress(t *testing.T) {
	const ours = "http://127.0.0.1:20777"
	for _, c := range []struct {
		name, start string
		edit        [2]string
		reconnect   bool
		withheld    bool
		url, key    any
	}{
		{"other address", gatewayConfig, [2]string{ours, "https://new.example"}, false, true, "https://new.example", nil},
		{"and connected again", gatewayConfig, [2]string{ours, "https://new.example"}, true, true, "https://new.example", nil},
		{"address removed", gatewayConfig, [2]string{`"ANTHROPIC_BASE_URL"`, `"X"`}, false, true, nil, nil},
		{"same address", gatewayConfig, [2]string{ours, "https://gateway.example/"}, false, false, "https://gateway.example/", userKey},
		{"same, connected again", gatewayConfig, [2]string{ours, "https://gateway.example"}, true, false, "https://gateway.example", userKey},
		{"other key changed", gatewayConfig, [2]string{`"a": 1`, `"a": 2`}, false, false, "https://gateway.example", userKey},
		{"no address before", `{"env": {"ANTHROPIC_API_KEY": "` + userKey + `"}}`, [2]string{ours, "https://new.example"}, false, true, "https://new.example", nil},
		{"no credentials before", `{"a": 1}`, [2]string{ours, "https://new.example"}, false, false, "https://new.example", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			e.write(claudeFile, c.start)
			e.connect("claude-code")
			e.edit(claudeFile, c.edit[0], c.edit[1])
			if c.reconnect {
				e.connect("claude-code")
			}
			err := e.m.Disconnect("claude-code")
			if errors.Is(err, ErrCredentialsWithheld) != c.withheld || !c.withheld && err != nil {
				t.Errorf("got %v", err)
			}
			e.has(claudeFile, map[string]any{"env/ANTHROPIC_BASE_URL": c.url, "env/ANTHROPIC_API_KEY": c.key})
			if got := e.read(claudeFile); strings.Contains(got, testKey) || c.withheld && strings.Contains(got, "gateway-token") {
				t.Errorf("got %s", got)
			}
			e.disconnect("claude-code") // done, not to be repeated
		})
	}
}

func TestOpenCodeKeyStaysWithItsAddress(t *testing.T) {
	e := newEnv(t)
	e.write(openFile, `{"provider": {"d-router": {"options": {"baseURL": "https://a.example", "apiKey": "`+userKey+`"}}}}`)
	e.connect("opencode")
	e.edit(openFile, "http://127.0.0.1:20777/v1", "https://b.example")
	if err := e.m.Disconnect("opencode"); !errors.Is(err, ErrCredentialsWithheld) {
		t.Errorf("got %v", err)
	}
	e.has(openFile, map[string]any{"provider/d-router/options": map[string]any{"baseURL": "https://b.example"}})
}

func TestEqualBackupIsNotRepeated(t *testing.T) {
	e := newEnv(t)
	for range 3 {
		e.write(claudeFile, gatewayConfig)
		e.connect("claude-code")
		e.disconnect("claude-code")
	}
	if names, err := e.m.vault.backups("claude-code"); err != nil || len(names) != 1 {
		t.Errorf("%v, %v", names, err)
	}
}

func TestStaleTempFiles(t *testing.T) {
	e := newEnv(t)
	old := time.Now().Add(-2 * time.Minute)
	put := func(name string, at time.Time) {
		p := e.write(".claude/"+name, "secret")
		e.ok(os.Chtimes(p, at, at))
	}
	for _, step := range []func(string){e.connect, e.disconnect, e.disconnect} {
		put(".drouter-123", old)
		put(".drouter-456", time.Now())
		put(".drouter-notes", old)
		step("claude-code")
		e.missing(".claude/.drouter-123")
		e.read(".claude/.drouter-456")
		e.read(".claude/.drouter-notes")
	}
}
