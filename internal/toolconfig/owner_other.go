//go:build !unix

package toolconfig

import (
	"io/fs"
	"os"
)

// keepGroup has nothing to do: a mode has no group here.
func keepGroup(*os.File, fs.FileInfo) bool { return true }
