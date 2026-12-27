//go:build unix

package toolconfig

import (
	"io/fs"
	"os"
	"syscall"
)

var chown = (*os.File).Chown // replaced in tests

// keepGroup gives f the owner and the group of an existing file, as far as the
// system allows. It reports whether the group is the same.
func keepGroup(f *os.File, old fs.FileInfo) bool {
	was, ok := old.Sys().(*syscall.Stat_t)
	if !ok {
		return false
	}
	if chown(f, int(was.Uid), int(was.Gid)) == nil {
		return true
	}
	if chown(f, -1, int(was.Gid)) == nil {
		return true
	}
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	now, ok := fi.Sys().(*syscall.Stat_t)
	return ok && now.Gid == was.Gid
}
