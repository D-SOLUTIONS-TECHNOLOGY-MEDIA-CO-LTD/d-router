package provider

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const testKey = "sk-zq9marker"

// testDef points a bearer definition at url.
func testDef(url string) Definition {
	return Definition{ID: "t", ModelsURL: url + "/models", AuthHeader: "Authorization", AuthPrefix: "Bearer "}
}

func serve(t *testing.T, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return s
}

func reply(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		io.WriteString(w, body)
	}
}

func assertNoKey(t *testing.T, err error) {
	t.Helper()
	if err != nil && strings.Contains(err.Error(), "zq9") {
		t.Errorf("error leaks key: %v", err)
	}
}

func TestVerifyStatus(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
		ok     bool
		badKey bool
	}{
		{status: 200, ok: true},
		{status: 402, ok: true},
		{status: 429, ok: true},
		{status: 401, badKey: true},
		{status: 403, badKey: true},
		// Gemini answers a wrong key with 400, sometimes inside an array.
		{status: 400, body: `{"error":{"code":400,"message":"Please pass a valid API key","status":"INVALID_ARGUMENT"}}`, badKey: true},
		{status: 400, body: `[{"error":{"details":[{"reason":"API_KEY_INVALID"}]}}]`, badKey: true},
		{status: 400, body: `{"error":"bad parameter"}`},
		{status: 404},
		{status: 500, body: "echo " + testKey},
	} {
		s := serve(t, reply(tc.status, tc.body))
		err := Verify(context.Background(), s.Client(), testDef(s.URL), testKey)
		switch {
		case tc.ok:
			if err != nil {
				t.Errorf("%d: %v", tc.status, err)
			}
		case tc.badKey:
			if !errors.Is(err, ErrBadKey) {
				t.Errorf("%d: err = %v, want ErrBadKey", tc.status, err)
			}
		default:
			if err == nil || errors.Is(err, ErrBadKey) || errors.Is(err, ErrOffline) {
				t.Errorf("%d %q: err = %v, want another error", tc.status, tc.body, err)
			}
		}
		assertNoKey(t, err)
	}
}

func TestVerifyRequest(t *testing.T) {
	var path, auth, extra string
	s := serve(t, func(_ http.ResponseWriter, r *http.Request) {
		path, auth, extra = r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("X-Extra")
	})
	d := testDef(s.URL)
	d.ExtraHeaders = map[string]string{"X-Extra": "1"}
	if err := Verify(context.Background(), s.Client(), d, " "+testKey+"\n"); err != nil {
		t.Fatal(err)
	}
	if path != "/models" || auth != "Bearer "+testKey || extra != "1" {
		t.Fatalf("path %q, auth %q, extra %q", path, auth, extra)
	}
	d.VerifyURL = s.URL + "/key"
	if err := Verify(context.Background(), s.Client(), d, testKey); err != nil {
		t.Fatal(err)
	}
	if path != "/key" {
		t.Fatalf("path %q, want VerifyURL", path)
	}
}

func TestControlCharacterKeySendsNothing(t *testing.T) {
	var calls atomic.Int32
	s := serve(t, func(http.ResponseWriter, *http.Request) { calls.Add(1) })
	for _, key := range []string{"sk-zq9\nmarker", "sk-zq9\x00marker", "sk-zq9\tmarker", "sk-zq9\x7fmarker"} {
		err := Verify(context.Background(), s.Client(), testDef(s.URL), key)
		if !errors.Is(err, ErrBadKey) {
			t.Errorf("Verify %q: %v", key, err)
		}
		assertNoKey(t, err)
		if _, err := ListModels(context.Background(), s.Client(), testDef(s.URL), key); !errors.Is(err, ErrBadKey) {
			t.Errorf("ListModels %q: %v", key, err)
		}
	}
	if n := calls.Load(); n != 0 {
		t.Fatalf("%d requests sent", n)
	}
}

func TestOffline(t *testing.T) {
	closed := httptest.NewServer(reply(200, ""))
	closed.Close()
	release := make(chan struct{})
	slow := serve(t, func(http.ResponseWriter, *http.Request) { <-release })
	t.Cleanup(func() { close(release) }) // runs before the server's Close

	short := &http.Client{Timeout: 50 * time.Millisecond}
	deadline, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	for name, err := range map[string]error{
		"closed server":   Verify(context.Background(), http.DefaultClient, testDef(closed.URL), testKey),
		"client timeout":  Verify(context.Background(), short, testDef(slow.URL), testKey),
		"caller deadline": Verify(deadline, http.DefaultClient, testDef(slow.URL), testKey),
	} {
		if !errors.Is(err, ErrOffline) {
			t.Errorf("%s: err = %v, want ErrOffline", name, err)
		}
		assertNoKey(t, err)
	}
	if _, err := ListModels(context.Background(), http.DefaultClient, testDef(closed.URL), testKey); !errors.Is(err, ErrOffline) {
		t.Errorf("ListModels: %v", err)
	}
}

func TestCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	s := serve(t, func(w http.ResponseWriter, r *http.Request) {
		// Send headers and part of the body, then cancel mid-read.
		io.WriteString(w, `{"data":[`)
		w.(http.Flusher).Flush()
		cancel()
		<-r.Context().Done()
	})
	if _, err := ListModels(ctx, s.Client(), testDef(s.URL), testKey); err != context.Canceled {
		t.Fatalf("mid-body: err = %v", err)
	}
	if err := Verify(ctx, s.Client(), testDef(s.URL), testKey); err != context.Canceled {
		t.Fatalf("before request: err = %v", err)
	}
}

func TestRedirectToOtherHostRefused(t *testing.T) {
	var reached atomic.Int32
	other := serve(t, func(http.ResponseWriter, *http.Request) { reached.Add(1) })
	s := serve(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/models?leak="+testKey, http.StatusTemporaryRedirect)
	})
	d := testDef(s.URL)
	d.AuthHeader, d.AuthPrefix = "x-api-key", "" // not stripped by net/http
	client := s.Client()

	err := Verify(context.Background(), client, d, testKey)
	if err == nil || errors.Is(err, ErrOffline) || errors.Is(err, ErrBadKey) {
		t.Fatalf("Verify: err = %v, want a redirect error", err)
	}
	assertNoKey(t, err)
	if _, err := ListModels(context.Background(), client, d, testKey); err == nil {
		t.Fatal("ListModels: want error")
	}
	if n := reached.Load(); n != 0 {
		t.Fatalf("other host got %d requests", n)
	}
	if client.CheckRedirect != nil {
		t.Fatal("caller's client was modified")
	}
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestRedirectToClearTextRefused(t *testing.T) {
	var urls []string
	client := SameHostOnly(&http.Client{Transport: roundTripper(func(r *http.Request) (*http.Response, error) {
		urls = append(urls, r.URL.String())
		return &http.Response{
			StatusCode: http.StatusTemporaryRedirect,
			Header:     http.Header{"Location": {"http://api.test/models"}},
			Body:       http.NoBody,
			Request:    r,
		}, nil
	})})
	if _, err := client.Get("https://api.test/models"); !errors.Is(err, errRedirect) {
		t.Errorf("err = %v, want errRedirect", err)
	}
	if len(urls) != 1 {
		t.Errorf("requests: %v", urls)
	}
}

func TestRedirectSameHost(t *testing.T) {
	s := serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/models":
			http.Redirect(w, r, "/moved", http.StatusTemporaryRedirect)
		case "/loop/models":
			http.Redirect(w, r, "/loop/models", http.StatusTemporaryRedirect)
		}
	})
	if err := Verify(context.Background(), s.Client(), testDef(s.URL), testKey); err != nil {
		t.Fatal(err)
	}
	if err := Verify(context.Background(), s.Client(), testDef(s.URL+"/loop"), testKey); err == nil {
		t.Fatal("endless redirect: want error")
	}
}

func TestListModels(t *testing.T) {
	s := serve(t, reply(200, `{"object":"list","data":[
		{"id":"b"},{"id":"models/a"},{"id":"b"},{"id":""},{"id":"vendor/c"}]}`))
	got, err := ListModels(context.Background(), s.Client(), testDef(s.URL), testKey)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"a", "b", "vendor/c"}; !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}

	for _, body := range []string{`{"data":[]}`, `{"data":null}`} {
		empty := serve(t, reply(200, body))
		if got, err := ListModels(context.Background(), empty.Client(), testDef(empty.URL), testKey); err != nil || len(got) != 0 {
			t.Errorf("%s: %v, %v", body, got, err)
		}
	}
}

func TestListModelsErrors(t *testing.T) {
	huge := `{"data":[{"id":"a"}]}` + strings.Repeat(" ", 16<<20)
	for name, tc := range map[string]struct {
		status int
		body   string
		badKey bool
	}{
		"unauthorized": {status: 401, badKey: true},
		"rate limited": {status: 429},
		"server error": {status: 500, body: "echo " + testKey},
		"not JSON":     {status: 200, body: testKey},
		"no data":      {status: 200, body: `{"error":"` + testKey + `"}`},
		"data scalar":  {status: 200, body: `{"data":"` + testKey + `"}`},
		"too large":    {status: 200, body: huge},
	} {
		s := serve(t, reply(tc.status, tc.body))
		_, err := ListModels(context.Background(), s.Client(), testDef(s.URL), testKey)
		if err == nil || errors.Is(err, ErrOffline) || errors.Is(err, ErrBadKey) != tc.badKey {
			t.Errorf("%s: err = %v", name, err)
		}
		assertNoKey(t, err)
	}
}
