package toolconfig

import (
	"slices"
	"testing"
)

func TestNotes(t *testing.T) {
	const own = "model_provider = \"own\"\n"
	for _, c := range []struct {
		name, id, file, before string
		edit                   [2]string // while connected
		during, after          []Note
	}{
		{name: "plain", id: "codex", file: ".codex/config.toml", before: own},
		{name: "no file", id: "codex"},
		{name: "key added", id: "codex", file: ".codex/config.toml", before: own,
			edit:  [2]string{`wire_api = "responses"`, "wire_api = \"responses\"\nenv_key = \"MINE\""},
			after: []Note{NoteAddressLeft}},
		{name: "profile", id: "codex", file: ".codex/config.toml", before: "profile = \"p\"\n[profiles.p]\nsandbox_mode = \"read-only\"\n",
			during: []Note{NoteProfile}, after: []Note{NoteProfile}},
		{name: "profile with model", id: "codex", file: ".codex/config.toml", before: "profile = \"p\"\n[profiles.p]\nmodel = \"m\"\n",
			after: []Note{NoteProfile}},
		{name: "user's gateway", id: "claude-code", file: ".claude/settings.json",
			before: `{"env": {"ANTHROPIC_BASE_URL": "http://127.0.0.1:4000", "ANTHROPIC_AUTH_TOKEN": "mine"}}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			if c.file != "" {
				e.write(c.file, c.before)
			}
			e.connect(c.id)
			if c.edit[0] != "" {
				e.edit(c.file, c.edit[0], c.edit[1])
			}
			if got := e.m.Notes(c.id); !slices.Equal(got, c.during) {
				t.Errorf("connected: %v, want %v", got, c.during)
			}
			e.m.Disconnect(c.id) // what it reports is tested elsewhere
			if got := e.m.Notes(c.id); !slices.Equal(got, c.after) {
				t.Errorf("disconnected: %v, want %v", got, c.after)
			}
		})
	}
	if e := newEnv(t); e.m.Notes("other") != nil {
		t.Error("notes on an unknown tool")
	}
}
