package toolconfig

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"drouter/internal/secrets"
)

const (
	claudeFile = ".claude/settings.json"
	openFile   = ".config/opencode/opencode.json"
	openFileC  = ".config/opencode/opencode.jsonc"
	codexPath  = ".codex/config.toml"
)

type toolCase struct {
	id, file string
	existing string // a config with a value for some of our keys
	edit     [2]string
	kept     map[string]any // after disconnecting an edited file
	want     map[string]any // after connecting
	add      [2]string      // adds {mine: 1} to a file that we made, empty for JSON
	texts    []string       // more files to restore exactly
	broken   []string       // files that cannot be connected
}

func jsonBroken(key string) []string {
	return []string{
		"{", `{"a":}`, "[]", "null", `"x"`, "{} x", `{"` + key + `": []}`, `{"` + key + `": null}`,
		`{"a":1,"a":2}`, `{"` + key + `":{},"` + key + `":{}}`, `{"` + key + `":{"x":1,"x":1}}`, `{"a":1,"\u0061":2}`,
	}
}

var (
	jsonAdd   = [2]string{"{", `{"mine": 1,`}
	jsonTexts = []string{
		"{}", "", " \n", "\ufeff", `{"a":1}`, "{ }\n\n", `{"env":{},"provider":{}}`, "{\n    \"env\": {}\n}",
	}
)

var toolCases = []toolCase{
	{
		id: "claude-code", file: claudeFile, add: jsonAdd, texts: jsonTexts, broken: jsonBroken("env"),
		existing: `{
  "permissions": {"allow": ["Bash(ls:*)"]},
  "env": {
    "FOO": "bar",
    "ANTHROPIC_BASE_URL": "https://gateway.example",
    "ANTHROPIC_API_KEY": "` + userKey + `",
    "CLAUDE_CODE_USE_BEDROCK": "1"
  },
  "model": "full-model-id",
  "zoom": 1.50
}
`,
		edit: [2]string{`"FOO": "bar"`, `"FOO": "changed"`},
		kept: map[string]any{
			"env/FOO": "changed", "env/ANTHROPIC_BASE_URL": "https://gateway.example", "env/ANTHROPIC_API_KEY": userKey,
			"env/CLAUDE_CODE_USE_BEDROCK": "1", "model": "full-model-id", "env/ANTHROPIC_AUTH_TOKEN": nil,
			"env/ANTHROPIC_DEFAULT_OPUS_MODEL": nil,
		},
		want: map[string]any{
			"env/ANTHROPIC_BASE_URL": "http://127.0.0.1:20777", "env/ANTHROPIC_AUTH_TOKEN": testKey,
			"env/ANTHROPIC_DEFAULT_OPUS_MODEL": "main", "env/ANTHROPIC_DEFAULT_SONNET_MODEL": "main",
			"env/ANTHROPIC_DEFAULT_FABLE_MODEL": "main", "env/ANTHROPIC_DEFAULT_HAIKU_MODEL": "fast",
			"env/ANTHROPIC_API_KEY": nil, "env/CLAUDE_CODE_USE_BEDROCK": nil, "model": nil, "env/FOO": "bar",
		},
	},
	{
		id: "opencode", file: openFileC, add: jsonAdd, texts: jsonTexts, broken: jsonBroken("provider"),
		existing: `{
	// my settings
	"theme": "dark", // keep me
	"model": "vendor/full-model-id",
	"small_model": "openai/tiny",
	"provider": {
		"openai": {"options": {"apiKey": "` + userKey + `"}},
	},
	"enabled_providers": ["openai"],
}
`,
		edit: [2]string{`"theme": "dark"`, `"theme": "changed"`},
		kept: map[string]any{
			"theme": "changed", "model": "vendor/full-model-id", "small_model": "openai/tiny",
			"enabled_providers": []any{"openai"}, "provider/openai/options/apiKey": userKey, "provider/d-router": nil,
		},
		want: map[string]any{
			"provider/d-router/npm":             "@ai-sdk/openai-compatible",
			"provider/d-router/options/baseURL": "http://127.0.0.1:20777/v1", "provider/d-router/options/apiKey": testKey,
			"provider/d-router/models/main/name": "main", "provider/d-router/models/fast/name": "fast",
			"model": "d-router/main", "small_model": "d-router/fast", "enabled_providers": []any{"d-router"},
			"provider/openai/options/apiKey": userKey,
		},
	},
	{
		id: "codex", file: codexPath, add: [2]string{"model =", "mine = 1\nmodel ="},
		texts: codexTexts, broken: codexBroken,
		existing: `# my settings
model   = 'full-model-id' # keep me
model_provider = "corp"
approval_policy = "on-request"
notes = """
model = "in a text"
[model_providers.corp]
"""
# work
profile = "work"   # for the office

[profiles.work] # a table
model = "other-model"
[model_providers.corp]
name = "Corp"
base_url = "https://corp.example/v1"
experimental_bearer_token = "` + userKey + `"

[tui]
theme = "dark"
`,
		edit: [2]string{`theme = "dark"`, `theme = "changed"`},
		kept: map[string]any{
			"tui/theme": "changed", "model": "full-model-id", "model_provider": "corp", "profile": "work",
			"model_providers/corp/experimental_bearer_token": userKey, "model_providers/d-router": nil,
		},
		want: map[string]any{
			"model": "main", "model_provider": "d-router", "profile": nil, "profiles/work/model": "other-model",
			"model_providers/d-router": map[string]any{
				"name": "D-Router", "base_url": "http://127.0.0.1:20777/v1", "wire_api": "responses", "experimental_bearer_token": testKey,
			},
			"model_providers/corp/base_url": "https://corp.example/v1", "approval_policy": "on-request",
			"notes": "model = \"in a text\"\n[model_providers.corp]\n",
		},
	},
}

