// Package store keeps settings and usage history in SQLite. It never holds
// API keys, prompts or replies.
package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite" // database/sql driver

	"drouter/internal/config"
)

const schema = `
CREATE TABLE IF NOT EXISTS settings (
	id   INTEGER PRIMARY KEY CHECK (id = 1),
	data TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS usage (
	at          INTEGER NOT NULL, -- Unix milliseconds
	provider    TEXT    NOT NULL,
	model       TEXT    NOT NULL,
	tool        TEXT    NOT NULL,
	in_tokens   INTEGER NOT NULL,
	out_tokens  INTEGER NOT NULL,
	status      INTEGER NOT NULL,
	duration_ms INTEGER NOT NULL,
	switched    INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS usage_at ON usage (at);
`

// Usage is the record of one request.
type Usage struct {
	At                                      time.Time
	Provider, Model, Tool                   string
	InTokens, OutTokens, Status, DurationMS int
	Switched                                bool // another model was used after a failure
}

// Store is an open database.
type Store struct{ db *sql.DB }

// Open opens or creates the database at path, readable by the owner only. A process must
// not call it for a database it has open already: on Unix, closing any file handle of the
// database, as restrict does, drops the locks that SQLite holds in the same process.
func Open(path string) (*Store, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	if err := restrict(path); err != nil {
		return nil, err
	}

	db, err := connect(path, "_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("open database %s: %w", path, err)
	}
	// SQLite gives new -wal and -shm files the mode of the database; this
	// also tightens ones left over from before.
	for _, p := range []string{path + "-wal", path + "-shm"} {
		if err := os.Chmod(p, 0o600); err != nil && !errors.Is(err, fs.ErrNotExist) {
			db.Close()
			return nil, err
		}
	}
	return &Store{db}, nil
}

// OpenRead opens an existing database for reading, also while it is open elsewhere in
// this process. If there is none, or nothing is in it yet, the error is fs.ErrNotExist.
func OpenRead(path string) (*Store, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	// Not mode=ro, which cannot read a WAL database whose -shm file is gone.
	db, err := connect(path, "mode=rw&_pragma=busy_timeout(5000)&_pragma=query_only(1)")
	if err != nil {
		return nil, err
	}
	var tables int
	err = db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name IN ('settings', 'usage')`).Scan(&tables)
	if err == nil && tables < 2 {
		err = fs.ErrNotExist
	}
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("open database %s: %w", path, err)
	}
	return &Store{db}, nil
}

func connect(path, query string) (*sql.DB, error) {
	dsn := url.URL{Scheme: "file", Path: filepath.ToSlash(path), RawQuery: query}
	if filepath.VolumeName(path) != "" { // Windows: file:///C:/...
		dsn.Path = "/" + dsn.Path
	}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // serialises writers
	return db, nil
}

// restrict creates path if needed and sets its mode to 0600.
func restrict(path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// Load returns the saved settings, or config.Default() if none were saved.
func (s *Store) Load() (config.Settings, error) {
	var data string
	err := s.db.QueryRow(`SELECT data FROM settings WHERE id = 1`).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return config.Default(), nil
	}
	if err != nil {
		return config.Settings{}, err
	}
	var c config.Settings
	if err := json.Unmarshal([]byte(data), &c); err != nil {
		return config.Settings{}, fmt.Errorf("read settings: %w", err)
	}
	return c, nil
}

// Save replaces the saved settings.
func (s *Store) Save(c config.Settings) error {
	data, err := json.Marshal(c)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO settings (id, data) VALUES (1, ?)
		ON CONFLICT (id) DO UPDATE SET data = excluded.data`, string(data))
	return err
}

// AddUsage appends one record.
func (s *Store) AddUsage(u Usage) error {
	_, err := s.db.Exec(`INSERT INTO usage
		(at, provider, model, tool, in_tokens, out_tokens, status, duration_ms, switched)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		u.At.UnixMilli(), u.Provider, u.Model, u.Tool,
		u.InTokens, u.OutTokens, u.Status, u.DurationMS, u.Switched)
	return err
}

// UsageSince returns records at or after t, oldest first.
func (s *Store) UsageSince(t time.Time) ([]Usage, error) {
	rows, err := s.db.Query(`SELECT
		at, provider, model, tool, in_tokens, out_tokens, status, duration_ms, switched
		FROM usage WHERE at >= ? ORDER BY at`, t.UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Usage
	for rows.Next() {
		var u Usage
		var at int64
		if err := rows.Scan(&at, &u.Provider, &u.Model, &u.Tool,
			&u.InTokens, &u.OutTokens, &u.Status, &u.DurationMS, &u.Switched); err != nil {
			return nil, err
		}
		u.At = time.UnixMilli(at)
		out = append(out, u)
	}
	return out, rows.Err()
}

// Prune deletes records older than before.
func (s *Store) Prune(before time.Time) error {
	_, err := s.db.Exec(`DELETE FROM usage WHERE at < ?`, before.UnixMilli())
	return err
}
