package engine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// ErrInUse reports that another process has the data directory open for writing.
var ErrInUse = errors.New("D-Router is already running with this data directory")

const lockName = "drouter.lock"

// lockDir makes this process the only writer of dir until the file is closed. The
// operating system releases the lock when the process ends, however that happens, so
// the file itself means nothing and stays.
func lockDir(dir string) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(dir, lockName), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	taken, err := tryLock(f)
	if err == nil && taken {
		return f, nil
	}
	f.Close()
	if err != nil {
		return nil, fmt.Errorf("lock the data directory: %w", err)
	}
	return nil, ErrInUse
}
