package toolconfig

import (
	"fmt"
	"math/rand/v2"
	"reflect"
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
			"env/FOO", "env/BAR", "theme", "hooks/x/y",
		},
		"opencode": {
			"provider/d-router/options/baseURL", "provider/d-router/options/apiKey", "provider/d-router/npm",
			"provider/d-router/options/headers", "provider/d-router/models/main/limit", "provider/d-router/models/fast/name",
			"model", "small_model", "enabled_providers", "provider/other/name", "theme", "agent/x/model",
		},
	}
	seed := rand.Uint64()
	t.Logf("seed %d", seed)
	for _, c := range toolCases {
		t.Run(c.id, func(t *testing.T) {
			r := rand.New(rand.NewPCG(seed, 1))
			for i := range 80 {
				e := newEnv(t)
				start := map[string]string{}
				for _, path := range pools[c.id] {
					if r.IntN(2) == 0 {
						start[path] = fmt.Sprintf("user %d", r.IntN(1000))
					}
				}
				text := render(r, start)
				e.write(c.file, text)
				e.connect(c.id)

				want := map[string]string{}
				for k, v := range start {
					want[k] = v
				}
				// Deleting a key we took out changes nothing we could see, so the value
				// from before the last connect comes back.
				aside := map[string]string{}
				note := func() {
					d, err := parseJSON([]byte(e.read(c.file)))
					e.ok(err)
					clear(aside)
					for path, v := range want {
						if cur, err := d.Get(strings.Split(path, "/")); err == nil && cur == nil {
							aside[path] = v
						}
					}
				}
				note()
				edited := false
				for range r.IntN(3) { // rounds of edits, each maybe followed by another connect
					for range r.IntN(4) {
						path := pools[c.id][r.IntN(len(pools[c.id]))]
						d, err := parseJSON([]byte(e.read(c.file)))
						e.ok(err)
						edited = true
						if r.IntN(3) == 0 {
							cur, err := d.Get(strings.Split(path, "/"))
							e.ok(err)
							e.ok(d.Delete(strings.Split(path, "/")))
							if v, ok := aside[path]; ok {
								want[path] = v
							} else if cur != nil {
								delete(want, path)
							}
						} else {
							v := fmt.Sprintf("edit %d", r.IntN(1000))
							e.ok(d.Set(strings.Split(path, "/"), value{Raw: jsonRaw(v), Index: r.IntN(5) - 1}))
							want[path] = v
						}
						e.write(c.file, string(d.Bytes()))
					}
					if r.IntN(2) == 0 {
						e.ok(e.m.Connect(c.id, Endpoint{Port: 1000 + r.IntN(9), Key: testKey}))
						note()
					}
				}
				e.disconnect(c.id)
				got := e.read(c.file)
				if !edited && got != text {
					t.Fatalf("round %d: not restored exactly\n%s\nwant\n%s", i, got, text)
				}
				if flat := flatten(decoded(t, got)); !reflect.DeepEqual(flat, want) {
					t.Fatalf("round %d: got\n%v\nwant\n%v\nstart\n%s\nend\n%s", i, flat, want, text, got)
				}
				if !strings.Contains(got, "/* head */") {
					t.Fatalf("round %d: comment lost\n%s", i, got)
				}
			}
		})
	}
}

// render writes a config with random layout.
func render(r *rand.Rand, flat map[string]string) string {
	d, _ := parseJSON([]byte([]string{"{/* head */}", "{\n/* head */\n}\n", "{\n    /* head */ \"z\": [\n    ],\n}"}[r.IntN(3)]))
	for path, v := range flat {
		_ = d.Set(strings.Split(path, "/"), value{Raw: jsonRaw(v), Index: r.IntN(3) - 1})
	}
	return string(d.Bytes())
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
