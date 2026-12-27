package engine

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// Read must not take away the locks that an open engine of the same process holds on
// the database.
func TestReadKeepsLocks(t *testing.T) {
	f := newFixture(t)
	path := filepath.Join(f.dir, databaseName)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	inode := fmt.Sprintf(":%d ", info.Sys().(*syscall.Stat_t).Ino)
	locks := func() (n int) {
		b, err := os.ReadFile("/proc/locks")
		if err != nil {
			t.Skip(err)
		}
		for line := range strings.Lines(string(b)) {
			if strings.Contains(line, "POSIX") && strings.Contains(line, inode) {
				n++
			}
		}
		return n
	}
	before := locks()
	if before == 0 {
		t.Skip("the locks of SQLite are not visible here")
	}
	if _, err := Read(f.dir); err != nil {
		t.Fatal(err)
	}
	if after := locks(); after != before {
		t.Errorf("%d locks, %d before", after, before)
	}
}