func forTools(t *testing.T, f func(*env, toolCase)) {
	for _, c := range toolCases {
		t.Run(c.id, func(t *testing.T) { f(newEnv(t), c) })
	}
}

func TestConnectAndRestoreExactly(t *testing.T) {
	forTools(t, func(e *env, c toolCase) {
		for _, text := range append([]string{
			c.existing, strings.ReplaceAll(c.existing, "\n", "\r\n"), "\ufeff" + c.existing, strings.TrimSpace(c.existing),
		}, c.texts...) {
			e.write(c.file, text)
			e.connect(c.id)
			got := e.read(c.file)
			e.has(c.file, map[string]any{"env/ANTHROPIC_API_KEY": nil})
			if !strings.Contains(got, "http://127.0.0.1:20777") {
				e.Errorf("not connected: %s", got)
			}
			if strings.HasPrefix(text, "\ufeff") != strings.HasPrefix(got, "\ufeff") {
				e.Errorf("byte order mark changed for %q", text)
			}
			if strings.Contains(text, "\r\n") && strings.Count(got, "\n") != strings.Count(got, "\r\n") {
				e.Errorf("mixed line endings: %q", got)
			}
			if s := e.status(c.id); !s.Connected || s.Port != testPort || s.UserModified || s.File != e.path(c.file) {
				e.Errorf("status %+v", s)
			}
			e.disconnect(c.id)
			e.equal(c.file, text)
			if s := e.status(c.id); s.Connected || s.Port != 0 || s.UserModified {
				e.Errorf("status after disconnect %+v", s)
			}
		}
	})
}

func TestConnectWritesValues(t *testing.T) {
	forTools(t, func(e *env, c toolCase) {
		e.write(c.file, c.existing)
		e.connect(c.id)
		e.has(c.file, c.want)
		got := e.read(c.file)
		for _, comment := range []string{"// my settings", "// keep me", "# my settings", "# keep me", "# a table"} {
			if strings.Contains(c.existing, comment) && !strings.Contains(got, comment) {
				e.Errorf("%s is lost:\n%s", comment, got)
			}
		}
	})
}

