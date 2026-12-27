package store

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"drouter/internal/config"
)

func open(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestStoreRoundTrip(t *testing.T) {
	// Characters that are special in SQLite URIs must not change the file path.
	path := filepath.Join(t.TempDir(), "a b?c#d%e", "drouter.db")
	s := open(t, path)

	got, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, config.Default()) {
		t.Fatalf("fresh Load = %+v", got)
	}

	ref := config.ModelRef{Provider: "openrouter", Model: "openai/gpt-x"}
	want := config.Settings{
		Port:      21000,
		Providers: []config.Provider{{ID: "openrouter", Preset: "openrouter", BaseURL: "https://example.test/v1"}},
		Main:      []config.ModelRef{ref},
		Fast:      []config.ModelRef{ref},
		Extra:     []config.ModelRef{ref},
	}
	if err := s.Save(config.Default()); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(want); err != nil {
		t.Fatal(err)
	}

	at := time.Date(2026, 1, 2, 3, 4, 5, 6_000_000, time.UTC)
	usage := Usage{At: at, Provider: "openrouter", Model: "openai/gpt-x", Tool: "codex",
		InTokens: 11, OutTokens: 22, Status: 200, DurationMS: 333, Switched: true}
	if err := s.AddUsage(usage); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("database not at requested path: %v", err)
	}

	s = open(t, path)
	got, err = s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Load = %+v, want %+v", got, want)
	}
	list, err := s.UsageSince(time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || !list[0].At.Equal(at) {
		t.Fatalf("usage = %+v", list)
	}
	list[0].At = at
	if list[0] != usage {
		t.Fatalf("usage = %+v, want %+v", list[0], usage)
	}
}

func TestPrune(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "drouter.db"))
	base := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	for _, h := range []int{2, 0, 1} {
		if err := s.AddUsage(Usage{At: base.Add(time.Duration(h) * time.Hour), InTokens: h}); err != nil {
			t.Fatal(err)
		}
	}
	tokens := func(since time.Time) []int {
		list, err := s.UsageSince(since)
		if err != nil {
			t.Fatal(err)
		}
		var out []int
		for _, u := range list {
			out = append(out, u.InTokens)
		}
		return out
	}
	// Since is inclusive and results are oldest first.
	if got := tokens(base.Add(time.Hour)); !reflect.DeepEqual(got, []int{1, 2}) {
		t.Fatalf("UsageSince = %v", got)
	}
	// Prune removes only rows strictly before the cutoff.
	if err := s.Prune(base.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got := tokens(time.Time{}); !reflect.DeepEqual(got, []int{1, 2}) {
		t.Fatalf("after Prune = %v", got)
	}
}

func TestOpenFilePermissions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	path := filepath.Join(dir, "drouter.db")
	s := open(t, path)
	if err := s.Save(config.Default()); err != nil {
		t.Fatal(err)
	}
	check := func(p string, want os.FileMode) {
		t.Helper()
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("%s: mode %o, want %o", filepath.Base(p), got, want)
		}
	}
	check(dir, 0o700)
	check(path, 0o600)
	check(path+"-wal", 0o600)
	check(path+"-shm", 0o600)

	// A database left world-readable is tightened on the next open.
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	open(t, path)
	check(path, 0o600)
}
