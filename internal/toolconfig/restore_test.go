package toolconfig

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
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
		e.write(c.file, connected+"{")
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

// Two data directories connect and disconnect in every order, with up to four
// connects. In the end the original values are back, or a Disconnect said that they
// are lost.
func TestTwoDataDirectoriesInAnyOrder(t *testing.T) {
	other := Endpoint{Port: 20888, Key: "dr-" + strings.Repeat("b", 64)}
	for _, c := range []struct {
		name, id, file, start string
		second                Endpoint
		mayLose               bool
	}{
		{"claude-code", "claude-code", claudeFile, toolCases[0].existing, other, false},
		{"same endpoint", "claude-code", claudeFile, gatewayConfig, endpoint, false},
		{"only an address", "claude-code", claudeFile, `{"env": {"ANTHROPIC_BASE_URL": "https://gateway.example"}}`, other, false},
		// We write a list only if there is one, so a second connection may not have it.
		// Then the first cannot tell whether the user removed the list.
		{"list", "claude-code", claudeFile, `{"availableModels": ["sonnet"], "a": 1}`, other, true},
		{"no file", "claude-code", claudeFile, "", other, false},
		{"opencode", "opencode", openFileC, toolCases[1].existing, other, true},
		{"codex", "codex", codexPath, toolCases[2].existing, other, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			var orders []string
			limit, count := 4, 208
			if c.id != "codex" && !fullTests { // Codex has the most intricate way back
				limit, count = 3, 35
			}
			run := func(t *testing.T, order string) {
				e := newEnv(t)
				if c.start != "" {
					e.write(c.file, c.start)
				}
				managers := map[byte]*Manager{'A': e.m}
				e.data += "2"
				managers['B'] = e.newManager()
				ends := map[byte]Endpoint{'A': endpoint, 'B': c.second}
				var lost []string
				for i := 0; i < len(order); i += 2 {
					who := order[i]
					if order[i+1] == '+' {
						e.ok(managers[who].Connect(c.id, ends[who]))
						e.has(c.file, map[string]any{}) // it can be read
						continue
					}
					if err := managers[who].Disconnect(c.id); errors.Is(err, ErrOriginalsLost) {
						lost = append(lost, order[i:i+2])
					} else if err != nil {
						t.Fatalf("%s: %v", order, err)
					}
				}
				want, got := map[string]any{}, map[string]any{}
				if c.start != "" {
					want = decodedAs(t, c.file, c.start).(map[string]any)
				}
				if _, err := os.Stat(e.path(c.file)); err == nil {
					got = decodedAs(t, c.file, e.read(c.file)).(map[string]any)
				}
				if c.mayLose && len(lost) > 0 {
					for _, list := range []string{"availableModels", "enabled_providers"} {
						if got[list] == nil {
							delete(want, list)
						}
					}
				}
				if !reflect.DeepEqual(got, want) {
					t.Errorf("%s: lost by %v, got %v", order, lost, got)
				}
			}
			var next func(order string, connects int, on map[byte]bool)
			next = func(order string, connects int, on map[byte]bool) {
				if order != "" && !on['A'] && !on['B'] {
					orders = append(orders, order)
				}
				for _, who := range []byte("AB") {
					if order == "" && who == 'B' {
						continue // the same with other names
					}
					with := maps.Clone(on)
					if with[who] = true; connects < limit {
						next(order+string(who)+"+", connects+1, with)
					}
					if with[who] = false; on[who] {
						next(order+string(who)+"-", connects, with)
					}
				}
			}
			next("", 0, map[byte]bool{})
			if len(orders) != count {
				t.Errorf("%d orders", len(orders))
			}
			const parts = 4
			for part := range parts {
				t.Run(fmt.Sprint(part), func(t *testing.T) {
					t.Parallel()
					for i := part; i < len(orders); i += parts {
						run(t, orders[i])
					}
				})
			}
		})
	}
}

