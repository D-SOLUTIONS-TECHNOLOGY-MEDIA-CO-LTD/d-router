package toolconfig

import (
	"errors"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
)

var codexTexts = []string{
	"", "\n", " \n", "\ufeff", "a = 1", "a = 1\n\n\n", "# only a comment", "[a]\nb = 1", "# head\n\n[a]\nb = 1\n",
	"# about a\n[a]\n", "\n\n[a]\n", "[model_providers]\n", "[model_providers.x]\nname = \"x\"\n[[list]]\na = 1\n",
}

var codexBroken = []string{
	"a", "a = ", "a = 1\na = 2\n", "[a]\n[a]\n", "a = \"x\n", "{}", "a = 1 b = 2", "\"a\" = 1\na = 2\n",
	"model_providers = 1\n", "model_providers = []\n", "[[model_providers]]\na = 1\n", "[[model_providers.d-router]]\na = 1\n",
	"model_providers = {}\n", "model_providers = { x = { name = \"x\" } }\n", "[model_providers]\nd-router = { name = \"x\" }\n",
	"[model]\na = 1\n", "[model_provider]\n",
}

const (
	localURLText = "http://127.0.0.1:20777/v1"
	ownProvider  = `model = "x"
model_provider = "d-router"

[model_providers.d-router] # by hand
name = "Mine"
base_url = "https://own.example/v1" # there
env_key = "OWN_KEY"
stream_max_retries = 3

# for the proxy
[model_providers.d-router.http_headers]
X-Secret = "` + userKey + `" # s

[tui]
theme = "dark"
`
)

// The bytes of the file are back when the user has edited something else meanwhile.
func TestCodexRestoresBytesAroundEdits(t *testing.T) {
	const tail = "[tui]\ntheme = \"dark\"\n"
	starts := []string{
		tail, "\n" + tail, "# head\n\n" + tail, "# about tui\n" + tail, "a = 1\n" + tail, "a = 1\n\n\n" + tail + "\n\n",
		"profile = \"p\"\n" + tail + "[profiles.p]\nmodel = \"y\"\n",
		"# p\nprofile = \"p\" # q\n\n" + tail + "[profiles.p]\nmodel = \"y\"\n",
		"a = 1\n# p\n  \"profile\" = 'p' # q\n\n\n# b\nb = 2\n" + tail + "[profiles.p]\nmodel = \"y\"\n",
		"profile = \"p\"\nmodel = \"x\" # m\nreview_model = \"r\"\n\nc = 3\n" + tail + "[profiles.p]\nmodel = \"y\"\n",
		"tui.theme = \"dark\"\nprofile = \"p\"\n\nprofiles.p.model = \"y\"\n\n",
		"model = '''\nx\n[tui]\n'''\n" + tail, "  model=\"\"\"a\\\"\"\"\"\"\n\tmodel_provider\t=\t'corp'\n" + tail,
		ownProvider,
		strings.Replace(ownProvider, "stream_max_retries", "env_http_headers.X = 'E' # e\nauth = { command = \"c\",\n  args = [\"]\", '#'] }\nstream_max_retries", 1),
		"model_providers.d-router.name = \"M\"\nmodel_providers.d-router.env_key = \"E\" # e\nmodel_providers.\"d-router\".http_headers = { a = \"b\" }\nmodel_providers.d-router.query_params.a = \"b\"\n\n" + tail,
		"[model_providers]\nd-router.name = \"M\"\nd-router.env_key = \"E\"\nx.name = \"X\"\n\n" + tail,
		"# only a comment\n\n", "review_model = \"r\" # r\n\n",
		tail + "\n[agents]\n# d\ndefault_subagent_model = \"z\"\nmax_depth = 2\n\n[[list]]\na = [\n  1, # ]\n]\n[list.b]\nc = 1\n[agents.x]\ndescription = \"d\"\n",
	}
	edits := [][2]string{
		{`"dark"`, `"light and much longer"`}, {`"dark"` + "\n", `"dark"` + "\n# more\nx = 1\n"}, {"", "# first\n"}, {"", "first = 1\n"},
	}
	n := 0
	t.Parallel()
	for _, start := range starts {
		for _, text := range []string{start, strings.ReplaceAll(start, "\n", "\r\n"), strings.TrimSuffix(start, "\n")} {
			for _, edit := range append(edits, [2]string{"END", "\n[new]\na = 1\n"}) {
				n++
				e := newEnv(t)
				nl := "\n"
				if strings.Contains(text, "\r\n") {
					nl = "\r\n"
				}
				change := func(s string) string {
					open := !strings.HasSuffix(s, "\n")
					if open {
						s += nl
					}
					from, to := strings.ReplaceAll(edit[0], "\n", nl), strings.ReplaceAll(edit[1], "\n", nl)
					if from == "END" {
						return s + to
					}
					if s = strings.Replace(s, from, to, 1); open {
						s = strings.TrimSuffix(s, nl)
					}
					return s
				}
				e.write(codexPath, text)
				for range 1 + n%2 {
					e.connect("codex")
				}
				e.has(codexPath, map[string]any{"model": "main", "model_provider": "d-router", "profile": nil, "model_providers/d-router/base_url": localURLText})
				e.write(codexPath, change(e.read(codexPath)))
				e.disconnect("codex")
				addsRootLine := edit[0] == "" || strings.HasPrefix(text, "tui.")
				firstSection := !strings.Contains(text, "=") || strings.HasPrefix(text, "review_model")
				comesBack := strings.Contains(text, "profile") || strings.HasPrefix(text, "review_model")
				rootKeys := strings.Contains(strings.SplitN(text, "[", 2)[0], "=")
				if edit[0] != `"dark"` && addsRootLine && (comesBack || !rootKeys) || edit[0] == "END" && firstSection {
					// The order of a new line and a key that comes back is open. In a file
					// without root keys, the user's first one keeps our blank line behind it, and
					// in one that ends with a blank line, the user's first section can lose it.
					if got, want := sortedLines(e.read(codexPath)), sortedLines(change(text)); !slices.Equal(got, want) {
						t.Errorf("got %q, want %q", got, want)
					}
					e.has(codexPath, decodedAs(t, codexPath, change(text)).(map[string]any))
				} else {
					e.equal(codexPath, change(text))
				}
				if t.Failed() {
					t.Fatalf("start %q, edit %q", text, edit)
				}
			}
		}
	}
	t.Log(n, "files")
}

