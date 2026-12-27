// Package engine puts the parts of D-Router together for the command line and the
// desktop app.
package engine

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"drouter/internal/config"
	"drouter/internal/router"
	"drouter/internal/secrets"
	"drouter/internal/store"
	"drouter/internal/translate"
)

const (
	databaseName = "drouter.db"
	keepUsage    = 30 // days

	reasoningTTL  = time.Hour
	reasoningSize = 64 << 20
)

// ErrKeychain reports that a key could not be read or stored.
var ErrKeychain = errors.New("the keychain that holds the keys cannot be used")

// Options is what Open needs. Tools, HTTP and Log may be nil.
type Options struct {
	DataDir string
	Secrets secrets.Store
	Tools   Tools        // without it no tool is connected or changed
	HTTP    *http.Client // for calls to providers
	Log     *slog.Logger // gets names, states and durations, never content or keys
}

// hooks are changed by tests only.
type hooks struct {
	listen      func(port int) (net.Listener, error)
	stopLimit   time.Duration // for running requests when the server stops
	refusalKept time.Duration // for LastRefusal
	pruneEvery  time.Duration
}

func defaultHooks() hooks {
	return hooks{listen: listen, stopLimit: 10 * time.Second, refusalKept: 10 * time.Minute, pruneEvery: 24 * time.Hour}
}

// Engine is safe for concurrent use.
type Engine struct {
	hooks
	dirLock  *os.File
	store    *store.Store
	secrets  secrets.Store
	client   *http.Client
	log      *slog.Logger
	router   *router.Router
	tools    Tools
	localKey string
	paused   atomic.Bool

	// Locks are taken in this order.
	life    chan struct{} // holds a value while starting, stopping, changing the port
	toolsMu sync.Mutex    // changing tools; the port stays the same meanwhile
	edit    sync.Mutex    // changing the settings or provider keys
	mu      sync.Mutex    // the fields below, never held for long
	closed  bool
	// settings is replaced as a whole.
	settings config.Settings
	version  int                // rises when the settings or moving change
	moving   map[string]bool    // provider IDs whose key may not fit their address
	current  *instance          // nil when stopped
	draining map[*instance]bool // former ones that still have requests

	lastRefusal *Refusal
	refusalEnd  *time.Timer
	lastErrors  map[string]ProviderError
	refusalLog  map[string]time.Time // when a reason was logged

	failures chan error    // holds the latest one, see Failures
	changes  chan struct{} // see Changes

	trying chan struct{}       // holds a value during Try
	tried  chan router.Outcome // of the request of Try

	quit   chan struct{} // closed by Close
	pruner sync.WaitGroup
}

// Open loads the settings and the local key. The caller closes the engine. Until then
// no other process can open one with the same data directory, the error is ErrInUse.
func Open(o Options) (*Engine, error) { return open(o, defaultHooks()) }

func open(o Options, h hooks) (_ *Engine, err error) {
	if o.DataDir == "" || o.Secrets == nil {
		return nil, errors.New("engine: a data directory and a secret store are required")
	}
	if o.HTTP == nil {
		o.HTTP = &http.Client{}
	}
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	if err := privateDir(o.DataDir); err != nil {
		return nil, fmt.Errorf("data directory: %w", err)
	}
	dirLock, err := lockDir(o.DataDir)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			dirLock.Close()
		}
	}()
	db, err := store.Open(filepath.Join(o.DataDir, databaseName))
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			db.Close()
		}
	}()
	settings, err := db.Load()
	if err != nil {
		return nil, err
	}
	if err := settings.Validate(); err != nil {
		return nil, fmt.Errorf("saved settings: %w", err)
	}
	localKey, err := secrets.EnsureLocalKey(o.Secrets)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrKeychain, err)
	}

	e := &Engine{
		hooks: h, dirLock: dirLock, store: db, secrets: o.Secrets, client: o.HTTP, log: o.Log,
		tools: o.Tools, localKey: localKey,
		life: make(chan struct{}, 1), moving: map[string]bool{},
		settings: settings, draining: map[*instance]bool{}, failures: make(chan error, 1), quit: make(chan struct{}),
		lastErrors: map[string]ProviderError{}, refusalLog: map[string]time.Time{}, changes: make(chan struct{}, 1),
		trying: make(chan struct{}, 1), tried: make(chan router.Outcome, 1),
	}
	e.router = router.New(router.Deps{
		Settings: e.Settings, Secrets: o.Secrets, Key: e.keyFor, HTTP: o.HTTP,
		Reasoning: translate.NewReasoningCache(reasoningTTL, reasoningSize, time.Now),
	})
	e.prune()
	e.pruner.Go(func() {
		tick := time.NewTicker(h.pruneEvery)
		defer tick.Stop()
		for {
			select {
			case <-tick.C:
				e.prune()
			case <-e.quit:
				return
			}
		}
	})
	return e, nil
}

// privateDir creates dir, or takes the access of others to it away.
func privateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	info, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if info.Mode().Perm()&^fs.FileMode(0o700) != 0 {
		return os.Chmod(dir, 0o700)
	}
	return nil
}

func (e *Engine) prune() {
	if err := e.store.Prune(time.Now().AddDate(0, 0, -keepUsage)); err != nil {
		e.log.Error("old usage was not deleted", "error", err)
	}
}

// LocalKey returns the key that tools use to call the local server.
func (e *Engine) LocalKey() string { return e.localKey }

// SetPaused makes the server refuse new requests, or accept them again.
func (e *Engine) SetPaused(paused bool) {
	e.paused.Store(paused)
	e.changed()
}

// Paused reports whether the server refuses requests.
func (e *Engine) Paused() bool { return e.paused.Load() }

// Status is a summary for the user. Requests, Tokens and Switched count from
// midnight, local time.
type Status struct {
	Running, Paused bool
	Port            int
	// Providers has the state of every provider, by ID, and of every model in use, by
	// "provider/model".
	Providers map[string]router.State
	// LastRefusal is the last request with a wrong key, until that tool has an answer or
	// is connected again, for up to 10 minutes.
	LastRefusal *Refusal
	// LastErrors has the last failure by provider ID, until that provider answers.
	LastErrors map[string]ProviderError
	Totals
}

// Status returns the current state.
func (e *Engine) Status() Status {
	s := Status{Paused: e.paused.Load(), Port: e.Settings().Port, Providers: e.router.States()}
	e.mu.Lock()
	s.Running = e.current != nil
	s.LastRefusal, s.LastErrors = e.lastRefusal, maps.Clone(e.lastErrors)
	e.mu.Unlock()
	var err error
	if s.Totals, err = today(e.store); err != nil {
		e.log.Error("usage cannot be read", "error", err)
	}
	return s
}

// Usage returns the records of requests since a time, oldest first.
func (e *Engine) Usage(since time.Time) ([]store.Usage, error) { return e.store.UsageSince(since) }

// Close stops the server if it runs, and closes the database.
func (e *Engine) Close() error {
	_ = e.lock(context.Background())
	defer e.unlock()
	e.mu.Lock()
	closed := e.closed
	e.closed = true
	e.mu.Unlock()
	if closed {
		return nil
	}
	stopped := e.stop(context.Background())
	close(e.quit)
	e.pruner.Wait()
	return errors.Join(stopped, e.store.Close(), e.dirLock.Close())
}