// With all our keys gone the originals come back. One key left means that the user
// changed the rest.
func TestConnectionTakenOut(t *testing.T) {
	const url = `"ANTHROPIC_BASE_URL": "https://mine.example"`
	for _, c := range []struct {
		name, after string
		again       bool
		want        map[string]any
		withheld    bool
	}{
		{"all keys", `{"env": {"FOO": "1"}, "a": 2}`, false, map[string]any{
			"env/ANTHROPIC_BASE_URL": "https://gateway.example", "env/ANTHROPIC_AUTH_TOKEN": "gateway-token",
			"env/ANTHROPIC_API_KEY": userKey, "env/FOO": "1", "a": json.Number("2"),
		}, false},
		{"all keys, connected again", `{}`, true, map[string]any{
			"env/ANTHROPIC_BASE_URL": "https://gateway.example", "env/ANTHROPIC_AUTH_TOKEN": "gateway-token", "env/ANTHROPIC_API_KEY": userKey,
		}, false},
		{"the same credential", `{"env": {"ANTHROPIC_API_KEY": "` + userKey + `"}}`, false, map[string]any{
			"env/ANTHROPIC_BASE_URL": "https://gateway.example", "env/ANTHROPIC_AUTH_TOKEN": "gateway-token", "env/ANTHROPIC_API_KEY": userKey,
		}, false},
		{"a switch that is off", `{"env": {"CLAUDE_CODE_USE_BEDROCK": "0"}}`, false, map[string]any{
			"env/ANTHROPIC_BASE_URL": "https://gateway.example", "env/CLAUDE_CODE_USE_BEDROCK": "0",
		}, false},
		{"not the address", `{"env": {` + url + `}}`, false, map[string]any{
			"env/ANTHROPIC_BASE_URL": "https://mine.example", "env/ANTHROPIC_AUTH_TOKEN": nil, "env/ANTHROPIC_API_KEY": nil,
		}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			e.write(claudeFile, gatewayConfig)
			e.connect("claude-code")
			e.write(claudeFile, c.after)
			if c.again {
				e.connect("claude-code")
			}
			if err := e.m.Disconnect("claude-code"); errors.Is(err, ErrCredentialsWithheld) != c.withheld || !c.withheld && err != nil {
				t.Errorf("got %v", err)
			}
			e.has(claudeFile, c.want)
		})
	}
}

// A credential or switch the user added does not get to the original address, whether
// our connection is still there or not.
func TestNewCredentialsStayAwayFromOldAddress(t *testing.T) {
	env := func(more string) string {
		return `{"env": {"ANTHROPIC_BASE_URL": "https://gateway.example", "ANTHROPIC_AUTH_TOKEN": "gw"` + more + `}}`
	}
	for _, start := range []string{env(""), env(`, "ANTHROPIC_API_KEY": "` + userKey + `"`), `{"env": {"ANTHROPIC_BASE_URL": "https://gateway.example"}}`} {
		for _, add := range [][2]string{{"ANTHROPIC_API_KEY", "sk-new-personal"}, {"CLAUDE_CODE_USE_BEDROCK", "1"}, {"ANTHROPIC_AUTH_TOKEN", "new-token"}, {"ANTHROPIC_CUSTOM_HEADERS", "X-New: 1"}} {
			for _, replaced := range []bool{false, true} {
				for connects := range 3 {
					e := newEnv(t)
					e.write(claudeFile, start)
					e.connect("claude-code")
					if replaced {
						e.write(claudeFile, `{"env": {"`+add[0]+`": "`+add[1]+`"}}`)
					} else {
						if strings.Contains(e.read(claudeFile), add[0]) {
							e.edit(claudeFile, `"`+add[0]+`"`, `"X"`)
						}
						e.edit(claudeFile, `"env": {`, `"env": {"`+add[0]+`": "`+add[1]+`",`)
					}
					for range connects {
						e.connect("claude-code")
					}
					if err := e.m.Disconnect("claude-code"); !errors.Is(err, ErrCredentialsWithheld) {
						t.Errorf("%v, %v, %d connects: got %v", add, replaced, connects, err)
					}
					e.has(claudeFile, map[string]any{"env/" + add[0]: add[1]})
					if got := e.read(claudeFile); strings.Contains(got, "gateway") || strings.Contains(got, `"gw"`) || strings.Contains(got, userKey) || strings.Contains(got, "127.0.0.1") {
						t.Errorf("%v, %v, %d connects: got %s", add, replaced, connects, got)
					}
				}
			}
		}
	}
}

