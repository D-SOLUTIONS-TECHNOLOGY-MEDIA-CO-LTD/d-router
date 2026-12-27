package provider

import (
	"slices"
	"strconv"
	"strings"
)

// lines are the product lines to suggest, the best first. A * stands for a version.
// The main line is the balanced one of a company, not the dearest: beginners pay by
// use.
var lines = map[string]struct{ main, fast []string }{
	"anthropic": {[]string{"claude-sonnet-*"}, []string{"claude-haiku-*"}},
	"openai":    {[]string{"gpt-*-sol", "gpt-*"}, []string{"gpt-*-luna", "gpt-*-mini"}},
	"gemini": {
		[]string{"gemini-*-neon", "gemini-*-flash", "gemini-*-pro"},
		[]string{"gemini-*-flash-lite", "gemini-*-flash"},
	},
	"openrouter": {[]string{"anthropic/claude-sonnet-*"}, []string{"anthropic/claude-haiku-*"}},
	"deepseek": {
		[]string{"deepseek-flash", "deepseek-v*-flash", "deepseek-chat"},
		[]string{"deepseek-flash", "deepseek-v*-flash", "deepseek-chat"},
	},
}

// Suggest picks models for a beginner from the list of a provider. A result is empty
// if the list has nothing that is known to fit.
func Suggest(preset string, models []string) (main, fast string) {
	l := lines[preset]
	return newest(l.main, models), newest(l.fast, models)
}

// newest returns the latest version of the first line that has any.
func newest(patterns, models []string) string {
	for _, p := range patterns {
		before, after, versioned := strings.Cut(p, "*")
		if !versioned {
			if slices.Contains(models, p) {
				return p
			}
			continue
		}
		var best string
		var highest []int
		for _, m := range models {
			rest, ok := strings.CutPrefix(m, before)
			if !ok {
				continue
			}
			text, ok := strings.CutSuffix(rest, after)
			if !ok {
				continue
			}
			v := parseVersion(text)
			if v == nil {
				continue
			}
			// The shorter name of the same version has no date in it.
			if c := slices.Compare(v, highest); best == "" || c > 0 || c == 0 && len(m) < len(best) {
				best, highest = m, v
			}
		}
		if best != "" {
			return best
		}
	}
	return ""
}

// parseVersion reads numbers like 5-6 or 4.1, up to a date. It returns nil for
// anything else, so names with words like "preview" or ":free" are left out.
func parseVersion(s string) (v []int) {
	dated := false
	for _, part := range strings.FieldsFunc(s, func(r rune) bool { return r == '.' || r == '-' }) {
		n, err := strconv.Atoi(part)
		if err != nil {
			return nil
		}
		if dated = dated || n >= 1000; !dated {
			v = append(v, n)
		}
	}
	return v
}