// Blank lines at the end of a file without tables are not taken for ours.
func TestCodexKeepsBlankLinesAtTheEnd(t *testing.T) {
	for _, text := range []string{"review_model = \"r\"\n\n", "# c\n\n\n", "a = 1\n\n"} {
		e := newEnv(t)
		e.write(codexPath, text)
		e.connect("codex")
		e.edit(codexPath, `"main"`, `"main" # edited`)
		e.disconnect("codex")
		e.equal(codexPath, text)
	}
}

func sortedLines(text string) []string {
	lines := slices.DeleteFunc(strings.Fields(strings.ReplaceAll(text, " ", "\x00")), func(s string) bool { return s == "" })
	slices.Sort(lines)
	return lines
}

func TestCodexOwnProviderIsSetAside(t *testing.T) {
	e := newEnv(t)
	e.write(codexPath, ownProvider)
	changes, err := e.m.Preview("codex", endpoint)
	e.ok(err)
	want := []Change{
		{"model", "x", "main"},
		{"model_context_window", "", "128000"},
		{"model_providers.d-router.name", "Mine", "D-Router"},
		{"model_providers.d-router.base_url", "https://own.example/v1", localURLText},
		{"model_providers.d-router.wire_api", "", "responses"},
		{"model_providers.d-router.experimental_bearer_token", "", "****cdef"},
		{"model_providers.d-router.env_key", "****", ""},
		{"model_providers.d-router.http_headers", `{"X-Secret":"****ABCD"}`, ""},
	}
	if !reflect.DeepEqual(changes, want) {
		t.Errorf("got  %v\nwant %v", changes, want)
	}
	e.equal(codexPath, ownProvider)
	e.connect("codex")
	e.has(codexPath, map[string]any{"model_providers/d-router": map[string]any{
		"name": "D-Router", "base_url": localURLText, "wire_api": "responses", "experimental_bearer_token": testKey, "stream_max_retries": int64(3),
	}})
	e.disconnect("codex")
	e.equal(codexPath, ownProvider)

	// At another address, the old credentials stay away. The table can still be used.
	e.connect("codex")
	e.edit(codexPath, localURLText, "https://new.example")
	if err := e.m.Disconnect("codex"); !errors.Is(err, ErrCredentialsWithheld) {
		t.Errorf("got %v", err)
	}
	e.has(codexPath, map[string]any{"model_provider": "d-router", "model": "x", "model_providers/d-router": map[string]any{
		"name": "Mine", "base_url": "https://new.example", "stream_max_retries": int64(3),
	}})
}

