package server

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func gzipped(s string) string {
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	io.WriteString(z, s)
	z.Close()
	return b.String()
}

func TestBody(t *testing.T) {
	const limit = 1000
	pad := func(n int) string { // a request of n bytes for a model that does not exist
		const head, tail = `{"model":"none","x":"`, `"}`
		return head + strings.Repeat("a", n-len(head)-len(tail)) + tail
	}
	small := gzipped(pad(limit + 1))
	if len(small) >= limit {
		t.Fatal("not compressed")
	}
	f := newFixture(t)
	f.Handler = newHandler(f.options, limit)
	for name, c := range map[string]struct {
		encoding, body string
		want           int
	}{
		"at the limit":           {"", pad(limit), 404},
		"over the limit":         {"", pad(limit + 1), 413},
		"far over the limit":     {"", pad(5 * limit), 413},
		"gzip":                   {"gzip", gzipped(pad(limit)), 404},
		"gzip, other case":       {"GZip", gzipped(pad(limit)), 404},
		"gzip, decoded too long": {"gzip", small, 413},
		"identity":               {"identity", pad(limit), 404},
		"zstd":                   {"zstd", "x", 415},
		"two encodings":          {"gzip, gzip", "x", 415},
		"not gzip":               {"gzip", "MARKER", 400},
		"cut gzip":               {"gzip", small[:len(small)-12], 400},
		"malformed":              {"", `{"model":"main","x":MARKER`, 400},
		"empty":                  {"", "", 400},
		"trailing":               {"", `{"model":"none"} MARKER`, 400},
		"array":                  {"", `["MARKER"]`, 400},
		"null":                   {"", `null`, 400},
		"no model":               {"", `{"Model":"MARKER"}`, 400},
		"model of another type":  {"", `{"model":["MARKER"]}`, 400},
		"model null":             {"", `{"model":null}`, 400},
		"stream of another type": {"", `{"model":"none","stream":"MARKER"}`, 400},
		"stream null":            {"", `{"model":"none","stream":null}`, 404},
	} {
		t.Run(name, func(t *testing.T) {
			for _, path := range []string{messagesPath, chatPath} {
				r := request("POST", path, c.body)
				if c.encoding != "" {
					r.Header.Set("Content-Encoding", c.encoding)
				}
				if m := wantError(t, f.do(r), path, c.want); strings.Contains(m, "MARKER") {
					t.Errorf("the message quotes the request: %s", m)
				}
			}
		})
	}
	if strings.Contains(f.log.String(), "MARKER") {
		t.Errorf("log %s", &f.log)
	}
}

// Over a real connection the tool must get the 413 while it is still sending.
func TestLargeBody(t *testing.T) {
	const head, tail = `{"model":"none","x":"`, `"}`
	f := newFixture(t)
	for _, c := range []struct{ limit, size, want int }{
		{0, 64 << 20, 404}, {0, 64<<20 + 1, 413}, {4 << 20, 7 << 20, 413},
	} {
		var h http.Handler = f
		if c.limit > 0 {
			h = newHandler(f.options, int64(c.limit))
		}
		s := httptest.NewServer(h)
		body := head + strings.Repeat("a", c.size-len(head)-len(tail)) + tail
		r, _ := http.NewRequest("POST", s.URL+messagesPath, strings.NewReader(body))
		r.Header.Set("x-api-key", localKey)
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != c.want {
			t.Errorf("%d bytes: status %d, want %d", c.size, resp.StatusCode, c.want)
		}
		s.Close()
	}
}
