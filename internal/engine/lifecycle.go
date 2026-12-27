package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"runtime"
	"strconv"
	"sync"
	"syscall"
	"time"

	"drouter/internal/config"
	"drouter/internal/router"
	"drouter/internal/server"
)

// ErrPortBusy reports that another program uses the port.
var ErrPortBusy = errors.New("the port is used by another program")

var errClosed = errors.New("the engine is closed")

// unwindLimit is for requests to end after their connections were closed.
const unwindLimit = 5 * time.Second

// listen opens a port for this computer only.
func listen(port int) (net.Listener, error) {
	ln, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	const windowsAddrInUse = syscall.Errno(10048) // syscall.EADDRINUSE has another value there
	if errors.Is(err, syscall.EADDRINUSE) || runtime.GOOS == "windows" && errors.Is(err, windowsAddrInUse) {
		return nil, fmt.Errorf("port %d: %w", port, ErrPortBusy)
	}
	return ln, err
}

// instance is one running server.
type instance struct {
	server   *http.Server
	listener net.Listener
	cancel   context.CancelFunc // of all requests
	work     work
}

// work counts the requests of a server and the usage records still to be written.
type work struct {
	mu     sync.Mutex
	n      int
	closed bool
	done   chan struct{} // closed when there is no work and none can come
}

// begin reports false if the server has stopped.
func (w *work) begin() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return false
	}
	w.n++
	return true
}

// more adds work to that of a running request.
func (w *work) more() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.n++
}

func (w *work) end() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.n--; w.n == 0 && w.closed {
		close(w.done)
	}
}

func (w *work) close() <-chan struct{} {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.closed {
		if w.closed = true; w.n == 0 {
			close(w.done)
		}
	}
	return w.done
}

// serve makes a new server on ln the current one and returns the former one, whose
// port is free then. The caller drains it.
func (e *Engine) serve(ln net.Listener) *instance {
	ctx, cancel := context.WithCancel(context.Background())
	i := &instance{listener: ln, cancel: cancel, work: work{done: make(chan struct{})}}
	handler := server.Handler(server.Options{
		Router: e.router, LocalKey: e.LocalKey, Settings: e.Settings, Paused: e.paused.Load, Log: e.log,
		OnRefused: e.refused,
		OnDone: func(tool string, o router.Outcome, d time.Duration) {
			if tool == ownTool {
				e.triedWith(o)
			}
			// The tool waits for the end of the reply, not for the database.
			i.work.more()
			go func() {
				defer i.work.end()
				e.record(tool, o, d)
			}()
		},
	})
	i.server = &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !i.work.begin() {
				panic(http.ErrAbortHandler)
			}
			defer i.work.end()
			handler.ServeHTTP(w, r)
		}),
		DisableGeneralOptionsHandler: true,
		// No WriteTimeout: it would cut long answers.
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		BaseContext:       func(net.Listener) context.Context { return ctx },
		ErrorLog:          slog.NewLogLogger(slog.DiscardHandler, slog.LevelError), // could quote a request
	}
	old := e.replace(i) // before it can fail
	select {            // what became of an earlier server does not matter any more
	case <-e.failures:
	default:
	}
	go func() {
		err := i.server.Serve(ln)
		e.mu.Lock()
		unexpected := e.current == i
		if unexpected {
			e.current = nil
			e.draining[i] = true
			e.failures <- err // has room: serve empties it
			e.changed()
		}
		e.mu.Unlock()
		if unexpected {
			e.log.Error("the server has stopped", "error", err)
			e.drainAlone(i)
		}
	}()
	return old
}

// drainAlone is drain for a server that nobody waits for.
func (e *Engine) drainAlone(i *instance) {
	if err := e.drain(context.Background(), i); err != nil {
		e.log.Error("a former server did not end cleanly", "error", err)
	}
}

// drain waits for the requests of a former server, within the limit, and then closes
// their connections. It may be called more than once at the same time.
func (e *Engine) drain(ctx context.Context, i *instance) error {
	ctx, cancel := context.WithTimeout(ctx, e.stopLimit)
	defer cancel()
	i.listener.Close()
	if i.server.Shutdown(ctx) != nil {
		i.cancel() // also ends the calls to providers
		i.server.Close()
	}
	var err error
	select {
	case <-i.work.close():
	case <-time.After(unwindLimit):
		err = errors.New("some requests could not be ended")
	}
	i.cancel()
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.draining, i)
	return err
}