func TestMissingFile(t *testing.T) {
	forTools(t, func(e *env, c toolCase) {
		file := c.file
		if c.id == "opencode" {
			file = openFile
		}
		e.connect(c.id)
		if c.id != "codex" {
			strict(e.T, e.read(file))
		}
		if fi, err := os.Stat(e.path(file)); err != nil || fi.Mode().Perm() != 0o600 {
			e.Errorf("mode %v, %v", fi.Mode(), err)
		}
		e.connect(c.id)
		e.disconnect(c.id)
		if entries, _ := os.ReadDir(e.home); len(entries) != 0 {
			e.Errorf("left behind: %v", entries)
		}

		// The user deleted the file: our empty directories go as well.
		e.connect(c.id)
		e.ok(os.Remove(e.path(file)))
		e.disconnect(c.id)
		if entries, _ := os.ReadDir(e.home); len(entries) != 0 {
			e.Errorf("left behind: %v", entries)
		}

		// Directories with something else in them stay.
		e.connect(c.id)
		other := e.write(filepath.Dir(file)+"/other", "x")
		e.disconnect(c.id)
		e.missing(file)
		if _, err := os.Stat(other); err != nil {
			e.Error(err)
		}

		// A file we made and the user added to stays, without our keys.
		e.connect(c.id)
		e.edit(file, c.add[0], c.add[1])
		e.disconnect(c.id)
		if got := decodedAs(e.T, file, e.read(file)); fmt.Sprint(got) != "map[mine:1]" {
			e.Errorf("got %v", got)
		}
	})
}

func TestUserEditsAreKept(t *testing.T) {
	forTools(t, func(e *env, c toolCase) {
		e.write(c.file, c.existing)
		e.connect(c.id)
		e.edit(c.file, c.edit[0], c.edit[1])
		if s := e.status(c.id); !s.Connected || s.UserModified {
			e.Errorf("an unrelated edit counts as modified: %+v", s)
		}
		e.disconnect(c.id)
		e.has(c.file, c.kept)
		// Everything but the edit is as before, even the layout.
		want := strings.Replace(c.existing, c.edit[0], c.edit[1], 1)
		if got := e.read(c.file); got != want {
			e.Errorf("got\n%s\nwant\n%s", got, want)
		}
	})
}

func TestChangedKeyStays(t *testing.T) {
	forTools(t, func(e *env, c toolCase) {
		e.write(c.file, c.existing)
		e.connect(c.id)
		e.edit(c.file, "http://127.0.0.1:20777", "https://mine.example")
		if s := e.status(c.id); s.Connected || !s.UserModified {
			e.Errorf("status %+v", s)
		}
		err := e.m.Disconnect(c.id)
		if hadKey := c.id == "claude-code"; hadKey != errors.Is(err, ErrCredentialsWithheld) || !hadKey && err != nil {
			e.Errorf("got %v", err)
		}
		got := e.read(c.file)
		if strings.Contains(got, "ANTHROPIC_API_KEY") {
			e.Error("the key is next to another address")
		}
		if !strings.Contains(got, "https://mine.example") || strings.Contains(got, testKey) || strings.Contains(got, "gateway.example") {
			e.Errorf("got %s", got)
		}
	})
}

func TestTokenChangeIsModified(t *testing.T) {
	forTools(t, func(e *env, c toolCase) {
		e.connect(c.id)
		file := e.status(c.id).File
		rel, _ := filepath.Rel(e.home, file)
		e.edit(rel, testKey, "other")
		if s := e.status(c.id); !s.Connected || !s.UserModified {
			e.Errorf("status %+v", s)
		}
	})
}

