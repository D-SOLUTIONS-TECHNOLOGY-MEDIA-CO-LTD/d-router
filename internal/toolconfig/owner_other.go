//go:build !unix

package toolconfig

import (
	"io/fs"
	"os"
)

func keepOwner(*os.File, fs.FileInfo) {}
