package toolconfig

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

// errChanged means that someone else wrote the file while we were at it.
var errChanged = errors.New("the configuration file keeps changing, try again")

// content is a file as it was read. A missing file has no data.
type content struct {
	exists bool
	data   []byte
}

// open follows the links at path and reads what is there. target is the real file.
func open(path string) (target string, c content, err error) {
	if target, err = resolve(path); err != nil {
		return "", c, err
	}
	c, err = readContent(target)
	return target, c, err
}

func readContent(target string) (content, error) {
	fi, err := os.Lstat(target)
	if errors.Is(err, fs.ErrNotExist) {
		return content{data: []byte{}}, nil
	}
	if err != nil {
		return content{}, err
	}
	if !fi.Mode().IsRegular() {
		return content{}, fmt.Errorf("%s is not a regular file", target)
	}
	data, err := os.ReadFile(target)
	return content{exists: true, data: data}, err
}

// resolve follows a chain of links. Unlike filepath.EvalSymlinks it accepts that
// the last target does not exist.
func resolve(path string) (string, error) {
	for range 40 {
		// The directory comes first: ".." in a link counts from the real one.
		// Split keeps "..", which Dir would remove.
		dir, base := filepath.Split(path)
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			path = filepath.Join(real, base)
		}
		fi, err := os.Lstat(path)
		if errors.Is(err, fs.ErrNotExist) || err == nil && fi.Mode()&fs.ModeSymlink == 0 {
			return filepath.Clean(path), nil
		}
		if err != nil {
			return "", err
		}
		link, err := os.Readlink(path)
		if err != nil {
			return "", err
		}
		if !filepath.IsAbs(link) {
			link = filepath.Dir(path) + string(filepath.Separator) + link
		}
		path = link
	}
	return "", fmt.Errorf("too many links at %s", path)
}

func unchanged(target string, was content) error {
	now, err := readContent(target)
	if err != nil {
		return err
	}
	if now.exists != was.exists || !bytes.Equal(now.data, was.data) {
		return errChanged
	}
	return nil
}

// replaceFile writes a new file next to target and renames it, so that readers see
// the old or the new content. Mode and owner stay if possible; a new file has mode 0600. If was
// is given and target is not like that any more, it fails with errChanged. After
// any error target is as it was.
func replaceFile(target string, data []byte, was *content, before func(string)) error {
	dir := filepath.Dir(target)
	made := missingDirs(dir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	for _, d := range made {
		syncDir(filepath.Dir(d))
	}
	f, err := os.CreateTemp(dir, ".drouter-*") // created with mode 0600
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // no-op after a successful rename
	defer f.Close()           // no-op after a successful close
	if _, err := f.Write(data); err != nil {
		return err
	}
	if fi, err := os.Lstat(target); err == nil {
		mode := fi.Mode().Perm()
		if !keepGroup(f, fi) {
			mode = commonMode(mode)
		}
		if err := f.Chmod(mode); err != nil {
			return err
		}
	}
	if err := errors.Join(f.Sync(), f.Close()); err != nil {
		return err
	}
	if before != nil {
		before(target)
	}
	if was != nil {
		if err := unchanged(target, *was); err != nil {
			return err
		}
	}
	if err := os.Rename(f.Name(), target); err != nil {
		return err
	}
	syncDir(dir)
	return nil
}

// commonMode is the mode for a file that got another group: neither that group nor
// everybody else gets more than both the old group and everybody else had.
func commonMode(mode fs.FileMode) fs.FileMode {
	both := mode >> 3 & mode & 0o7
	return mode&0o700 | both<<3 | both
}

var tempName = regexp.MustCompile(`^\.drouter-\d+$`) // as replaceFile makes them

// removeStale deletes temporary files that a crash left in dir.
func removeStale(dir string) {
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if !tempName.MatchString(e.Name()) || !e.Type().IsRegular() {
			continue
		}
		if fi, err := e.Info(); err == nil && time.Since(fi.ModTime()) > time.Minute {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

// syncDir makes a rename durable. Not every file system can, and the rename has
// already happened, so errors do not count.
func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		d.Close()
	}
}

func isDir(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}

// missingDirs lists dir and its parents that do not exist, the innermost first.
func missingDirs(dir string) []string {
	var missing []string
	for {
		if _, err := os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
			return missing
		}
		missing = append(missing, dir)
		dir = filepath.Dir(dir)
	}
}

// removeDirs removes directories that are empty, the innermost first.
func removeDirs(dirs []string) {
	for _, dir := range dirs {
		if fi, err := os.Lstat(dir); err == nil && fi.IsDir() {
			_ = os.Remove(dir) // fails if something is in it
		}
	}
}