func TestReconnect(t *testing.T) {
	forTools(t, func(e *env, c toolCase) {
		e.write(c.file, c.existing)
		e.connect(c.id)
		first := e.read(c.file)
		e.connect(c.id)
		e.equal(c.file, first)
		for port := 3000; port < 3005; port++ {
			e.ok(e.m.Connect(c.id, Endpoint{Port: port, Key: "new-local-key"}))
		}
		if got := e.read(c.file); !strings.Contains(got, "127.0.0.1:3004") || strings.Contains(got, testKey) {
			e.Errorf("not refreshed: %s", got)
		}
		e.m = e.newManager() // nothing depends on memory
		e.disconnect(c.id)
		e.equal(c.file, c.existing)
	})
}

func TestReconnectAfterUserChange(t *testing.T) {
	e := newEnv(t)
	e.write(claudeFile, toolCases[0].existing)
	e.connect("claude-code")
	e.edit(claudeFile, "http://127.0.0.1:20777", "https://second.example")
	e.edit(claudeFile, `"FOO"`, `"CLAUDE_CODE_USE_VERTEX": 1, "FOO"`)
	e.edit(claudeFile, `"zoom"`, `"model": "model-new", "zoom"`)
	e.connect("claude-code")
	e.has(claudeFile, map[string]any{"env/ANTHROPIC_BASE_URL": "http://127.0.0.1:20777", "env/CLAUDE_CODE_USE_VERTEX": nil, "model": nil})
	// The key and the first switch belong to the first address, not to the second.
	if err := e.m.Disconnect("claude-code"); !errors.Is(err, ErrCredentialsWithheld) {
		t.Errorf("got %v", err)
	}
	e.has(claudeFile, map[string]any{
		"env/ANTHROPIC_BASE_URL": "https://second.example", "env/ANTHROPIC_API_KEY": nil, "model": "model-new",
		"env/ANTHROPIC_AUTH_TOKEN": nil, "env/FOO": "bar", "env/CLAUDE_CODE_USE_BEDROCK": nil,
	})
	if v := get(t, e.read(claudeFile), "env/CLAUDE_CODE_USE_VERTEX"); fmt.Sprint(v) != "1" {
		t.Errorf("vertex switch is %v", v)
	}
}

func TestUnusableFiles(t *testing.T) {
	forTools(t, func(e *env, c toolCase) {
		for _, text := range c.broken {
			e.write(c.file, text)
			err := e.m.Connect(c.id, endpoint)
			_, perr := e.m.Preview(c.id, endpoint)
			if !errors.Is(err, ErrUnparsable) || !errors.Is(perr, ErrUnparsable) {
				e.Errorf("%s: connect %v, preview %v", text, err, perr)
			}
			e.equal(c.file, text)
		}
		if got := files(e.T, e.data); len(got) != 0 {
			e.Errorf("data written: %v", got)
		}

		// Broken after connecting: the record stays for another try.
		e.write(c.file, c.existing)
		e.connect(c.id)
		good := e.read(c.file)
		e.write(c.file, good[:len(good)/2])
		if err := e.m.Disconnect(c.id); !errors.Is(err, ErrUnparsable) {
			e.Errorf("disconnect: %v", err)
		}
		e.equal(c.file, good[:len(good)/2])
		e.write(c.file, good)
		e.disconnect(c.id)
		e.equal(c.file, c.existing)
	})
}

func TestErrorsHideContent(t *testing.T) {
	e := newEnv(t)
	e.write(claudeFile, `{"env": {"ANTHROPIC_API_KEY": sk-user-secret-ABCD}}`)
	if err := e.m.Connect("claude-code", endpoint); err == nil || strings.Contains(err.Error(), "secret") {
		t.Errorf("got %v", err)
	}
}

