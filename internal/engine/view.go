package engine

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"drouter/internal/config"
	"drouter/internal/store"
)

// Totals sums up requests.
type Totals struct{ Requests, Tokens, Switched int }

// today counts from midnight, local time.
func today(s *store.Store) (t Totals, err error) {
	now := time.Now()
	usage, err := s.UsageSince(time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()))
	for _, u := range usage {
		t.Requests++
		t.Tokens += u.InTokens + u.OutTokens
		if u.Switched {
			t.Switched++
		}
	}
	return t, err
}

// View is what the database of a data directory says.
type View struct {
	Settings config.Settings
	Today    Totals
}

// Read returns the saved state without opening an engine, so it also works while
// another process has one open. A directory without a database gives the defaults
// and is not created.
func Read(dataDir string) (View, error) {
	path := filepath.Join(dataDir, databaseName)
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return View{Settings: config.Default()}, nil
	} else if err != nil {
		return View{}, err
	}
	db, err := store.Open(path)
	if err != nil {
		return View{}, err
	}
	defer db.Close()
	var v View
	if v.Settings, err = db.Load(); err != nil {
		return View{}, err
	}
	v.Today, err = today(db)
	return v, err
}