// The original key comes back by hand, but by now the original address is another one.
func TestOldCredentialStaysAwayFromSecondAddress(t *testing.T) {
	e := newEnv(t)
	e.write(claudeFile, gatewayConfig)
	e.connect("claude-code")
	e.edit(claudeFile, "http://127.0.0.1:20777", "https://second.example")
	e.connect("claude-code")
	e.edit(claudeFile, `"env": {`, `"env": {"ANTHROPIC_API_KEY": "`+userKey+`",`)
	if err := e.m.Disconnect("claude-code"); !errors.Is(err, ErrCredentialsWithheld) {
		t.Errorf("got %v", err)
	}
	e.has(claudeFile, map[string]any{"env/ANTHROPIC_API_KEY": userKey, "env/ANTHROPIC_BASE_URL": nil})
}

// Headers and the key helper of a gateway are credentials of its address.
func TestGatewayHeadersAndKeyHelper(t *testing.T) {
	const (
		headers = "X-Corp-Auth: corp-secret-1234"
		helper  = "/opt/corp/print-key"
		start   = `{"apiKeyHelper": "` + helper + `", "env": {"ANTHROPIC_BASE_URL": "https://gw.corp", "ANTHROPIC_CUSTOM_HEADERS": "` + headers + `"}}`
	)
	const path = "env/ANTHROPIC_CUSTOM_HEADERS"
	open := func(t *testing.T) *env {
		e := newEnv(t)
		e.write(claudeFile, start)
		changes, err := e.m.Preview("claude-code", endpoint)
		e.ok(err)
		seen := map[string]Change{}
		for _, c := range changes {
			seen[c.Path] = c
		}
		if h, k := seen["env.ANTHROPIC_CUSTOM_HEADERS"], seen["apiKeyHelper"]; h.Before != "****" || h.After != "" || k.Before != "****-key" || k.After != "" {
			t.Errorf("preview %+v, %+v", h, k)
		}
		e.connect("claude-code")
		e.has(claudeFile, map[string]any{path: nil, "apiKeyHelper": nil})
		return e
	}
	t.Run("restored", func(t *testing.T) {
		for _, edited := range []bool{false, true} {
			e := open(t)
			e.connect("claude-code")
			if edited {
				e.edit(claudeFile, "{", `{"a": 1, `)
			}
			e.disconnect("claude-code")
			e.has(claudeFile, map[string]any{path: headers, "apiKeyHelper": helper, "env/ANTHROPIC_BASE_URL": "https://gw.corp"})
			if !edited {
				e.equal(claudeFile, start)
			}
		}
	})
	t.Run("another address", func(t *testing.T) {
		e := open(t)
		e.edit(claudeFile, "http://127.0.0.1:20777", "https://mine.example")
		if err := e.m.Disconnect("claude-code"); !errors.Is(err, ErrCredentialsWithheld) {
			t.Errorf("got %v", err)
		}
		e.has(claudeFile, map[string]any{path: nil, "apiKeyHelper": nil, "env/ANTHROPIC_BASE_URL": "https://mine.example"})
	})
	t.Run("added while connected", func(t *testing.T) {
		for _, add := range []string{`"apiKeyHelper": "/new/helper"`, `"apiKeyHelper": "` + helper + `"`} {
			for connects := range 3 {
				e := newEnv(t)
				e.write(claudeFile, gatewayConfig)
				e.connect("claude-code")
				e.edit(claudeFile, "{", "{"+add+",")
				for range connects {
					e.connect("claude-code")
				}
				if err := e.m.Disconnect("claude-code"); !errors.Is(err, ErrCredentialsWithheld) {
					t.Errorf("%d connects: got %v", connects, err)
				}
				if got := e.read(claudeFile); !strings.Contains(got, add) || strings.Contains(got, "gateway") || strings.Contains(got, userKey) {
					t.Errorf("%d connects: got %s", connects, got)
				}
			}
		}
	})
	// Without the originals, what the user added stays and gets no address.
	t.Run("originals lost", func(t *testing.T) {
		for _, lose := range []func(*env) error{
			func(e *env) error { return os.RemoveAll(e.data) },
			func(e *env) error { return e.secrets.Delete(keyName) },
		} {
			e := open(t)
			e.edit(claudeFile, "{", `{"apiKeyHelper": "/new/helper",`)
			e.edit(claudeFile, `"env": {`, `"env": {"ANTHROPIC_CUSTOM_HEADERS": "X-New: 1",`)
			e.ok(lose(e))
			if err := e.m.Disconnect("claude-code"); !errors.Is(err, ErrOriginalsLost) {
				t.Errorf("got %v", err)
			}
			e.has(claudeFile, map[string]any{path: "X-New: 1", "apiKeyHelper": "/new/helper", "env/ANTHROPIC_BASE_URL": nil, "env/ANTHROPIC_AUTH_TOKEN": nil})
		}
	})
}

