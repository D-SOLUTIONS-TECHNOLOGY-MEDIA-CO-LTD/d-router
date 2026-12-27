package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

const applications = "/Applications"

var errMove = errors.New("D-Router could not be moved to the Applications folder")

// bundleOf returns the .app that has this executable, or "" if there is none.
func bundleOf(executable string) string {
	bundle, _, ok := strings.Cut(executable, ".app/Contents/MacOS/")
	if !ok {
		return ""
	}
	return bundle + ".app"
}

// inPlace reports whether the app is where it can stay. A disk image goes away, and so
// does the hidden copy that macOS runs an app from which was opened in one.
func inPlace(executable string) bool {
	bundle := bundleOf(executable)
	return bundle == "" || !strings.Contains(bundle, "/AppTranslocation/") && !strings.HasPrefix(bundle, "/Volumes/")
}

// copyBundle copies an app with its signature. The copy is not quarantined: the user has
// already allowed this app, and macOS would run the copy from a hidden place again.
var copyBundle = func(from, to string) error {
	if out, err := exec.Command("/usr/bin/ditto", from, to).CombinedOutput(); err != nil {
		return fmt.Errorf("ditto: %w: %s", err, out)
	}
	if out, err := exec.Command("/usr/bin/xattr", "-dr", "com.apple.quarantine", to).CombinedOutput(); err != nil {
		return fmt.Errorf("xattr: %w: %s", err, out)
	}
	return nil
}

// moveToApplications copies bundle to dest. An older version there is replaced only once
// the copy is complete.
func moveToApplications(bundle, dest string) (err error) {
	defer func() {
		if err != nil {
			err = fmt.Errorf("%w: %w", errMove, err)
		}
	}()
	temp, err := os.MkdirTemp(filepath.Dir(dest), ".d-router-*")
	if err != nil {
		return err
	}
	fresh, old := filepath.Join(temp, "new.app"), filepath.Join(temp, "old.app")
	if err := copyBundle(bundle, fresh); err != nil {
		os.RemoveAll(temp)
		return err
	}
	replaced := true
	if err := os.Rename(dest, old); errors.Is(err, os.ErrNotExist) {
		replaced = false
	} else if err != nil {
		os.RemoveAll(temp)
		return err
	}
	if err := os.Rename(fresh, dest); err != nil {
		if replaced {
			if back := os.Rename(old, dest); back != nil {
				return fmt.Errorf("%w; the older version is now %s", err, old) // so temp stays
			}
		}
		os.RemoveAll(temp)
		return err
	}
	os.RemoveAll(temp)
	return nil
}

// openAfterExit opens an app as soon as this process has ended: two of them do not run
// at the same time.
func openAfterExit(bundle string) error {
	const script = `while kill -0 "$1" 2>/dev/null; do sleep 0.2; done; exec /usr/bin/open "$2"`
	return exec.Command("/bin/sh", "-c", script, "sh", strconv.Itoa(os.Getpid()), bundle).Start()
}
