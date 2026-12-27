package toolconfig

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Checked on 2026-12-27 with Claude Code 2.1.358 and its documentation
// (code.claude.com/docs/en: env-vars, model-config, authentication), and with
// OpenCode 1.19.6 (npm opencode-ai) and 2.6.7 (npm @opencode/cli).
func jsonTools() []tool {
	return []tool{
		{
			id: "claude-code", name: "Claude Code", binary: "claude",
			binPaths: []string{".local/bin", ".claude/local", ".bun/bin", ".npm-global/bin"},
			file:     func(m *Manager) string { return filepath.Join(m.home, ".claude", "settings.json") },
			parse:    parseJSON, accepts: standardJSON, decode: decodeJSON,
			settings: claudeSettings, baseURL: []string{"env", "ANTHROPIC_BASE_URL"},
		},
		{
			id: "opencode", name: "OpenCode", binary: "opencode",
			binPaths: []string{".opencode/bin", ".local/bin", ".bun/bin", ".npm-global/bin"},
			file:     openCodeFile,
			parse:    parseJSON, decode: decodeJSON,
			settings: openCodeSettings, baseURL: []string{"provider", "d-router", "options", "baseURL"},
		},
	}
}

func claudeSettings(e Endpoint) []setting {
	env := func(name string) []string { return []string{"env", name} }
	all := []setting{
		// Address and token always go together: with the address alone the tool
		// would send its own login to us.
		{path: env("ANTHROPIC_BASE_URL"), raw: jsonRaw(fmt.Sprintf("http://127.0.0.1:%d", e.Port))},
		{path: env("ANTHROPIC_AUTH_TOKEN"), raw: jsonRaw(e.Key), secret: true, bound: true},
		{path: env("ANTHROPIC_DEFAULT_OPUS_MODEL"), raw: jsonRaw("main")},
		{path: env("ANTHROPIC_DEFAULT_SONNET_MODEL"), raw: jsonRaw("main")},
		{path: env("ANTHROPIC_DEFAULT_FABLE_MODEL"), raw: jsonRaw("main")},
		{path: env("ANTHROPIC_DEFAULT_HAIKU_MODEL"), raw: jsonRaw("fast")},
		{path: env("ANTHROPIC_API_KEY"), bound: true, when: switchedOn},
		// Both go out with every request, for example to a gateway that wants them. The
		// key of the helper comes as x-api-key, beside our token.
		{path: env("ANTHROPIC_CUSTOM_HEADERS"), bound: true, when: notBlank},
		{path: []string{"apiKeyHelper"}, bound: true, when: notBlank},
	}
	// Another provider goes before ANTHROPIC_BASE_URL.
	for _, name := range []string{"BEDROCK", "VERTEX", "FOUNDRY", "MANTLE", "ANTHROPIC_AWS", "ANTHROPIC_GOOGLE_CLOUD"} {
		all = append(all, setting{path: env("CLAUDE_CODE_USE_" + name), bound: true, when: switchedOn})
	}
	// We do not know full model IDs. The aliases lead to the models above.
	for _, name := range []string{
		"ANTHROPIC_MODEL", "ANTHROPIC_DEFAULT_MODEL", "ANTHROPIC_SMALL_FAST_MODEL",
		"CLAUDE_CODE_SUBAGENT_MODEL", "CLAUDE_CODE_AUTO_MODE_MODEL", "CLAUDE_CODE_WEB_SEARCH_MODEL",
	} {
		all = append(all, setting{path: env(name), when: fixedModel})
	}
	return append(all,
		setting{path: []string{"model"}, when: fixedModel},
		// A list without our names makes the tool ignore the variables above.
		setting{path: []string{"availableModels"}, raw: `["main", "fast"]`, when: present},
	)
}

// standardJSON reports whether a file that parseJSON can read has no comments and no
// trailing commas. An empty file is fine, we write a new one.
func standardJSON(b []byte) bool {
	b = bytes.TrimPrefix(b, []byte(utf8BOM))
	return len(bytes.Trim(b, blanks)) == 0 || json.Valid(b)
}

func present(string) bool { return true }

// switchedOn accepts values the tool takes as set. An empty one stays, it may be
// there to cancel a variable of the shell.
func switchedOn(raw string) bool {
	switch strings.ToLower(strings.Trim(raw, `"`)) {
	case "", "0", "false", "no", "off", "null":
		return false
	}
	return true
}

func notBlank(raw string) bool {
	v, _ := decodeJSON(raw)
	s, ok := v.(string)
	return v != nil && (!ok || strings.TrimSpace(s) != "")
}

var modelAlias = regexp.MustCompile(`^(?i:default|best|fable|opus|sonnet|haiku|opusplan|inherit|main|fast)(\[1m\])?$`)

func fixedModel(raw string) bool {
	v, _ := decodeJSON(raw)
	s, _ := v.(string)
	return s != "" && !modelAlias.MatchString(s)
}

// openCodeFile returns opencode.jsonc if it exists: OpenCode reads both files, and
// the values of this one win.
func openCodeFile(m *Manager) string {
	dir := m.getenv("XDG_CONFIG_HOME")
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(m.home, ".config")
	}
	dir = filepath.Join(dir, "opencode")
	if _, err := os.Lstat(filepath.Join(dir, "opencode.jsonc")); err == nil {
		return filepath.Join(dir, "opencode.jsonc")
	}
	return filepath.Join(dir, "opencode.json")
}

// openCodeSettings uses "provider" with "npm". Version 1 knows only this form, and
// version 2 still reads it.
func openCodeSettings(e Endpoint) []setting {
	at := func(path ...string) []string { return slices.Concat([]string{"provider", "d-router"}, path) }
	return []setting{
		{path: at("name"), raw: jsonRaw("D-Router")},
		{path: at("npm"), raw: jsonRaw("@ai-sdk/openai-compatible")},
		{path: at("options", "baseURL"), raw: jsonRaw(fmt.Sprintf("http://127.0.0.1:%d/v1", e.Port))},
		{path: at("options", "apiKey"), raw: jsonRaw(e.Key), secret: true, bound: true},
		{path: at("models", "main", "name"), raw: jsonRaw("main")},
		{path: at("models", "fast", "name"), raw: jsonRaw("fast")},
		{path: []string{"model"}, raw: jsonRaw("d-router/main")},
		{path: []string{"small_model"}, raw: jsonRaw("d-router/fast")},
		// The form of version 2 goes before the one above.
		{path: []string{"providers", "d-router"}, bound: true, when: present},
		// A list without us switches our provider off.
		{path: []string{"enabled_providers"}, raw: `["d-router"]`, when: present},
	}
}

func jsonRaw(s string) string {
	b, _ := json.Marshal(s) // a string cannot fail
	return string(b)
}