func TestOpenCodeNewKeyStaysAwayFromOldAddress(t *testing.T) {
	e := newEnv(t)
	e.write(openFile, `{"provider": {"d-router": {"options": {"baseURL": "https://a.example"}}}}`)
	e.connect("opencode")
	e.edit(openFile, testKey, "users-key")
	if err := e.m.Disconnect("opencode"); !errors.Is(err, ErrCredentialsWithheld) {
		t.Errorf("got %v", err)
	}
	e.has(openFile, map[string]any{"provider/d-router/options": map[string]any{"apiKey": "users-key"}})
}

// What there is to say about the file we left is said by the next Disconnect.
func TestNoticeOfMovedFile(t *testing.T) {
	for _, lost := range []bool{false, true} {
		e := newEnv(t)
		e.write(openFile, `{"provider": {"d-router": {"options": {"baseURL": "https://a.example", "apiKey": "`+userKey+`"}}}}`)
		e.connect("opencode")
		want, not := ErrCredentialsWithheld, ErrOriginalsLost
		if lost {
			want, not = not, want
			e.ok(os.RemoveAll(e.data))
			e.connect("opencode")
		} else {
			e.edit(openFile, "http://127.0.0.1:20777/v1", "https://b.example")
		}
		e.write(openFileC, `{"model": "c/d"}`)
		for range 2 {
			e.connect("opencode")
			e.has(openFileC, map[string]any{"model": "d-router/main"})
		}
		if got := e.read(openFile); strings.Contains(got, testKey) {
			t.Errorf("still connected: %s", got)
		}
		err := e.m.Disconnect("opencode")
		if !errors.Is(err, want) || errors.Is(err, not) || !strings.HasSuffix(err.Error(), "opencode.json") {
			t.Errorf("got %v", err)
		}
		e.equal(openFileC, `{"model": "c/d"}`)
		e.disconnect("opencode")
	}
}

// The notice is also kept if the new file is deleted and connected again.
func TestNoticeOutlivesFile(t *testing.T) {
	e := newEnv(t)
	e.write(openFile, `{"provider": {"d-router": {"options": {"baseURL": "https://a.example", "apiKey": "`+userKey+`"}}}}`)
	e.connect("opencode")
	e.edit(openFile, "http://127.0.0.1:20777/v1", "https://b.example")
	e.vars["XDG_CONFIG_HOME"] = e.path("xdg")
	e.connect("opencode")
	e.ok(os.Remove(e.path("xdg/opencode/opencode.json")))
	e.connect("opencode")
	if err := e.m.Disconnect("opencode"); !errors.Is(err, ErrCredentialsWithheld) {
		t.Errorf("got %v", err)
	}
	e.missing("xdg")
}

// If the new file cannot be connected, Connect has to say it.
func TestNoticeOfFailedMove(t *testing.T) {
	e := newEnv(t)
	e.write(openFile, `{"provider": {"d-router": {"options": {"baseURL": "https://a.example", "apiKey": "`+userKey+`"}}}}`)
	e.connect("opencode")
	e.edit(openFile, "http://127.0.0.1:20777/v1", "https://b.example")
	e.write(openFileC, `{`)
	if err := e.m.Connect("opencode", endpoint); !errors.Is(err, ErrUnparsable) || !errors.Is(err, ErrCredentialsWithheld) || !errors.Is(err, ErrOldFileDisconnected) {
		t.Errorf("got %v", err)
	}
	// With nothing disconnected before, the error does not say so.
	if err := e.m.Connect("opencode", endpoint); !errors.Is(err, ErrUnparsable) || errors.Is(err, ErrOldFileDisconnected) {
		t.Errorf("got %v", err)
	}
}