// Credentials without an address would go to api.openai.com, and the address the user had
// is not theirs. So they stay next to ours.
func TestCodexNewCredentialsNeverLoseTheirAddress(t *testing.T) {
	for _, start := range []string{"", "a = 1\n", ownProvider} {
		for _, edit := range [][2]string{{testKey, "users-token"}, {"wire_api", "env_key = \"K\"\nwire_api"}, {"wire_api", "http_headers = { A = \"b\" }\nwire_api"}} {
			for _, how := range []string{"disconnect", "connect again", "no record", "no key"} {
				e := newEnv(t)
				e.write(codexPath, start)
				e.connect("codex")
				e.edit(codexPath, edit[0], edit[1])
				lost := false
				switch how {
				case "connect again":
					e.connect("codex")
					e.has(codexPath, map[string]any{"model_providers/d-router/env_key": nil, "model_providers/d-router/experimental_bearer_token": testKey})
				case "no record":
					e.ok(os.RemoveAll(e.data))
					lost = edit[0] != testKey
				case "no key":
					e.ok(e.secrets.Delete(keyName))
					lost = true
				}
				err := e.m.Disconnect("codex")
				if errors.Is(err, ErrOriginalsLost) != lost || errors.Is(err, ErrCredentialsWithheld) != (start == ownProvider && !lost && how != "no record") {
					t.Errorf("%q, %v, %s: got %v", start, edit, how, err)
				}
				e.has(codexPath, map[string]any{"model_providers/d-router/base_url": localURLText})
				got := e.read(codexPath)
				if name, _ := at(decodedAs(t, codexPath, got), "model_providers/d-router/name").(string); name == "" {
					t.Errorf("no name: %s", got)
				}
				if strings.Contains(got, testKey) || strings.Contains(got, "own.example") || strings.Contains(got, userKey) {
					t.Errorf("%q, %v, %s: got %s", start, edit, how, got)
				}
			}
		}
	}
}

// Codex rejects a provider without a name.
func TestCodexNameStaysWithUserKeys(t *testing.T) {
	for _, add := range []string{"stream_max_retries = 9\n", "# mine\n"} {
		for _, lost := range []bool{false, true} {
			e := newEnv(t)
			e.write(codexPath, "a = 1\n")
			e.connect("codex")
			e.edit(codexPath, "wire_api", add+"wire_api")
			if lost {
				e.ok(os.RemoveAll(e.data))
			}
			if err := e.m.Disconnect("codex"); errors.Is(err, ErrOriginalsLost) != lost || !lost && err != nil {
				t.Errorf("got %v", err)
			}
			e.equal(codexPath, "a = 1\n\n[model_providers.d-router]\nname = \"D-Router\"\n"+add)
		}
	}
}

// Another provider chosen by the user means that Codex does not use us.
func TestCodexOtherProviderChosen(t *testing.T) {
	e := newEnv(t)
	e.write(codexPath, "model_provider = \"corp\"\n")
	e.connect("codex")
	e.edit(codexPath, `"d-router"`, `"openai"`)
	if s := e.status("codex"); s.Connected || !s.UserModified {
		t.Errorf("status %+v", s)
	}
	e.disconnect("codex")
	e.equal(codexPath, "model_provider = \"openai\"\n")
}

func TestCodexProfileAndModels(t *testing.T) {
	for _, c := range []struct {
		name, text, path string
		aside            bool
	}{
		{"with a model", "profile = \"p\"\n[profiles.p]\nmodel = \"x\"\n", "profile", true},
		{"with a provider", "profile = \"p\"\nprofiles = { p = { model_provider = \"x\" } }\n", "profile", true},
		{"with neither", "profile = \"p\"\n[profiles.p]\nsandbox_mode = \"read-only\"\n[profiles.q]\nmodel = \"x\"\n", "profile", false},
		{"no such profile", "profile = \"p\"\n", "profile", false},
		{"review", "review_model = \"x\"\n", "review_model", true},
		{"review with us", "review_model = \"fast\"\n", "review_model", false},
		{"subagent", "[agents]\ndefault_subagent_model = \"x\"\n", "agents/default_subagent_model", true},
		{"inline table", "agents = { max_depth = 1 }\n", "agents/default_subagent_model", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			e.write(codexPath, c.text)
			e.connect("codex")
			if got := at(decodedAs(t, codexPath, e.read(codexPath)), c.path); (got == nil) != (c.aside || c.name == "inline table") {
				t.Errorf("%s = %v", c.path, got)
			}
			e.write(codexPath, e.read(codexPath)+"[mine]\n")
			e.disconnect("codex")
			e.equal(codexPath, c.text+"[mine]\n")
		})
	}
}