// lock takes life, unless it is busy until ctx is done.
func (e *Engine) lock(ctx context.Context) error {
	select {
	case e.life <- struct{}{}: // also if ctx is done already
		return nil
	default:
	}
	select {
	case e.life <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (e *Engine) unlock() { <-e.life }

// replace makes i the current server, or none, and closes the port of the former
// one, which it returns.
func (e *Engine) replace(i *instance) *instance {
	e.mu.Lock()
	defer e.mu.Unlock()
	old := e.current
	e.current = i
	e.changed()
	if old != nil {
		e.draining[old] = true
		old.listener.Close()
	}
	return old
}

// Start begins to listen on the port of the settings. If that is taken the error is
// ErrPortBusy; another port is never chosen.
func (e *Engine) Start() error {
	_ = e.lock(context.Background())
	defer e.unlock()
	e.mu.Lock()
	closed, running, port := e.closed, e.current != nil, e.settings.Port
	e.mu.Unlock()
	if closed {
		return errClosed
	}
	if running {
		return errors.New("the server is already running")
	}
	ln, err := e.listen(port)
	if err != nil {
		return err
	}
	e.serve(ln)
	e.log.Info("server started", "port", port)
	return nil
}

// Failures delivers the reason if the server ends without Stop, Close or SetPort. It is
// not running then; Start may be called again.
func (e *Engine) Failures() <-chan error { return e.failures }

// Stop lets running requests end for up to 10 seconds, or until ctx is done, and
// then cancels them. Their usage has been recorded when it returns. If ctx is done
// while another Stop is still at work, that one goes on and the error is that of ctx.
func (e *Engine) Stop(ctx context.Context) error {
	if err := e.lock(ctx); err != nil {
		return err
	}
	defer e.unlock()
	return e.stop(ctx)
}

// stop is Stop for a caller that holds life.
func (e *Engine) stop(ctx context.Context) error {
	if e.replace(nil) != nil {
		e.log.Info("server stopped")
	}
	e.mu.Lock()
	var all []*instance
	for i := range e.draining {
		all = append(all, i)
	}
	e.mu.Unlock()
	errs := make([]error, len(all))
	var wg sync.WaitGroup
	for n, i := range all {
		wg.Go(func() { errs[n] = e.drain(ctx, i) })
	}
	wg.Wait()
	return errors.Join(errs...)
}

// SetPort changes the port. A running server moves to it at once, while requests on
// the old port may end. If the new port cannot be used, nothing changes and there is
// an error. Otherwise the connected tools get the address; the results say for which of
// them that failed. Setting the same port again repairs those.
func (e *Engine) SetPort(port int) ([]ToolResult, error) {
	_ = e.lock(context.Background())
	defer e.unlock()
	e.toolsMu.Lock()
	defer e.toolsMu.Unlock()
	e.mu.Lock()
	closed, same := e.closed, e.settings.Port == port
	e.mu.Unlock()
	if closed {
		return nil, errClosed
	}
	if !same {
		if err := e.move(port); err != nil {
			return nil, err
		}
	}
	return e.moveTools(), nil
}

// move is SetPort without the tools. The caller holds life.
func (e *Engine) move(port int) error {
	e.edit.Lock()
	defer e.edit.Unlock()
	next := e.Settings()
	next.Port = port
	if err := next.Validate(); err != nil {
		return err
	}
	save := func() error { return e.commit(func(s *config.Settings) { s.Port = port }) }
	e.mu.Lock()
	running := e.current != nil
	e.mu.Unlock()
	if !running {
		return save()
	}

	ln, err := e.listen(port)
	if err != nil {
		return err
	}
	if err := save(); err != nil {
		ln.Close()
		return err
	}
	old := e.serve(ln)
	e.log.Info("server moved", "port", port)
	if old != nil {
		go e.drainAlone(old)
	}
	return nil
}