func TestFileDeletedByUser(t *testing.T) {
	forTools(t, func(e *env, c toolCase) {
		p := e.write(c.file, c.existing)
		e.connect(c.id)
		e.ok(os.Remove(p))
		e.disconnect(c.id)
		e.missing(c.file)
		if s := e.status(c.id); s.Connected || s.UserModified {
			e.Errorf("status %+v", s)
		}
		e.disconnect(c.id) // not connected: nothing to do
	})
}

func TestBadArguments(t *testing.T) {
	e := newEnv(t)
	_, err := e.m.Preview("nope", endpoint)
	for _, err := range []error{err, e.m.Connect("nope", endpoint), e.m.Disconnect("nope")} {
		if !errors.Is(err, ErrUnknownTool) {
			t.Errorf("got %v", err)
		}
	}
	for _, bad := range []Endpoint{{}, {Port: 1}, {Key: "x"}, {Port: 70000, Key: "x"}} {
		if e.m.Connect("claude-code", bad) == nil {
			t.Errorf("%+v accepted", bad)
		}
	}
	e.missing(".claude")
}

func TestBypassSettings(t *testing.T) {
	for _, c := range []struct {
		name, text, path string
		aside            bool
	}{
		{"switch", `{"env":{"CLAUDE_CODE_USE_FOUNDRY":"true"}}`, "env/CLAUDE_CODE_USE_FOUNDRY", true},
		{"number", `{"env":{"CLAUDE_CODE_USE_MANTLE":1}}`, "env/CLAUDE_CODE_USE_MANTLE", true},
		// "" cancels a variable of the shell, so it has to stay.
		{"cancelled", `{"env":{"CLAUDE_CODE_USE_BEDROCK":""}}`, "env/CLAUDE_CODE_USE_BEDROCK", false},
		{"off", `{"env":{"CLAUDE_CODE_USE_BEDROCK":"0"}}`, "env/CLAUDE_CODE_USE_BEDROCK", false},
		{"model id", `{"env":{"ANTHROPIC_MODEL":"full-model-id"}}`, "env/ANTHROPIC_MODEL", true},
		{"alias", `{"env":{"ANTHROPIC_MODEL":"opus[1m]"}}`, "env/ANTHROPIC_MODEL", false},
		{"start model", `{"env":{"ANTHROPIC_DEFAULT_MODEL":"model-x"}}`, "env/ANTHROPIC_DEFAULT_MODEL", true},
		{"small", `{"env":{"ANTHROPIC_SMALL_FAST_MODEL":"model-x"}}`, "env/ANTHROPIC_SMALL_FAST_MODEL", true},
		{"subagent", `{"env":{"CLAUDE_CODE_SUBAGENT_MODEL":"model-x"}}`, "env/CLAUDE_CODE_SUBAGENT_MODEL", true},
		{"inherit", `{"env":{"CLAUDE_CODE_SUBAGENT_MODEL":"inherit"}}`, "env/CLAUDE_CODE_SUBAGENT_MODEL", false},
		{"top id", `{"model":"model-x"}`, "model", true},
		{"top alias", `{"model":"opusplan"}`, "model", false},
		{"helper", `{"apiKeyHelper":"echo x"}`, "apiKeyHelper", true}, // its key would come as x-api-key
		{"no helper", `{"apiKeyHelper":""}`, "apiKeyHelper", false},
		{"headers", `{"env":{"ANTHROPIC_CUSTOM_HEADERS":"X-A: 1\nX-B: 2"}}`, "env/ANTHROPIC_CUSTOM_HEADERS", true},
		{"no headers", `{"env":{"ANTHROPIC_CUSTOM_HEADERS":" \n"}}`, "env/ANTHROPIC_CUSTOM_HEADERS", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			e.write(claudeFile, c.text)
			before := get(t, c.text, c.path)
			e.connect("claude-code")
			if got := get(t, e.read(claudeFile), c.path); (got == nil) != c.aside {
				t.Errorf("%s = %v", c.path, got)
			}
			e.edit(claudeFile, "{", `{"mine":1,`)
			e.disconnect("claude-code")
			if got := get(t, e.read(claudeFile), c.path); !reflect.DeepEqual(got, before) {
				t.Errorf("restored %v, want %v", got, before)
			}
		})
	}
}