func TestCodexLoginIsNotTouched(t *testing.T) {
	e := newEnv(t)
	login := e.write(".codex/auth.json", "not even JSON "+userKey)
	e.ok(os.Chmod(login, 0o400))
	before, err := os.Stat(login)
	e.ok(err)
	e.connect("codex")
	e.m.Status()
	e.connect("codex")
	e.disconnect("codex")
	after, err := os.Stat(login)
	e.ok(err)
	if !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) || before.Mode() != after.Mode() {
		t.Error("auth.json was changed")
	}
	e.equal(".codex/auth.json", "not even JSON "+userKey)
	e.missing(codexPath)
}

func TestCodexHome(t *testing.T) {
	e := newEnv(t)
	for _, dir := range []string{"", "relative"} {
		e.vars["CODEX_HOME"] = dir
		if s := e.status("codex"); s.File != e.path(codexPath) {
			t.Errorf("%q: %s", dir, s.File)
		}
	}
	e.vars["CODEX_HOME"] = e.path("other")
	e.connect("codex")
	e.has("other/config.toml", map[string]any{"model": "main"})
	e.missing(".codex")
}

func TestCodexNotEditable(t *testing.T) {
	e := newEnv(t)
	text := "model_providers = { corp = { name = \"" + userKey + "\" } }\n"
	e.write(codexPath, text)
	err := e.m.Connect("codex", endpoint)
	_, perr := e.m.Preview("codex", endpoint)
	for _, err := range []error{err, perr} {
		if !errors.Is(err, ErrNotEditable) || !strings.Contains(err.Error(), "inline table") || strings.Contains(err.Error(), userKey) {
			t.Errorf("got %v", err)
		}
	}
	e.disconnect("codex") // it was never connected
	e.equal(codexPath, text)
}

// The user, or an editor, changes all line breaks while connected.
func TestCodexLineBreaksConverted(t *testing.T) {
	for _, text := range []string{
		"a = 1\nmodel_provider = \"openai\"",
		"# m\nmodel = \"x\" # y\n\n# p\nmodel_provider = \"openai\"\n\n[tui]\n",
		"model = \"\"\"\nx\n\"\"\"\nb = 1\n",
		ownProvider,
		strings.Replace(ownProvider, "env_key", "auth = { command = \"c\",\n  args = [\n  \"x\",\n] }\nenv_key", 1),
	} {
		crlf := strings.ReplaceAll(text, "\n", "\r\n")
		for _, c := range [][2]string{{text, crlf}, {crlf, text}} {
			for _, times := range []int{1, 2} {
				e := newEnv(t)
				e.write(codexPath, c[0])
				for range times {
					e.connect("codex")
				}
				got := strings.ReplaceAll(e.read(codexPath), "\r\n", "\n")
				if c[1] == crlf {
					got = strings.ReplaceAll(got, "\n", "\r\n")
				}
				e.write(codexPath, got)
				e.disconnect("codex")
				e.equal(codexPath, c[1])
			}
		}
	}
}

// Every comment between keys that are set aside is kept once.
func TestCodexKeepsCommentsBetweenSections(t *testing.T) {
	table := "[model_providers.d-router]\nname = \"Mine\"\n# url\nbase_url = \"https://own.example\"\n# key\nenv_key = \"K\"\n# after key\n"
	for _, text := range []string{
		table + "\n[model_providers.d-router.http_headers]\nA = \"b\"\n\n# about auth\n[model_providers.d-router.auth]\ncommand = \"c\"\n\n[tui]\ntheme = \"dark\"\n",
		table + "\n# about auth\n[model_providers.d-router.auth]\ncommand = \"c\"\n# about headers\n[model_providers.d-router.http_headers]\nA = \"b\"\n# in it\n\n# about aws\n\n# more\n[model_providers.d-router.aws]\nprofile = \"p\"\n# about tui\n[tui]\ntheme = \"dark\"\n",
		"[model_providers.d-router]\nname = \"n\"\n[model_providers.d-router.auth]\n[model_providers.d-router.http_headers]\nA = \"b\"\n[tui]\ntheme = \"dark\"\n",
		"# 1\nmodel = \"x\"\n# 2\nprofile = \"p\"\n# 3\nreview_model = \"r\"\n# 4\nmodel_provider = \"q\"\n# 5\n\n[profiles.p]\nmodel = \"y\"\n[tui]\ntheme = \"dark\"\n",
	} {
		for _, times := range []int{1, 2} {
			e := newEnv(t)
			e.write(codexPath, text)
			for range times {
				e.connect("codex")
			}
			e.edit(codexPath, `"dark"`, `"light"`)
			e.disconnect("codex")
			e.equal(codexPath, strings.Replace(text, `"dark"`, `"light"`, 1))
		}
	}
}