// The file we made is deleted, with a key in our record that is not put back.
func TestWithheldAndFileDeleted(t *testing.T) {
	e := newEnv(t)
	e.connect("claude-code")
	e.edit(claudeFile, `"env": {`, `"env": {"ANTHROPIC_API_KEY": "`+userKey+`",`)
	e.edit(claudeFile, "http://127.0.0.1:20777", "https://mine.example")
	e.connect("claude-code") // the key belongs to mine.example now
	e.edit(claudeFile, `"ANTHROPIC_BASE_URL": "http://127.0.0.1:20777"`, `"ANTHROPIC_BASE_URL": null`)
	e.edit(claudeFile, `"ANTHROPIC_BASE_URL": null,`, ``)
	if err := e.m.Disconnect("claude-code"); !errors.Is(err, ErrCredentialsWithheld) {
		t.Errorf("got %v", err)
	}
	e.missing(claudeFile)
}

// A switch to another provider goes before the address, so it needs the old one too.
func TestProviderSwitchStaysWithItsAddress(t *testing.T) {
	for _, name := range []string{"BEDROCK", "VERTEX", "FOUNDRY", "MANTLE", "ANTHROPIC_AWS", "ANTHROPIC_GOOGLE_CLOUD"} {
		for _, changed := range []bool{false, true} {
			e := newEnv(t)
			name := "CLAUDE_CODE_USE_" + name
			e.write(claudeFile, `{"env": {"`+name+`": "1"}}`)
			e.connect("claude-code")
			e.edit(claudeFile, "{", `{"a": 1,`)
			want := any("1")
			if changed {
				want = nil
				e.edit(claudeFile, "http://127.0.0.1:20777", "https://mine.example")
			}
			if err := e.m.Disconnect("claude-code"); errors.Is(err, ErrCredentialsWithheld) != changed || !changed && err != nil {
				t.Errorf("got %v", err)
			}
			e.has(claudeFile, map[string]any{"env/" + name: want})
		}
	}
}

// Originals are unknown only as long as the file has the connection we found.
func TestUnknownOriginals(t *testing.T) {
	const later = `{"env": {"ANTHROPIC_BASE_URL": "https://later.example"}}`
	for _, c := range []struct {
		name, after, want string
		again, lost       bool
	}{
		{"new values by the user", later, later, true, false},
		{"taken out by the user", `{"a": 1}`, `{"a": 1}`, false, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			e.write(claudeFile, gatewayConfig)
			e.connect("claude-code")
			e.ok(os.RemoveAll(e.data))
			e.connect("claude-code")
			e.write(claudeFile, c.after)
			if c.again {
				e.connect("claude-code")
			}
			if err := e.m.Disconnect("claude-code"); errors.Is(err, ErrOriginalsLost) != c.lost || !c.lost && err != nil {
				t.Errorf("got %v", err)
			}
			if got := e.read(claudeFile); !reflect.DeepEqual(decoded(t, got), decoded(t, c.want)) {
				t.Errorf("got %s", got)
			}
		})
	}
}

func TestOpenCodeNativeProviderStaysWithItsAddress(t *testing.T) {
	e := newEnv(t)
	e.write(openFile, `{"providers": {"d-router": {"settings": {"apiKey": "`+userKey+`"}}}}`)
	e.connect("opencode")
	e.edit(openFile, "http://127.0.0.1:20777/v1", "https://b.example")
	if err := e.m.Disconnect("opencode"); !errors.Is(err, ErrCredentialsWithheld) {
		t.Errorf("got %v", err)
	}
	if got := e.read(openFile); strings.Contains(got, userKey) {
		t.Errorf("got %s", got)
	}
}
