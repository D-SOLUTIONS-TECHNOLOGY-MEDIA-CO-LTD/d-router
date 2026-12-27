//go:build unix

package toolconfig

import (
	"io/fs"
	"os"
	"syscall"
)

// keepOwner gives f the owner of an existing file. It only works for root, or for
// a group of the user, and is best effort.
func keepOwner(f *os.File, old fs.FileInfo) {
	if st, ok := old.Sys().(*syscall.Stat_t); ok {
		_ = f.Chown(int(st.Uid), int(st.Gid))
	}
}
