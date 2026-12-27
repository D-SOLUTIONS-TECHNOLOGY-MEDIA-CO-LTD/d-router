package server

import (
	"net/http"
	"testing"
)

func TestOnRefused(t *testing.T) {
	for _, c := range []struct {
		reason string
		status int
		change func(*fixture, *http.Request)
	}{
		{"wrong key", 401, func(_ *fixture, r *http.Request) { r.Header.Set("Authorization", "Bearer SECRET") }},
		{"web page", 403, func(_ *fixture, r *http.Request) { r.Header.Set("Origin", "https://SECRET") }},
		{"wrong host", 403, func(_ *fixture, r *http.Request) { r.Host = "SECRET.example" }},
		{"unknown address", 404, func(_ *fixture, r *http.Request) { r.URL.Path = "/v1/SECRET" }},
		{"wrong method", 405, func(_ *fixture, r *http.Request) { r.Method = "PUT" }},
		{"paused", 503, func(f *fixture, _ *http.Request) { f.options.Paused = func() bool { return true } }},
		{"", 200, func(*fixture, *http.Request) {}},
	} {
		f := newFixture(t)
		type refusal struct {
			tool, reason string
			status       int
		}
		var got []refusal
		f.options.OnRefused = func(tool, reason string, status int) { got = append(got, refusal{tool, reason, status}) }
		r := request("POST", chatPath, chatRequest)
		r.Header.Set("User-Agent", "codex_exec/1.0 SECRET")
		c.change(f, r)
		f.Handler = Handler(f.options)
		if w := f.do(r); w.Code != c.status {
			t.Errorf("%s: status %d, want %d", c.reason, w.Code, c.status)
		}
		if c.reason == "" {
			if len(got) != 0 {
				t.Errorf("a good request was refused: %v", got)
			}
		} else if len(got) != 1 || got[0] != (refusal{"codex", c.reason, c.status}) {
			t.Errorf("%s: got %v", c.reason, got)
		}
	}
}
