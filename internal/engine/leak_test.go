package engine

import (
	"bytes"
	"compress/gzip"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"drouter/internal/config"
)

// No key and no content may reach the data directory or the log.
func TestNothingLeaks(t *testing.T) {
	const (
		prompt   = "PROMPT-MARKER"
		reply    = "REPLY-MARKER"
		wrongKey = "dr-WRONG-KEY-MARKER"
		agent    = "AGENT-MARKER"
	)
	f := newFixture(t)
	// The provider quotes everything it gets, and its behaviour is in the model name.
	url := upstream(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		echo := strings.NewReplacer(`"`, "", `\`, "").Replace(r.Header.Get("Authorization") + string(body) + reply)
		failure := `{"error":{"message":"` + echo + `","code":"` + echo + `"}}`
		switch text := string(body); {
		case strings.Contains(text, `"unauthorized"`):
			w.WriteHeader(401)
			io.WriteString(w, failure)
		case strings.Contains(text, `"rejects"`):
			w.WriteHeader(400)
			io.WriteString(w, failure)
		case strings.Contains(text, `"breaks"`):
			io.WriteString(w, strings.ReplaceAll(chunkText, "hello", reply)+"data: "+failure+"\n\n")
		default:
			io.WriteString(w, strings.ReplaceAll(chatReply, "hello", reply))
		}
	})
	f.add("up", url)
	f.add("other", url)
	if err := f.SetRoutes(refs("up/works"), nil, refs("other/unauthorized", "up/rejects", "up/breaks")); err != nil {
		t.Fatal(err)
	}
	if f.AddProvider(t.Context(), config.Provider{ID: "bad", Preset: "custom", BaseURL: url}, "sk-WRONG-MARKER") == nil {
		t.Error("a wrong key was accepted")
	}
	f.start()

	body := func(model, more string) string {
		return `{"model":"` + model + `",` + more + `"a ` + prompt + `":1,"logit_bias":{"` + prompt + `":1},"messages":[{"role":"user","content":"` + prompt + `"}]}`
	}
	var zipped bytes.Buffer
	z := gzip.NewWriter(&zipped)
	io.WriteString(z, body("main", ""))
	z.Close()
	for _, c := range []struct {
		name, path, body string
		header           map[string]string
		status           int
		want             string // in the answer
	}{
		{"ok", "", body("main", ""), nil, 200, reply},
		{"translated", "/v1/messages", body("main", `"max_tokens":9,`), nil, 200, reply},
		{"gzip", "", zipped.String(), map[string]string{"Content-Encoding": "gzip"}, 200, reply},
		{"cut gzip", "", zipped.String()[:zipped.Len()-9], map[string]string{"Content-Encoding": "gzip"}, 400, ""},
		{"unauthorized", "", body("other/unauthorized", ""), nil, 502, "API key rejected"},
		{"rejected", "", body("up/rejects", ""), nil, 400, prompt}, // only the tool may see it
		{"breaks", "", body("up/breaks", `"stream":true,`), nil, 200, `"error"`},
		{"malformed", "", `{"model":"main","messages":` + prompt, nil, 400, ""},
		{"unknown model", "", body(prompt, ""), nil, 404, ""},
		{"count", "/v1/messages/count_tokens", body("main", ""), nil, 200, "input_tokens"},
		{"wrong key", "", body("main", ""), map[string]string{"X-Api-Key": wrongKey}, 401, ""},
		{"page", "", body("main", ""), map[string]string{"Origin": "https://" + prompt}, 403, ""},
	} {
		r := f.request(c.body)
		if c.path != "" {
			r.URL.Path = c.path
		}
		r.Header.Set("User-Agent", agent)
		r.Header.Set("Cookie", prompt)
		for name, value := range c.header {
			r.Header.Set(name, value)
		}
		status, answer := f.send(r)
		if status != c.status || !strings.Contains(answer, c.want) {
			t.Errorf("%s: %d %s", c.name, status, answer)
		}
		if strings.Contains(answer, providerKey) || strings.Contains(answer, f.LocalKey()) {
			t.Errorf("%s: a key in the answer %s", c.name, answer)
		}
	}
	f.stop()
	if n := len(f.usage()); n != 7 {
		t.Errorf("%d usage records, want 7", n)
	}

	secret := []string{prompt, reply, wrongKey, agent, "WRONG-MARKER", providerKey, f.LocalKey()}
	scan := func(when, wantFile string) {
		t.Helper()
		var all []byte
		found := false
		err := filepath.WalkDir(f.dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			b, err := os.ReadFile(path)
			found = found || d.Name() == wantFile
			for _, s := range secret {
				if bytes.Contains(b, []byte(s)) {
					t.Errorf("%s: %s contains %s", when, d.Name(), s)
				}
			}
			all = append(all, b...)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		// Proves that the scan sees what is stored.
		if !found || !bytes.Contains(all, []byte("up/works")) && !bytes.Contains(all, []byte(`"works"`)) {
			t.Errorf("%s: the scan did not find the settings", when)
		}
	}
	scan("open", databaseName+"-wal")
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	scan("closed", databaseName)

	log := f.log.String()
	for _, s := range secret {
		if strings.Contains(log, s) {
			t.Errorf("the log contains %s:\n%s", s, log)
		}
	}
	if !strings.Contains(log, "up/works") || !strings.Contains(log, "API key rejected") {
		t.Errorf("log %s", log)
	}
}
