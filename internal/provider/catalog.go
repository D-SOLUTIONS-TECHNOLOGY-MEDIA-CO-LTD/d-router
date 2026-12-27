// Package provider knows the supported upstream providers: their endpoints,
// authentication, key verification and model listing.
package provider

import (
	"errors"
	"fmt"
	"maps"
	"net"
	"net/url"
	"slices"
	"strings"

	"drouter/internal/config"
)

// Format is an API wire format.
type Format string

const (
	Messages  Format = "messages"
	Chat      Format = "chat"
	Responses Format = "responses"
)

// PresetCustom is the preset of a provider with a base URL of its own.
const PresetCustom = "custom"

// Definition describes how to call one configured provider.
type Definition struct {
	ID, Name, KeyURL                     string
	Endpoints                            map[Format]string
	CountTokensURL, ModelsURL, VerifyURL string // empty VerifyURL: use ModelsURL
	AuthHeader, AuthPrefix               string
	ExtraHeaders                         map[string]string
	// MessagesModels limits the Messages endpoint to models with one of these
	// prefixes. Empty: no limit.
	MessagesModels []string
}

// Speaks reports whether the provider takes requests for model in format f.
func (d Definition) Speaks(f Format, model string) bool {
	if d.Endpoints[f] == "" {
		return false
	}
	return f != Messages || len(d.MessagesModels) == 0 ||
		slices.ContainsFunc(d.MessagesModels, func(prefix string) bool { return strings.HasPrefix(model, prefix) })
}

var catalog = map[string]Definition{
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
		// The list is paginated, 20 per page by default.
		ModelsURL:    "https://api.anthropic.com/v1/models?limit=1000",
		AuthHeader:   "x-api-key",
		ExtraHeaders: map[string]string{"anthropic-version": "2023-06-01"},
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
		ModelsURL: "https://openrouter.ai/api/v1/models",
		// For other models it refuses tools that Claude Code loads later (defer_loading).
		MessagesModels: []string{"anthropic/", "~anthropic/"},
		VerifyURL:      "https://openrouter.ai/api/v1/key", // the model list is public
	}),
	"deepseek": bearer(Definition{
		Name:      "DeepSeek",
		KeyURL:    "https://platform.deepseek.com/api_keys",
		Endpoints: map[Format]string{Chat: "https://api.deepseek.com/chat/completions"},
		ModelsURL: "https://api.deepseek.com/models",
	}),
}

// Presets returns the sorted IDs of the catalog; PresetCustom is not one of them.
func Presets() []string { return slices.Sorted(maps.Keys(catalog)) }

func bearer(d Definition) Definition {
	d.AuthHeader, d.AuthPrefix = "Authorization", "Bearer "
	return d
}

// Resolve returns the definition of p: the catalog row named by p.Preset,
// under the instance ID p.ID. BaseURL is only used by the custom preset.
func Resolve(p config.Provider) (Definition, error) {
	if p.Preset == PresetCustom {
		base, err := customBaseURL(p.BaseURL)
		if err != nil {
			return Definition{}, fmt.Errorf("provider %q: %w", p.ID, err)
		}
		return bearer(Definition{
			ID:        p.ID,
			Name:      "Custom",
			Endpoints: map[Format]string{Chat: base + "/chat/completions"},
			ModelsURL: base + "/models",
		}), nil
	}
	d, ok := catalog[p.Preset]
	if !ok {
		return Definition{}, fmt.Errorf("provider %q: unknown preset", p.ID)
	}
	d.ID = p.ID
	// Callers must not be able to change the catalog.
	d.Endpoints = maps.Clone(d.Endpoints)
	d.ExtraHeaders = maps.Clone(d.ExtraHeaders)
	return d, nil
}

// customBaseURL validates a user-supplied base URL. Its errors never quote the
// input, which may hold credentials.
func customBaseURL(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	u, err := url.Parse(s)
	if err != nil || u.Hostname() == "" {
		return "", errors.New("base URL is not a valid URL")
	}
	if u.User != nil || u.RawQuery != "" || u.ForceQuery || strings.Contains(s, "#") {
		return "", errors.New("base URL must not contain credentials, a query or a fragment")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && isLoopback(u.Hostname())) {
		return "", errors.New("base URL must use https (http is allowed for this computer only)")
	}
	return strings.TrimSuffix(s, "/"), nil
}

func isLoopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
