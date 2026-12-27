//go:build server

package main

import (
	"errors"
	"os"
	"path/filepath"

	"drouter/internal/secrets"
)

const inBrowser = true

// storage is for tests in a browser: the keys are in a file without encryption.
func storage() (string, secrets.Store, error) {
	dir := os.Getenv("DROUTER_TEST_DIR")
	if !filepath.IsAbs(dir) {
		return "", nil, errors.New("DROUTER_TEST_DIR has to be an absolute path")
	}
	return dir, secrets.NewDevFile(filepath.Join(dir, "dev-secrets.json")), nil
}
