package main

import (
	"context"
	"errors"
	"sync"
	"time"

	"drouter/internal/engine"
)

// Phase is the state of D-Router as a whole.
type Phase string

const (
	PhaseOpening  Phase = "opening"
	PhaseKeychain Phase = "waiting_keychain" // the user has to answer or to unlock it
	PhaseRunning  Phase = "running"
	PhasePaused   Phase = "paused"
	PhasePortBusy Phase = "port_busy"
	PhaseInUse    Phase = "in_use" // another D-Router has the data directory
	PhaseFailed   Phase = "failed"
)

const (
	keychainAfter = time.Second            // an opening that takes longer waits for the user
	changePause   = 250 * time.Millisecond // between two calls of changed
)

// session opens the engine and keeps it running, on a goroutine of its own because
// the keychain can make it wait for the user.
type session struct {
	open    func() (*engine.Engine, error)
	opened  func(*engine.Engine) // called before the first PhaseRunning; may be nil
	changed func()               // called after a change, with a pause between two calls

	ctx    context.Context
	cancel context.CancelFunc
	ended  chan struct{} // closed when the engine is closed
	retry  chan struct{}
	dirty  chan struct{}

	mu     sync.Mutex
	phase  Phase
	err    error // why it does not run
	engine *engine.Engine
}

// startSession returns at once.
func startSession(open func() (*engine.Engine, error), opened func(*engine.Engine), changed func()) *session {
	ctx, cancel := context.WithCancel(context.Background())
	s := &session{
		open: open, opened: opened, changed: changed, ctx: ctx, cancel: cancel, phase: PhaseOpening,
		ended: make(chan struct{}), retry: make(chan struct{}, 1), dirty: make(chan struct{}, 1),
	}
	go s.report()
	go func() {
		defer close(s.ended)
		s.run()
	}()
	return s
}

// state returns the engine as well if it is open, which it can be without running.
func (s *session) state() (Phase, error, *engine.Engine) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.phase == PhaseRunning && s.engine.Paused() {
		return PhasePaused, nil, s.engine
	}
	return s.phase, s.err, s.engine
}

func (s *session) set(phase Phase, err error) {
	s.mu.Lock()
	s.phase, s.err = phase, err
	s.mu.Unlock()
	s.touch()
}

// touch makes the interface read the state again.
func (s *session) touch() {
	select {
	case s.dirty <- struct{}{}:
	default:
	}
}

func (s *session) report() {
	for {
		select {
		case <-s.dirty:
			s.changed()
		case <-s.ctx.Done():
			return
		}
		select {
		case <-time.After(changePause):
		case <-s.ctx.Done():
			return
		}
	}
}

// again asks for another attempt if D-Router does not run.
func (s *session) again() {
	if phase, _, _ := s.state(); phase != PhasePortBusy && phase != PhaseInUse && phase != PhaseFailed {
		return
	}
	select {
	case s.retry <- struct{}{}:
	default:
	}
}

// quitLimit is for running requests when the app ends. The main thread waits for them,
// and so does a logout.
const quitLimit = time.Second

// close cancels running requests after a moment and closes the engine. It does not wait
// for a keychain that has not answered yet.
func (s *session) close() {
	s.cancel()
	<-s.ended
}

func (s *session) run() {
	e := s.tryOpen()
	if e == nil {
		return
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), quitLimit)
		defer cancel()
		_ = e.Stop(ctx)
		e.Close()
	}()
	if s.opened != nil {
		s.opened(e)
	}
	s.mu.Lock()
	s.engine = e
	s.mu.Unlock()
	for {
		switch err := e.Start(); {
		case err == nil:
			s.set(PhaseRunning, nil)
			err = s.watch(e)
			if err == nil {
				return
			}
			s.set(PhaseFailed, err)
		case errors.Is(err, engine.ErrPortBusy):
			s.set(PhasePortBusy, err)
		default:
			s.set(PhaseFailed, err)
		}
		if !s.wait(e) {
			return
		}
		s.set(PhaseOpening, nil)
	}
}

// tryOpen returns nil if the session ends before the engine is open.
func (s *session) tryOpen() *engine.Engine {
	type result struct {
		engine *engine.Engine
		err    error
	}
	for {
		s.set(PhaseOpening, nil)
		done := make(chan result, 1)
		go func() {
			e, err := s.open()
			done <- result{e, err}
		}()
		var r result
		slow := time.After(keychainAfter)
	waiting:
		for {
			select {
			case r = <-done:
				break waiting
			case <-slow:
				s.set(PhaseKeychain, nil)
			case <-s.ctx.Done():
				go func() {
					if late := <-done; late.engine != nil {
						late.engine.Close()
					}
				}()
				return nil
			}
		}
		switch {
		case r.err == nil:
			return r.engine
		case errors.Is(r.err, engine.ErrInUse):
			s.set(PhaseInUse, r.err)
		default:
			s.set(PhaseFailed, r.err)
		}
		if !s.wait(nil) {
			return nil
		}
	}
}

// watch passes changes on while the server runs. It returns why it has stopped, or nil
// if the session ends.
func (s *session) watch(e *engine.Engine) error {
	for {
		select {
		case <-e.Changes():
			s.touch()
		case err := <-e.Failures():
			return err
		case <-s.ctx.Done():
			return nil
		}
	}
}

// wait reports true if there shall be another attempt, false if the session ends. e is
// nil while there is no engine.
func (s *session) wait(e *engine.Engine) bool {
	var changes <-chan struct{}
	if e != nil {
		changes = e.Changes()
	}
	for {
		select {
		case <-changes:
			s.touch()
		case <-s.retry:
			return true
		case <-s.ctx.Done():
			return false
		}
	}
}
