package server

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestAuthentication(t *testing.T) {
	f := newFixture(t)
	for name, c := range map[string]struct {
		header http.Header
		ok     bool
	}{
		"none":             {http.Header{}, false},
		"wrong bearer":     {http.Header{"Authorization": {"Bearer dr-wrong"}}, false},
		"wrong x-api-key":  {http.Header{"X-Api-Key": {"dr-locaL"}}, false},
		"longer":           {http.Header{"X-Api-Key": {localKey + "x"}}, false},
		"no scheme":        {http.Header{"Authorization": {localKey}}, false},
		"basic":            {http.Header{"Authorization": {"Basic " + localKey}}, false},
		"empty":            {http.Header{"Authorization": {"Bearer "}, "X-Api-Key": {""}}, false},
		"bearer":           {http.Header{"Authorization": {"Bearer " + localKey}}, true},
		"lower case":       {http.Header{"Authorization": {"bearer " + localKey}}, true},
		"x-api-key":        {http.Header{"X-Api-Key": {localKey}}, true},
		"only x-api-key":   {http.Header{"X-Api-Key": {localKey}, "Authorization": {"Bearer other"}}, true},
		"only the bearer":  {http.Header{"X-Api-Key": {"other"}, "Authorization": {"Bearer " + localKey}}, true},
		"both of them bad": {http.Header{"X-Api-Key": {"other"}, "Authorization": {"Bearer other"}}, false},
	} {
		t.Run(name, func(t *testing.T) {
			for path, method := range map[string]string{
				messagesPath: "POST", countPath: "POST", chatPath: "POST", responsesPath: "POST", modelsPath: "GET",
			} {
				r := request(method, path, "{")
				r.Header = c.header
				w := f.do(r)
				if c.ok {
					if w.Code == http.StatusUnauthorized {
						t.Errorf("%s was refused", path)
					}
				} else if m := wantError(t, w, path, http.StatusUnauthorized); !strings.Contains(m, "D-Router key") {
					t.Errorf("message %q", m)
				}
			}
		})
	}
	f.wantDone(t, 0)
}

func TestEmptyKeyNeverAuthenticates(t *testing.T) {
	f := newFixture(t)
	f.options.LocalKey = func() string { return "" }
	f.Handler = Handler(f.options)
	for _, header := range []http.Header{{}, {"Authorization": {"Bearer "}}, {"X-Api-Key": {""}}} {
		r := request("GET", modelsPath, "")
		r.Header = header
		wantError(t, f.do(r), modelsPath, http.StatusUnauthorized)
	}
}

func TestHost(t *testing.T) {
	f := newFixture(t)
	for host, ok := range map[string]bool{
		"127.0.0.1": true, "127.0.0.1:20777": true, "localhost": true, "LocalHost:20777": true,
		"": false, ":20777": false, "evil.com": false, "evil.com:20777": false, "localhost.evil.com": false,
		"127.0.0.1.evil.com": false, "127.0.0.1:evil": false, "127.0.0.1:": false, "127.0.0.2": false,
		"[::1]:20777": false, "0.0.0.0": false, "evil.com:127.0.0.1": false, "localhost:1:2": false,
	} {
		r := request("GET", modelsPath, "")
		r.Host = host
		want := http.StatusForbidden
		if ok {
			want = http.StatusOK
		}
		if w := f.do(r); w.Code != want {
			t.Errorf("Host %q: status %d, want %d", host, w.Code, want)
		}
	}
}

func TestOrigin(t *testing.T) {
	f := newFixture(t)
	for _, origin := range []string{"https://evil.com", "http://127.0.0.1:20777", "null", ""} {
		r := request("POST", messagesPath, chatRequest)
		r.Header["Origin"] = []string{origin}
		w := f.do(r)
		wantError(t, w, messagesPath, http.StatusForbidden)
		for name := range w.Header() {
			if strings.HasPrefix(name, "Access-Control-") {
				t.Errorf("CORS header %s", name)
			}
		}
	}
	r := request("OPTIONS", messagesPath, "")
	r.Header.Set("Origin", "https://evil.com")
	wantError(t, f.do(r), messagesPath, http.StatusForbidden)
	f.wantDone(t, 0)
}

