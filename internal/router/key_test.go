package router

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"drouter/internal/config"
)

func TestProviderChanged(t *testing.T) {
	f := newFixture(t, "anthropic/a", "deepseek/b")
	f.deps.Key = func(p config.Provider) (string, error) {
		if p != (config.Provider{ID: p.ID, Preset: p.ID}) {
			t.Errorf("asked for %+v", p)
		}
		if p.ID == "anthropic" {
			return "", ErrProviderChanged
		}
		return "key-of-" + p.ID, nil
	}
	out, _, err := f.chat("main")
	if err != nil || out.Ref.Provider != "deepseek" || len(out.Attempts) != 1 || out.Attempts[0].Reason != "provider was changed" {
		t.Errorf("%+v %v", out, err)
	}
	if got := f.seen("deepseek"); len(got) != 1 || got[0].header.Get("Authorization") != "Bearer key-of-deepseek" {
		t.Errorf("requests %+v", got)
	}
	f.wantState("anthropic", StateOK)
	f.wantState("anthropic/a", StateOK)

	if _, _, err := f.chat("anthropic/a"); !errors.As(err, new(*ExhaustedError)) || !strings.Contains(err.Error(), "provider was changed") {
		t.Errorf("error %v", err)
	}
	if _, err := f.CountTokens(t.Context(), []byte(messagesRequest), "main", http.Header{}); err != nil {
		t.Error(err)
	}
	f.wantCalls(map[string]int{"deepseek": 1})
}
