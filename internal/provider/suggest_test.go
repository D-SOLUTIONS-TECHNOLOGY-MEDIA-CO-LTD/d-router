package provider

import (
	"os"
	"slices"
	"strings"
	"testing"
)

func TestSuggest(t *testing.T) {
	for preset, want := range map[string][2]string{
		"anthropic":  {"claude-sonnet-5-6", "claude-haiku-5-5"},
		"openai":     {"gpt-6.2-sol", "gpt-6-luna"},
		"gemini":     {"gemini-4-neon", "gemini-3.5-flash-lite"},
		"openrouter": {"anthropic/claude-sonnet-5.6", "anthropic/claude-haiku-5.5"},
		"deepseek":   {"deepseek-flash", "deepseek-flash"},
	} {
		b, err := os.ReadFile("testdata/models-" + preset + ".txt")
		if err != nil {
			t.Fatal(err)
		}
		models := strings.Fields(afterSource(b))
		for range 2 { // the order does not matter
			if main, fast := Suggest(preset, models); main != want[0] || fast != want[1] {
				t.Errorf("%s: %q, %q, want %q", preset, main, fast, want)
			}
			slices.Reverse(models)
		}
	}
	for _, p := range Presets() {
		if main, fast := Suggest(p, []string{"unknown"}); main != "" || fast != "" {
			t.Errorf("%s: %q, %q for an unknown list", p, main, fast)
		}
	}
	if main, fast := Suggest(PresetCustom, []string{"claude-sonnet-5"}); main != "" || fast != "" {
		t.Errorf("custom: %q, %q", main, fast)
	}
}

// afterSource drops the first line, which says where the list is from.
func afterSource(b []byte) string {
	_, list, _ := strings.Cut(string(b), "\n")
	return list
}

func TestSuggestVersions(t *testing.T) {
	for _, c := range []struct {
		models string
		want   string
	}{
		{"claude-sonnet-4-20250514 claude-sonnet-4-6", "claude-sonnet-4-6"},
		{"claude-sonnet-4-5-20250929 claude-sonnet-4-5", "claude-sonnet-4-5"},
		{"claude-sonnet-9 claude-sonnet-10", "claude-sonnet-10"},
		{"claude-sonnet-5-6-preview claude-sonnet-5", "claude-sonnet-5"},
		{"claude-sonnet-latest", ""},
	} {
		if got, _ := Suggest("anthropic", strings.Fields(c.models)); got != c.want {
			t.Errorf("%s: %q, want %q", c.models, got, c.want)
		}
	}
}