func TestPathsAndMethods(t *testing.T) {
	f := newFixture(t)
	for _, path := range []string{"/", "/v1", "/v1/messages/", "/v1/messages/batches", "/v1/responses/1", "/v1/models/main", "/dashboard", "/V1/models"} {
		for _, method := range []string{"GET", "POST"} {
			wantError(t, f.do(request(method, path, "")), path, http.StatusNotFound)
		}
	}
	for path, allow := range map[string]string{
		messagesPath: "POST", countPath: "POST", chatPath: "POST", responsesPath: "POST", modelsPath: "GET",
	} {
		for _, method := range []string{"GET", "HEAD", "POST", "PUT", "DELETE", "OPTIONS"} {
			if method == allow {
				continue
			}
			w := f.do(request(method, path, ""))
			wantError(t, w, path, http.StatusMethodNotAllowed)
			if got := w.Header().Get("Allow"); got != allow {
				t.Errorf("%s %s: Allow %q", method, path, got)
			}
		}
	}
}

func TestOrderOfChecks(t *testing.T) {
	f := newFixture(t)
	f.options.Paused = func() bool { return true }
	f.Handler = Handler(f.options)
	r := request("GET", chatPath, "{")
	r.Host = "evil.com"
	r.Header.Set("Origin", "null")
	r.Header.Del("Authorization")
	steps := []struct {
		status int
		fix    func()
	}{
		{403, func() { r.Host = "localhost" }},
		{403, func() { r.Header.Del("Origin") }},
		{405, func() { r.Method = "POST" }},
		{401, func() { r.Header.Set("X-Api-Key", localKey) }},
		{503, func() { f.options.Paused = nil; f.Handler = Handler(f.options) }},
		{400, func() {}},
	}
	for i, s := range steps {
		if w := f.do(r); w.Code != s.status {
			t.Errorf("step %d: status %d, want %d", i, w.Code, s.status)
		}
		s.fix()
	}
}

func TestPaused(t *testing.T) {
	f := newFixture(t)
	f.options.Paused = func() bool { return true }
	f.Handler = Handler(f.options)
	for _, path := range []string{messagesPath, countPath, chatPath, responsesPath} {
		m := wantError(t, f.do(request("POST", path, chatRequest)), path, http.StatusServiceUnavailable)
		if !strings.Contains(m, "paused") {
			t.Errorf("message %q", m)
		}
	}
	f.wantDone(t, 0)
}

func TestModelsErrors(t *testing.T) {
	f := newFixture(t)
	for method, want := range map[string]int{"POST": 405, "GET": 401} {
		r := request(method, modelsPath, "")
		r.Header = http.Header{"Anthropic-Version": {"2023-06-01"}}
		wantError(t, f.do(r), messagesPath, want) // in the shape of Messages
	}
}

func TestModels(t *testing.T) {
	f := newFixture(t)
	want := []string{"main", "fast", "up/a/b", "up/small", "up/extra"}
	var list struct {
		Object  string
		HasMore *bool  `json:"has_more"`
		FirstID string `json:"first_id"`
		LastID  string `json:"last_id"`
		Data    []struct {
			ID, Object, Type string
			DisplayName      string `json:"display_name"`
			CreatedAt        string `json:"created_at"`
		}
	}
	ids := func() (ids []string) {
		for _, m := range list.Data {
			ids = append(ids, m.ID)
		}
		return ids
	}

	w := f.do(request("GET", modelsPath, ""))
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || w.Code != 200 {
		t.Fatal(w.Code, err)
	}
	if list.Object != "list" || list.Data[0].Object != "model" || !slices.Equal(ids(), want) {
		t.Errorf("chat shape: %s", w.Body)
	}

	r := request("GET", modelsPath, "")
	r.Header.Set("anthropic-version", "2023-06-01")
	w = f.do(r)
	list.Data, list.Object = nil, ""
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || w.Code != 200 {
		t.Fatal(w.Code, err)
	}
	if list.Object != "" || list.HasMore == nil || *list.HasMore || list.FirstID != "main" || list.LastID != "up/extra" ||
		list.Data[0].Type != "model" || list.Data[0].DisplayName == "" || !slices.Equal(ids(), want) {
		t.Errorf("messages shape: %s", w.Body)
	}
	if _, err := time.Parse(time.RFC3339, list.Data[0].CreatedAt); err != nil {
		t.Error(err)
	}
	f.wantDone(t, 0)
}