func TestRestrictedModels(t *testing.T) {
	e := newEnv(t)
	text := `{"availableModels": ["sonnet"]}`
	e.write(claudeFile, text)
	e.connect("claude-code")
	e.has(claudeFile, map[string]any{"availableModels": []any{"main", "fast"}})
	e.connect("claude-code")
	e.disconnect("claude-code")
	e.equal(claudeFile, text)
}

func TestOpenCodeFileChoice(t *testing.T) {
	e := newEnv(t)
	e.write(openFile, `{"model": "a/b"}`)
	e.connect("opencode")
	if s := e.status("opencode"); s.File != e.path(openFile) {
		t.Errorf("file %s", s.File)
	}
	// opencode.jsonc wins over opencode.json, so a new one takes our keys over.
	e.write(openFileC, `{"model": "c/d"}`)
	if s := e.status("opencode"); s.File != e.path(openFile) || !s.Connected {
		t.Errorf("status %+v", s)
	}
	e.connect("opencode")
	e.equal(openFile, `{"model": "a/b"}`)
	e.has(openFileC, map[string]any{"model": "d-router/main"})
	e.disconnect("opencode")
	e.equal(openFileC, `{"model": "c/d"}`)

	e.vars["XDG_CONFIG_HOME"] = e.path("xdg")
	e.connect("opencode")
	e.has("xdg/opencode/opencode.json", map[string]any{"model": "d-router/main"})
	delete(e.vars, "XDG_CONFIG_HOME")
	e.disconnect("opencode") // the file of the record, not the one of today
	e.missing("xdg")
}

func TestOpenCodeNativeProvider(t *testing.T) {
	e := newEnv(t)
	text := `{"providers": {"d-router": {"settings": {"apiKey": "` + userKey + `", "n": 1}}, "x": {}}}`
	e.write(openFile, text)
	changes, err := e.m.Preview("opencode", endpoint)
	e.ok(err)
	if s := fmt.Sprint(changes); strings.Contains(s, userKey) || !strings.Contains(s, "****ABCD") {
		t.Errorf("nested secret: %s", s)
	}
	e.connect("opencode")
	e.has(openFile, map[string]any{"providers/d-router": nil, "providers/x": map[string]any{}})
	e.disconnect("opencode")
	e.equal(openFile, text)
}

