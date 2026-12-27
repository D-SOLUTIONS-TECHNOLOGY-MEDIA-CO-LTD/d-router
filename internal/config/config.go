// Package config defines the user settings of D-Router.
package config

import (
	"errors"
	"fmt"
	"strings"
)

const (
	defaultPort = 20777
	minPort     = 1024
	maxPort     = 65535
)

// ModelRef names a model offered by a configured provider.
type ModelRef struct{ Provider, Model string }

// String returns "provider/model".
func (r ModelRef) String() string { return r.Provider + "/" + r.Model }

// ParseModelRef splits s at the first "/"; model names may contain more.
func ParseModelRef(s string) (ModelRef, error) {
	provider, model, _ := strings.Cut(s, "/")
	if provider == "" || model == "" {
		return ModelRef{}, fmt.Errorf("invalid model reference %q: want provider/model", s)
	}
	return ModelRef{Provider: provider, Model: model}, nil
}

// Provider is a configured upstream. API keys are kept in the secret store.
type Provider struct{ ID, Preset, BaseURL string }

// Settings is everything the user can configure.
type Settings struct {
	Port      int
	Providers []Provider
	// Main, Fast and Extra are ordered model lists.
	Main, Fast, Extra []ModelRef
}

// Default returns the settings of a fresh install.
func Default() Settings { return Settings{Port: defaultPort} }

// Validate checks the port, provider IDs and model references.
func (s Settings) Validate() error {
	if s.Port < minPort || s.Port > maxPort {
		return fmt.Errorf("port %d is outside %d-%d", s.Port, minPort, maxPort)
	}
	ids := make(map[string]bool, len(s.Providers))
	for _, p := range s.Providers {
		switch {
		case p.ID == "":
			return errors.New("provider ID is empty")
		case strings.Contains(p.ID, "/"):
			return fmt.Errorf("provider ID %q must not contain %q", p.ID, "/")
		case ids[p.ID]:
			return fmt.Errorf("duplicate provider ID %q", p.ID)
		}
		ids[p.ID] = true
	}
	for _, list := range [][]ModelRef{s.Main, s.Fast, s.Extra} {
		for _, r := range list {
			if !ids[r.Provider] {
				return fmt.Errorf("model %q refers to unknown provider %q", r, r.Provider)
			}
			if r.Model == "" {
				return fmt.Errorf("empty model name for provider %q", r.Provider)
			}
		}
	}
	return nil
}
