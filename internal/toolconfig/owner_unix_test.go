//go:build unix

package toolconfig

import (
	"errors"
	"io/fs"
	"os"
	"testing"
)

func TestCommonMode(t *testing.T) {
	for mode, want := range map[fs.FileMode]fs.FileMode{0o644: 0o644, 0o640: 0o600, 0o604: 0o600, 0o664: 0o644, 0o600: 0o600, 0o755: 0o755} {
		if got := commonMode(mode); got != want {
			t.Errorf("%v: got %v, want %v", mode, got, want)
		}
	}
}

func TestGroupCannotBeKept(t *testing.T) {
	defer func(f func(*os.File, int, int) error) { chown = f }(chown)
	chown = func(*os.File, int, int) error { return errors.New("not permitted") }
	e := newEnv(t)
	p := e.write(claudeFile, "{}")
	e.ok(os.Chmod(p, 0o640))
	e.connect("claude-code")
	if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != 0o640 {
		t.Errorf("same group: %v, %v", fi.Mode(), err)
	}
	if os.Getuid() != 0 {
		t.Skip("another group needs root")
	}
	e.ok(os.Chown(p, 0, 12345))
	e.disconnect("claude-code")
	if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("other group: %v, %v", fi.Mode(), err)
	}
}