func TestCodexContextWindow(t *testing.T) {
	const ours, key = "model_context_window = 128000", "model_context_window"
	check := func(e *env, want any) {
		t.Helper()
		e.has(codexPath, map[string]any{key: want})
		if s := e.status("codex"); !s.Connected || s.UserModified {
			t.Errorf("status %+v", s)
		}
	}
	t.Run("the user's own", func(t *testing.T) {
		for _, own := range []string{"64000", "128000"} {
			e := newEnv(t)
			text := key + " = " + own + " # mine\nmodel_auto_compact_token_limit = 5\n"
			e.write(codexPath, text)
			e.connect("codex")
			e.connect("codex")
			e.edit(codexPath, "# mine", "# still mine")
			e.disconnect("codex")
			e.equal(codexPath, strings.Replace(text, "# mine", "# still mine", 1))
		}
	})
	t.Run("ours is removed", func(t *testing.T) {
		e := newEnv(t)
		e.write(codexPath, "a = 1\n")
		e.connect("codex")
		e.connect("codex")
		check(e, int64(128000))
		e.edit(codexPath, "a = 1", "a = 2")
		e.disconnect("codex")
		e.equal(codexPath, "a = 2\n")
	})
	for name, to := range map[string]string{"changed": key + " = 64000", "deleted": ""} {
		t.Run(name, func(t *testing.T) {
			var want any
			after := "a = 1\n"
			if to != "" {
				want, after = int64(64000), "a = 1\n"+to+"\n"
			}
			e := newEnv(t)
			e.write(codexPath, "a = 1\n")
			e.connect("codex")
			first := e.read(codexPath)
			e.edit(codexPath, ours+"\n", strings.TrimPrefix(to+"\n", "\n"))
			check(e, want)
			changes, err := e.m.Preview("codex", endpoint)
			if e.ok(err); len(changes) != 0 {
				t.Errorf("preview %v", changes)
			}
			for range 3 {
				e.connect("codex")
				check(e, want)
			}
			second := e.read(codexPath)
			e.write(codexPath, first) // an older file: this one is ours
			e.disconnect("codex")
			e.equal(codexPath, "a = 1\n")

			e = newEnv(t)
			e.write(codexPath, "a = 1\n")
			e.connect("codex")
			e.write(codexPath, second)
			e.connect("codex")
			e.disconnect("codex")
			e.has(codexPath, decodedAs(t, codexPath, after).(map[string]any))
			e.has(codexPath, map[string]any{key: want, "model": nil})
		})
	}
	t.Run("a new connection", func(t *testing.T) {
		e := newEnv(t)
		e.write(codexPath, "a = 1\n")
		e.connect("codex")
		e.write(codexPath, "a = 1\n") // all of it was taken out
		e.connect("codex")
		check(e, int64(128000))
	})
}

func TestCodexRefusalNamesTheReason(t *testing.T) {
	d, err := parseTOML([]byte("a = { b = 1 }\nc = 1\n"))
	if err != nil {
		t.Fatal(err)
	}
	for path, advice := range map[string]bool{"a": true, "c": false} {
		err := d.(*tomlDoc).refusal([]string{path, "x"})
		if !errors.Is(err, ErrNotEditable) || !errors.Is(err, ErrUnparsable) || strings.Contains(err.Error(), "inline") != advice {
			t.Errorf("%s: %v", path, err)
		}
	}
}

func TestCodexPreviewHidesProviderSecrets(t *testing.T) {
	e := newEnv(t)
	e.write(codexPath, `[model_providers.d-router]
name = "Mine"
base_url = "https://own.example"
query_params = { sig = "hidden1" }
auth = { command = "hidden2", args = ["hidden3"] }
[model_providers.d-router.aws]
profile = "hidden4"
[model_providers.d-router.gateway_oauth]
issuer.x = "hidden5"
`)
	changes, err := e.m.Preview("codex", endpoint)
	e.ok(err)
	n := 0
	for _, c := range changes {
		if strings.Contains(c.Before, "****") {
			n++
		}
		if strings.Contains(c.Before, "hidden") {
			t.Errorf("shown: %+v", c)
		}
	}
	if n != 4 {
		t.Errorf("%d masked values in %v", n, changes)
	}
}