func TestPreview(t *testing.T) {
	e := newEnv(t)
	e.write(claudeFile, toolCases[0].existing)
	got, err := e.m.Preview("claude-code", endpoint)
	e.ok(err)
	want := []Change{
		{"env.ANTHROPIC_BASE_URL", "https://gateway.example", "http://127.0.0.1:20777"},
		{"env.ANTHROPIC_AUTH_TOKEN", "", "****cdef"},
		{"env.ANTHROPIC_DEFAULT_OPUS_MODEL", "", "main"},
		{"env.ANTHROPIC_DEFAULT_SONNET_MODEL", "", "main"},
		{"env.ANTHROPIC_DEFAULT_FABLE_MODEL", "", "main"},
		{"env.ANTHROPIC_DEFAULT_HAIKU_MODEL", "", "fast"},
		{"env.ANTHROPIC_API_KEY", "****ABCD", ""},
		{"env.CLAUDE_CODE_USE_BEDROCK", "1", ""},
		{"model", "full-model-id", ""},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
	e.equal(claudeFile, toolCases[0].existing)
	if _, err := e.secrets.Get(keyName); !errors.Is(err, secrets.ErrNotFound) || len(files(t, e.data)) != 0 {
		t.Error("preview left something behind")
	}
	e.connect("claude-code")
	if got, err := e.m.Preview("claude-code", endpoint); err != nil || len(got) != 0 {
		t.Errorf("connected: %v, %v", got, err)
	}
}

func TestMasking(t *testing.T) {
	for _, c := range [][3]string{
		{"ANTHROPIC_AUTH_TOKEN", `"abcdefgh1234"`, "****1234"},
		{"apiKey", `"abcdefg1234"`, "****"},
		{"password", `12`, "****"},
		{"apiKeyHelper", `"cat /very/long/path"`, "****path"},
		{"ANTHROPIC_CUSTOM_HEADERS", `"X-Corp-Auth: secret"`, "****"},
		{"model", `"abcdefgh1234"`, "abcdefgh1234"},
		{"headers", `{"Authorization": "Bearer 0123456789"}`, `{"Authorization":"****6789"}`},
		{"headers", `{"X-Org": "acme", "X-N": [1]}`, `{"X-N":["****"],"X-Org":"****"}`},
		{"query_params", `{"api-version": "2024-01", "n": 1}`, `{"api-version":"****","n":"****"}`},
		{"auth", `{"command": "print-it", "args": ["--for", "me"], "cwd": "/x"}`, `{"args":["****","****"],"command":"****","cwd":"****"}`},
		{"d-router", `{"aws": {"profile": "p"}, "gateway_oauth": {"a": {"b": "c"}}, "name": "n"}`, `{"aws":{"profile":"****"},"gateway_oauth":{"a":{"b":"****"}},"name":"n"}`},
		{"author", `"me"`, "me"},
		{"baseURL", `"https://host/v1?sig=abc&v=2&raw#top"`, "https://host/v1?sig=****&v=****&****#****"},
		{"baseURL", `"https://host/v1?user=me@corp.com&key=SECRET"`, "https://host/v1?user=****&key=****"},
		{"baseURL", `"https://host/v1?sig=SEC@RET"`, "https://host/v1?sig=****"},
		{"baseURL", `"https://me:p@ss@host/v1?sig=SEC@RET#x"`, "https://****@host/v1?sig=****#****"},
		{"baseURL", `"https://host/v1#access_token=SEC@RET?a=SECRET"`, "https://host/v1#****"},
		{"baseURL", `"https://host?sig=SECRET"`, "https://host?sig=****"},
		{"baseURL", `"https://me:pa/SECRET@host/v1"`, "****"},
		{"baseURL", `"https://host/a@b/v1"`, "https://host/a@b/v1"},
		{"model", `"vendor/a?b=c"`, "vendor/a?b=c"},
		{"list", `["a", "b"]`, `["a","b"]`},
		{"baseURL", `"https://me:hunter2@host/v1"`, "https://****@host/v1"},
		{"x", ``, ""},
	} {
		if got := display(c[0], c[1], decodeJSON); got != c[2] {
			t.Errorf("%s %s: got %s, want %s", c[0], c[1], got, c[2])
		}
	}
}

func TestInstalled(t *testing.T) {
	e := newEnv(t)
	forTool := map[string]string{"claude-code": "claude", "opencode": "opencode", "codex": "codex"}
	for id, bin := range forTool {
		if e.status(id).Installed {
			t.Errorf("%s installed in an empty home", id)
		}
		dir := e.path("bin-" + bin)
		p := e.write("bin-"+bin+"/"+bin, "")
		e.vars["PATH"] = dir
		if e.status(id).Installed {
			t.Errorf("%s: a file that cannot run counts", id)
		}
		e.ok(os.Chmod(p, 0o755))
		if s := e.status(id); !s.Installed || s.Connected || s.Name == "" {
			t.Errorf("%s: %+v", id, s)
		}
		e.vars["PATH"] = ""
	}
	e.write(claudeFile, "{}")
	if !e.status("claude-code").Installed || e.status("opencode").Installed {
		t.Error("config directory")
	}
}

func TestParallelUse(t *testing.T) {
	e := newEnv(t)
	e.write(claudeFile, toolCases[0].existing)
	var wg sync.WaitGroup
	for i := range 6 {
		wg.Go(func() {
			for range 4 {
				if err := e.m.Connect("claude-code", Endpoint{Port: 4000 + i, Key: testKey}); err != nil {
					t.Error(err)
				}
				e.m.Status()
				if _, err := e.m.Preview("claude-code", endpoint); err != nil {
					t.Error(err)
				}
				if i%2 == 0 {
					if err := e.m.Disconnect("claude-code"); err != nil {
						t.Error(err)
					}
				}
			}
		})
	}
	wg.Wait()
	e.disconnect("claude-code")
	e.equal(claudeFile, toolCases[0].existing)
}

// The keys go back between the ones they came from, in the old order.
func TestOrderIsRestored(t *testing.T) {
	e := newEnv(t)
	text := `{
  "a": 1,
  "model": "model-x",
  "env": {
    "CLAUDE_CODE_USE_VERTEX": "1",
    "ANTHROPIC_MODEL": "model-y",
    "B": "2",
    "ANTHROPIC_API_KEY": "k",
    "CLAUDE_CODE_USE_BEDROCK": "1",
    "C": "3"
  }
}
`
	e.write(claudeFile, text)
	e.connect("claude-code")
	e.edit(claudeFile, `"a": 1`, `"a": 2`)
	e.disconnect("claude-code")
	got := e.read(claudeFile)
	last := -1
	for _, key := range []string{`"a": 2`, `"model"`, "VERTEX", "ANTHROPIC_MODEL", `"B"`, "API_KEY", "BEDROCK", `"C"`} {
		i := strings.Index(got, key)
		if i <= last {
			t.Errorf("%s is out of order", key)
		}
		last = i
	}
	if t.Failed() {
		t.Errorf("got\n%s", got)
	}
}

// OpenCode 1 adds "$schema" to the file when it starts.
func TestToolRewritesFile(t *testing.T) {
	e := newEnv(t)
	e.connect("opencode")
	e.edit(openFile, "{", "{\n  \"$schema\": \"https://opencode.ai/config.json\",")
	if s := e.status("opencode"); !s.Connected || s.UserModified {
		t.Errorf("status %+v", s)
	}
	e.disconnect("opencode")
	if got := decoded(t, e.read(openFile)); fmt.Sprint(got) != "map[$schema:https://opencode.ai/config.json]" {
		t.Errorf("got %v", got)
	}
}

// We made the file, but the user put another one in its place.
func TestReplacedFileStays(t *testing.T) {
	e := newEnv(t)
	e.connect("claude-code")
	e.write(claudeFile, "{ }")
	e.connect("claude-code")
	e.edit(claudeFile, "{", "{\n")
	e.disconnect("claude-code")
	if got := decoded(t, e.read(claudeFile)); fmt.Sprint(got) != "map[]" {
		t.Errorf("got %v", got)
	}
}

// The JSON tools leave the comments of keys that are set aside in the file.
func TestJSONCommentsAreKept(t *testing.T) {
	e := newEnv(t)
	file := ".config/opencode/opencode.jsonc"
	text := `{
  // 1
  "enabled_providers": ["x"],
  // 2
  "disabled_providers": ["d-router"],
  // 3
  "provider": {
    "d-router": {
      "options": {
        // 4
        "headers": {"a": "b"},
        // 5
        "timeout": 1
      }
    }
  },
  "theme": "dark"
}
`
	e.write(file, text)
	e.connect("opencode")
	e.edit(file, `"dark"`, `"light"`)
	e.disconnect("opencode")
	got := e.read(file)
	for _, c := range []string{"// 1", "// 2", "// 3", "// 4", "// 5"} {
		if strings.Count(got, c) != 1 {
			t.Errorf("%s is not there once", c)
		}
	}
	if t.Failed() {
		t.Log(got)
	}
}
