package provider

import (
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"drouter/internal/config"
)

func TestResolveCatalog(t *testing.T) {
	bearer := func(d Definition) Definition {
		d.AuthHeader, d.AuthPrefix = "Authorization", "Bearer "
		return d
	}
	for preset, want := range map[string]Definition{
		"openai": bearer(Definition{
			Name:   "OpenAI",
			KeyURL: "https://platform.openai.com/api-keys",
			Endpoints: map[Format]string{
				Responses: "https://api.openai.com/v1/responses",
				Chat:      "https://api.openai.com/v1/chat/completions",
			},
			ModelsURL: "https://api.openai.com/v1/models",
		}),
		"anthropic": {
			Name:           "Anthropic",
			KeyURL:         "https://console.anthropic.com/settings/keys",
			Endpoints:      map[Format]string{Messages: "https://api.anthropic.com/v1/messages"},
			CountTokensURL: "https://api.anthropic.com/v1/messages/count_tokens",
			ModelsURL:      "https://api.anthropic.com/v1/models?limit=1000",
			AuthHeader:     "x-api-key",
			ExtraHeaders:   map[string]string{"anthropic-version": "2023-06-01"},
		},
		"gemini": bearer(Definition{
			Name:      "Gemini",
			KeyURL:    "https://aistudio.google.com/app/apikey",
			Endpoints: map[Format]string{Chat: "https://generativelanguage.googleapis.com/v1beta/openai/chat/completions"},
			ModelsURL: "https://generativelanguage.googleapis.com/v1beta/openai/models",
		}),
		"openrouter": bearer(Definition{
			Name:   "OpenRouter",
			KeyURL: "https://openrouter.ai/settings/keys",
			Endpoints: map[Format]string{
				Messages: "https://openrouter.ai/api/v1/messages",
				Chat:     "https://openrouter.ai/api/v1/chat/completions",
			},
			ModelsURL:      "https://openrouter.ai/api/v1/models",
			MessagesModels: []string{"anthropic/", "~anthropic/"},
			VerifyURL:      "https://openrouter.ai/api/v1/key",
		}),
		"deepseek": bearer(Definition{
			Name:      "DeepSeek",
			KeyURL:    "https://platform.deepseek.com/api_keys",
			Endpoints: map[Format]string{Chat: "https://api.deepseek.com/chat/completions"},
			ModelsURL: "https://api.deepseek.com/models",
		}),
	} {
		got, err := Resolve(config.Provider{ID: "mine", Preset: preset, BaseURL: "https://ignored.example"})
		if err != nil {
			t.Errorf("%s: %v", preset, err)
			continue
		}
		want.ID = "mine"
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s:\ngot  %+v\nwant %+v", preset, got, want)
		}
	}
}

func TestResolveUnknownPreset(t *testing.T) {
	if _, err := Resolve(config.Provider{ID: "x", Preset: "nope"}); err == nil {
		t.Fatal("want error")
	}
}

func TestResolveCustomAccepted(t *testing.T) {
	for in, base := range map[string]string{
		"https://example.com/v1":     "https://example.com/v1",
		"https://example.com/v1/":    "https://example.com/v1",
		"http://127.0.0.1:11434/v1":  "http://127.0.0.1:11434/v1",
		"http://127.8.9.10/v1":       "http://127.8.9.10/v1",
		"http://localhost:1234":      "http://localhost:1234",
		"http://[::1]:8080/v1":       "http://[::1]:8080/v1",
		" https://example.com/v1 \n": "https://example.com/v1",
	} {
		d, err := Resolve(config.Provider{ID: "c", Preset: "custom", BaseURL: in})
		if err != nil {
			t.Errorf("%q: %v", in, err)
			continue
		}
		if d.ID != "c" || d.Endpoints[Chat] != base+"/chat/completions" || d.ModelsURL != base+"/models" {
			t.Errorf("%q: got %+v", in, d)
		}
		if d.AuthHeader != "Authorization" || d.AuthPrefix != "Bearer " || d.VerifyURL != "" {
			t.Errorf("%q: got %+v", in, d)
		}
	}
}

func TestResolveCustomRejected(t *testing.T) {
	for _, in := range []string{
		"",
		"example.com/v1",
		"ftp://example.com",
		"https:///v1",
		"https://:443/v1",
		"http://example.com",
		"http://192.168.1.2/v1",
		"http://localhost.example.com/v1",
		"http://127.0.0.1.example.com/v1",
		"https://user:pass@example.com/v1",
		"https://zq9marker@example.com/v1",
		"https://example.com/v1?key=zq9marker",
		"https://example.com/v1?",
		"https://example.com/v1#zq9marker",
		"https://example.com/v1#",
		"https://exa mple.com/zq9marker",
	} {
		_, err := Resolve(config.Provider{ID: "c", Preset: "custom", BaseURL: in})
		if err == nil {
			t.Errorf("%q: want error", in)
			continue
		}
		if strings.Contains(err.Error(), "zq9") || strings.Contains(err.Error(), "pass@") {
			t.Errorf("%q: error echoes URL: %v", in, err)
		}
	}
}

func TestNormalizeKey(t *testing.T) {
	for _, in := range []string{" sk-1\n", "\ufeffsk-1", "\u200b sk-1 \u200b\r\n", "\n\ufeff\u200bsk-1\ufeff"} {
		if got := NormalizeKey(in); got != "sk-1" {
			t.Errorf("NormalizeKey(%q) = %q", in, got)
		}
	}
}

func TestAuthorize(t *testing.T) {
	d, err := Resolve(config.Provider{ID: "a", Preset: "anthropic"})
	if err != nil {
		t.Fatal(err)
	}
	h := http.Header{}
	d.Authorize(h, "k1")
	if h.Get("x-api-key") != "k1" || h.Get("anthropic-version") != "2023-06-01" || h.Get("Authorization") != "" {
		t.Fatalf("headers %v", h)
	}

	d, err = Resolve(config.Provider{ID: "o", Preset: "openai"})
	if err != nil {
		t.Fatal(err)
	}
	h = http.Header{}
	d.Authorize(h, "k2")
	if h.Get("Authorization") != "Bearer k2" {
		t.Fatalf("headers %v", h)
	}

	// A keyless local server gets no empty credential.
	h = http.Header{}
	d.Authorize(h, "")
	if len(h) != 0 {
		t.Fatalf("headers %v", h)
	}
}

func TestPresets(t *testing.T) {
	got := Presets()
	if !slices.IsSorted(got) || len(got) != len(catalog) {
		t.Errorf("presets %v", got)
	}
	for _, id := range got {
		if d, err := Resolve(config.Provider{ID: id, Preset: id}); err != nil || d.Name == "" || d.KeyURL == "" {
			t.Errorf("%s: %+v %v", id, d, err)
		}
	}
}
