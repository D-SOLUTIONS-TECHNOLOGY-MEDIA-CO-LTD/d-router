package toolconfig

import (
	"fmt"
	"path/filepath"
	"slices"
)

// codexTool was checked on 2026-12-27 with Codex CLI 0.180.0 and its source
// (github.com/openai/codex at 514843143e3d, below codex-rs).
//
// Codex keeps the address and the credentials of a provider together in one table, and
// model_provider only names the table. So the address that credentials are bound to is
// the base_url of our own table. The provider the user had is in another table, which
// we never touch, and its name can always go back to model_provider.
//
// auth.json, the login of the user, is not read or written. A token in the table goes
// before it (model-provider/src/auth.rs).
func codexTool() tool {
	return tool{
		id: "codex", name: "Codex CLI", binary: "codex",
		binPaths: []string{".local/bin", ".bun/bin", ".npm-global/bin"},
		file:     codexFile,
		parse:    parseTOML, decode: decodeTOML,
		settings: codexSettings,
		baseURL:  codexProvider("base_url"), selector: []string{"model_provider"},
		// A provider without base_url is api.openai.com (model-provider-info/src/lib.rs).
		keepAddress: true,
		reverse:     true,
	}
}

func codexProvider(key string) []string { return []string{"model_providers", "d-router", key} }

// codexFile returns the user configuration. Codex wants CODEX_HOME to be an existing
// directory and does not start otherwise.
func codexFile(m *Manager) string {
	dir := m.getenv("CODEX_HOME")
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(m.home, ".codex")
	}
	return filepath.Join(dir, "config.toml")
}

func codexSettings(e Endpoint) []setting {
	all := []setting{
		{path: []string{"model"}, raw: tomlRaw("main")},
		{path: []string{"model_provider"}, raw: tomlRaw("d-router")},
		// Codex does not know our models and would take 272000 for them. Compaction comes
		// at 90 % of this (protocol/src/openai_models.rs), early enough for most models.
		{path: []string{"model_context_window"}, raw: "128000", optional: true},
		// Codex does not start if a provider has no name.
		{path: codexProvider("name"), raw: tomlRaw("D-Router"), needed: true},
		{path: codexProvider("base_url"), raw: tomlRaw(fmt.Sprintf("http://127.0.0.1:%d/v1", e.Port))},
		{path: codexProvider("wire_api"), raw: tomlRaw("responses")},
		{path: codexProvider("experimental_bearer_token"), raw: tomlRaw(e.Key), secret: true, bound: true},
	}
	// Other keys of a provider table that go before our token, exclude it, or send it or
	// other credentials somewhere.
	for _, key := range []string{
		"env_key", "auth", "gateway_oauth", "aws", "requires_openai_auth", "model_catalog_url", "usage_url",
	} {
		all = append(all, setting{path: codexProvider(key), bound: true, when: notFalse})
	}
	for _, key := range []string{"http_headers", "env_http_headers", "query_params"} {
		all = append(all, setting{path: codexProvider(key), bound: true, when: notEmpty})
	}
	// Transports and endpoints that we do not have.
	for _, key := range []string{"supports_websockets", "supports_standalone_web_search", "capabilities"} {
		all = append(all, setting{path: codexProvider(key), when: notFalse})
	}
	return append(all,
		// Older versions let a profile go before the root keys, newer ones do not start
		// with this key (core/src/config/mod.rs, validate_client_config).
		setting{path: []string{"profile"}, whenIn: selectsModel},
		// Without these the model of the session is used, which we know.
		setting{path: []string{"review_model"}, when: unknownToUs},
		setting{path: []string{"agents", "default_subagent_model"}, when: unknownToUs},
	)
}

func notFalse(raw string) bool { return raw != "false" }

func notEmpty(raw string) bool {
	v, _ := decodeTOML(raw)
	m, ok := v.(map[string]any)
	return !ok || len(m) > 0
}

func unknownToUs(raw string) bool {
	v, _ := decodeTOML(raw)
	return v != "main" && v != "fast"
}

// selectsModel reports whether the profile named raw sets a model or a provider.
func selectsModel(doc document, raw string) bool {
	v, _ := decodeTOML(raw)
	name, _ := v.(string)
	return slices.ContainsFunc([]string{"model", "model_provider"}, func(key string) bool {
		v, err := doc.Get([]string{"profiles", name, key})
		return err == nil && v != nil
	})
}
