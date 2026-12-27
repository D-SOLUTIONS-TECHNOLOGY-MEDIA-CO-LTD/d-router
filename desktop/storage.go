//go:build !server

package main

import (
	"os"
	"path/filepath"

	"drouter/internal/secrets"
)

// inBrowser: the interface runs in a browser, without a window or a menu bar.
const inBrowser = false

// storage returns the data directory and the keychain, the same as those of the
// command line.
func storage() (string, secrets.Store, error) {
	dir, err := os.UserConfigDir()
	return filepath.Join(dir, appName), secrets.NewKeyring(appName), err
}
