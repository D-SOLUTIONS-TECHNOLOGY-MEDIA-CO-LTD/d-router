package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestInPlace(t *testing.T) {
	for path, want := range map[string]bool{
		"/Applications/D-Router.app/Contents/MacOS/D-Router":                                   true,
		"/Users/an/Applications/D-Router.app/Contents/MacOS/D-Router":                          true,
		"/Applications/Tools/D-Router.app/Contents/MacOS/D-Router":                             true,
		"/Users/an/src/d-router/desktop/desktop":                                               true,
		"/Volumes/Work/d-router/desktop/desktop":                                               true, // no bundle: development
		"/Volumes/D-Router/D-Router.app/Contents/MacOS/D-Router":                               false,
		"/private/var/folders/x/T/AppTranslocation/1-2/d/D-Router.app/Contents/MacOS/D-Router": false,
	} {
		if got := inPlace(path); got != want {
			t.Errorf("%s: %v", path, got)
		}
	}
}

// bundles makes an app to move and a place for it, and copies without macOS.
func bundles(t *testing.T) (bundle, dest string) {
	t.Helper()
	old := copyBundle
	t.Cleanup(func() { copyBundle = old })
	copyBundle = func(from, to string) error { return os.CopyFS(to, os.DirFS(from)) }
	bundle, dest = filepath.Join(t.TempDir(), "D-Router.app"), filepath.Join(t.TempDir(), "D-Router.app")
	write(t, bundle, "new")
	return bundle, dest
}

func write(t *testing.T, bundle, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(bundle, "Contents"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundle, "Contents", "file"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func wantOnly(t *testing.T, dest, content string) {
	t.Helper()
	if b, _ := os.ReadFile(filepath.Join(dest, "Contents", "file")); string(b) != content {
		t.Errorf("the app is %q, want %q", b, content)
	}
	if all, _ := os.ReadDir(filepath.Dir(dest)); len(all) != 1 {
		t.Errorf("left behind: %v", all)
	}
}

func TestMoveToApplications(t *testing.T) {
	bundle, dest := bundles(t)
	if err := moveToApplications(bundle, dest); err != nil {
		t.Fatal(err)
	}
	wantOnly(t, dest, "new")
}

func TestMoveReplacesAnOlderVersion(t *testing.T) {
	bundle, dest := bundles(t)
	write(t, dest, "old")
	write(t, filepath.Join(dest, "OnlyInOld"), "x")
	if err := moveToApplications(bundle, dest); err != nil {
		t.Fatal(err)
	}
	wantOnly(t, dest, "new")
	if _, err := os.Stat(filepath.Join(dest, "OnlyInOld")); err == nil {
		t.Error("the versions are mixed")
	}
}

func TestMoveFailureKeepsTheOlderVersion(t *testing.T) {
	bundle, dest := bundles(t)
	write(t, dest, "old")
	copyBundle = func(from, to string) error {
		write(t, to, "half")
		return errors.New("disk full")
	}
	if err := moveToApplications(bundle, dest); problemOf(err).Code != "move_failed" {
		t.Errorf("%v", err)
	}
	wantOnly(t, dest, "old")
}
