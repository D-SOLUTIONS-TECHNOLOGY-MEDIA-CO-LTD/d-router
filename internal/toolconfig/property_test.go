package toolconfig

import (
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// Random configs, connected (maybe twice), edited at random and disconnected. The
// expected result is computed on a flat map of the values.
func TestRandomEdits(t *testing.T) {
	pools := map[string][]string{
		"claude-code": {
			"env/ANTHROPIC_BASE_URL", "env/ANTHROPIC_AUTH_TOKEN", "env/ANTHROPIC_DEFAULT_OPUS_MODEL", "env/ANTHROPIC_DEFAULT_HAIKU_MODEL",
			"env/ANTHROPIC_API_KEY", "env/ANTHROPIC_MODEL", "env/CLAUDE_CODE_USE_BEDROCK", "model", "availableModels",
			"env/ANTHROPIC_CUSTOM_HEADERS", "apiKeyHelper",
			"env/FOO", "env/BAR", "theme", "hooks/x/y",
		},
		"opencode": {
			"provider/d-router/options/baseURL", "provider/d-router/options/apiKey", "provider/d-router/npm",
			"provider/d-router/options/headers", "provider/d-router/models/main/limit", "provider/d-router/models/fast/name",
			"model", "small_model", "enabled_providers", "provider/other/name", "theme", "agent/x/model",
		},
		"codex": {
			"model_providers/d-router/base_url", "model_providers/d-router/experimental_bearer_token", "model_providers/d-router/env_key",
			"model_providers/d-router/name", "model_providers/d-router/http_headers/X-A", "model_providers/d-router/stream_max_retries",
			"model", "model_provider", "model_context_window", "model_providers/other/name", "profile", "review_model", "agents/default_subagent_model", "tui/theme", "x/y/z",
		},
	}
	addressOf := map[string]string{"claude-code": "env/ANTHROPIC_BASE_URL", "opencode": "provider/d-router/options/baseURL", "codex": "model_providers/d-router/base_url"}
	bound := []string{"env/ANTHROPIC_AUTH_TOKEN", "env/ANTHROPIC_API_KEY", "env/CLAUDE_CODE_USE_BEDROCK", "provider/d-router/options/apiKey",
		"env/ANTHROPIC_CUSTOM_HEADERS", "apiKeyHelper",
		"model_providers/d-router/experimental_bearer_token", "model_providers/d-router/env_key",
		"model_providers/d-router/http_headers/X-A"}
	written := map[string][]setting{}
	for _, tool := range append(jsonTools(), codexTool()) {
		written[tool.id] = slices.DeleteFunc(tool.settings(endpoint), func(s setting) bool { return s.raw == "" || s.optional })
	}
	seed, rounds := rand.Uint64(), 25
	if fullTests {
		rounds = 80
	}
	t.Logf("seed %d", seed)
	for _, c := range toolCases {
		t.Run(c.id, func(t *testing.T) {
			t.Parallel()
			r := rand.New(rand.NewPCG(seed, 1))
			parse := parseJSON
			if c.id == "codex" {
				parse = parseTOML
			}
			for i := range rounds {
				e := newEnv(t)
				// want has what the user set and expects back.
				want := map[string]string{}
				for _, path := range pools[c.id] {
					if r.IntN(2) == 0 {
						want[path] = fmt.Sprintf("user %d", r.IntN(1000))
					}
				}
				text := render(r, want, c.id)
				e.write(c.file, text)

				parsed := func() document {
					d, err := parse([]byte(e.read(c.file)))
					e.ok(err)
					return d
				}
				at := func(d document, path string) *value {
					v, err := d.Get(strings.Split(path, "/"))
					e.ok(err)
					return v
				}
				byUser := func(d document, path string) bool {
					v := at(d, path)
					return v != nil && v.Raw == jsonRaw(want[path])
				}
				var (
					old     []string              // files as we connected them
					saved   = map[string]string{} // want when we last connected
					aside   = map[string]bool{}   // saved, and not in the file
					address = map[string]string{} // next to each bound value, when it was saved
				)
				withheld, taken := false, false // taken: our keys were taken out just now
				// settle drops the originals that must not get next to what the user added.
				settle := func(d document) {
					base := addressOf[c.id]
					foreign := false
					for _, path := range bound {
						known := saved[path] != "" && saved[path] == want[path] && address[path] == saved[base]
						foreign = foreign || byUser(d, path) && !known
					}
					if !foreign {
						return
					}
					if _, ok := want[base]; ok && !byUser(d, base) {
						delete(want, base)
						withheld = true
					}
					// Codex would send credentials without an address to its default server.
					if url := at(d, base); c.id == "codex" && url != nil && !byUser(d, base) {
						want[base] = strings.Trim(url.Raw, `"`)
					}
					if !taken {
						return
					}
					for _, s := range written[c.id] {
						path := strings.Join(s.path, "/")
						if _, ok := want[path]; ok && !aside[path] {
							delete(want, path)
							withheld = true
						}
					}
				}
				connect := func() {
					d := parsed()
					settle(d)
					taken = false
					for _, path := range bound {
						if byUser(d, path) {
							address[path] = want[addressOf[c.id]]
						}
					}
					e.ok(e.m.Connect(c.id, Endpoint{Port: 1000 + r.IntN(9), Key: testKey}))
					old = append(old, e.read(c.file))
					saved = maps.Clone(want)
					clear(aside)
					d = parsed()
					for path := range want {
						aside[path] = at(d, path) == nil
					}
				}
				connect()
				edited := false
				for range r.IntN(4) { // rounds of edits, each maybe followed by another connect
					for range r.IntN(4) {
						path := pools[c.id][r.IntN(len(pools[c.id]))]
						d := parsed()
						edited = true
						if r.IntN(3) == 0 {
							there := at(d, path) != nil
							e.ok(d.Delete(strings.Split(path, "/")))
							if strings.HasSuffix(path, "/http_headers/X-A") { // an empty table is not the same as none
								e.ok(pruneEmpty(d, [][]string{{"model_providers", "d-router", "http_headers"}}))
							}
							// Deleting a key we took out changes nothing we could see, so
							// the saved value comes back.
							if aside[path] {
								want[path] = saved[path]
							} else if there {
								delete(want, path)
							}
						} else {
							v := fmt.Sprintf("edit %d", r.IntN(1000))
							e.ok(d.Set(strings.Split(path, "/"), value{Raw: jsonRaw(v), Index: r.IntN(5) - 1}))
							want[path] = v
						}
						e.write(c.file, string(d.Bytes()))
					}
					removed := r.IntN(4) == 0
					if removed { // someone takes out every key that Connect writes
						edited, taken = true, true
						d := parsed()
						for _, s := range written[c.id] {
							e.ok(d.Delete(s.path))
							path := strings.Join(s.path, "/")
							if v, ok := saved[path]; ok {
								want[path] = v
							} else {
								delete(want, path)
							}
						}
						e.write(c.file, string(d.Bytes()))
					}
					restored := !removed && r.IntN(4) == 0
					if restored { // the user puts back a file from an earlier connect
						edited = true
						e.write(c.file, old[r.IntN(len(old))])
						d := parsed()
						for _, path := range pools[c.id] {
							v := at(d, path)
							if v != nil && (strings.HasPrefix(v.Raw, `"user`) || strings.HasPrefix(v.Raw, `"edit`)) {
								want[path] = strings.Trim(v.Raw, `"`)
							} else if s, ok := saved[path]; ok && path != "model_context_window" && (v != nil || aside[path]) {
								want[path] = s
							} else {
								delete(want, path)
							}
						}
					}
					if r.IntN(2) == 0 {
						connect()
					} else if restored || removed {
						break
					}
				}
				d := parsed()
				settle(d)
				for _, path := range bound {
					if _, ok := want[path]; ok && !byUser(d, path) && address[path] != want[addressOf[c.id]] {
						delete(want, path)
						withheld = true
					}
				}
				err := e.m.Disconnect(c.id)
				if withheld != errors.Is(err, ErrCredentialsWithheld) || !withheld && err != nil {
					t.Fatalf("round %d: withheld %v, got %v", i, withheld, err)
				}
				got := e.read(c.file)
				// Directly, without the model: the address and all that is bound to it come
				// from the same moment.
				final, err := parse([]byte(got))
				e.ok(err)
				if url := at(final, addressOf[c.id]); url != nil {
					for _, path := range bound {
						v := at(final, path)
						if v == nil || byUser(d, path) && byUser(d, addressOf[c.id]) {
							continue
						}
						if from := address[path]; jsonRaw(from) != url.Raw {
							t.Fatalf("round %d: %s of %q is next to %s", i, path, from, url.Raw)
						}
					}
				}
				if !edited && got != text {
					t.Fatalf("round %d: not restored exactly\n%s\nwant\n%s", i, got, text)
				}
				flat := flatten(decodedAs(t, c.file, got))
				if name := "model_providers/d-router/name"; c.id == "codex" && want[name] == "" && flat[name] == "D-Router" {
					// Codex does not start if the user's keys are in a table without a name.
					want[name] = flat[name]
					if n := strings.Count(fmt.Sprint(slices.Collect(maps.Keys(flat))), "model_providers/d-router/"); n < 2 {
						t.Fatalf("round %d: only our name is left\n%s", i, got)
					}
				}
				if !reflect.DeepEqual(flat, want) {
					t.Fatalf("round %d: got\n%v\nwant\n%v\nstart\n%s\nend\n%s", i, flat, want, text, got)
				}
				if (strings.Contains(text, "/* head") || strings.Contains(text, "# head")) && !strings.Contains(got, " head") {
					t.Fatalf("round %d: comment lost\n%s", i, got)
				}
			}
		})
	}
}

// render writes a config with random layout, if wanted with a comment.
func render(r *rand.Rand, flat map[string]string, id string) string {
	if id == "codex" {
		return renderTOML(r, flat)
	}
	starts := []string{"{/* head */}", "{\n/* head */\n}\n", "{\n    /* head */ \"z\": [\n    ],\n}"}
	if id == "claude-code" {
		starts = []string{"{}", "", "{\n    \"z\": [\n    ]\n}"}
	}
	d, _ := parseJSON([]byte(starts[r.IntN(3)]))
	for path, v := range flat {
		_ = d.Set(strings.Split(path, "/"), value{Raw: jsonRaw(v), Index: r.IntN(3) - 1})
	}
	return string(d.Bytes())
}

// renderTOML writes a config with sections in any order, or with dotted keys.
func renderTOML(r *rand.Rand, flat map[string]string) string {
	sections := map[string]string{}
	root := []string{"", "# head\n", "# head\n\n"}[r.IntN(3)]
	dotted := r.IntN(4) == 0
	for path, v := range flat {
		names := strings.Split(path, "/")
		n := len(names) - 1
		line := names[n] + []string{" = ", "=", "   = "}[r.IntN(3)] + tomlRaw(v) + []string{"", " # note"}[r.IntN(2)] + "\n"
		if n == 0 {
			root += line
		} else if dotted {
			root += strings.Join(names[:n], ".") + "." + line
		} else {
			sections[strings.Join(names[:n], ".")] += line
		}
	}
	for name, lines := range sections { // in random order
		root += []string{"", "\n", "\n# about\n"}[r.IntN(3)] + "[" + name + "]\n" + lines
	}
	if r.IntN(4) == 0 {
		root = strings.TrimSuffix(root, "\n")
	}
	return root
}

// flatten lists the strings of a config; empty objects and other values are left out.
func flatten(v any) map[string]string {
	out := map[string]string{}
	var walk func(string, any)
	walk = func(path string, v any) {
		switch v := v.(type) {
		case string:
			out[path] = v
		case map[string]any:
			for name, child := range v {
				walk(strings.TrimPrefix(path+"/"+name, "/"), child)
			}
		}
	}
	walk("", v)
	return out
}
