package engine

import (
	"fmt"
	"net/http"
	"slices"
	"time"

	"drouter/internal/router"
)

// refusalPause is the time between two log lines with the same reason: a tool may
// repeat its request without end.
const refusalPause = 10 * time.Second

const wrongKey = "wrong key" // a reason of server.Options.OnRefused

// Refusal is a request that did not get to a provider.
type Refusal struct {
	At           time.Time
	Tool, Reason string
	Status       int
}

// ProviderError is a call that a provider did not answer as it should. Reason is a
// short fixed phrase, Status is 0 if there was no answer.
type ProviderError struct {
	At            time.Time
	Model, Reason string
	Status        int
}

// Changes has a value after anything changed that Status, Settings, Tools or Usage
// tell. Several changes may give one value. It is for one receiver.
func (e *Engine) Changes() <-chan struct{} { return e.changes }

func (e *Engine) changed() {
	select {
	case e.changes <- struct{}{}:
	default:
	}
}

// refused is called by the server.
func (e *Engine) refused(tool, reason string, status int) {
	now := time.Now()
	e.mu.Lock()
	if reason == wrongKey {
		e.lastRefusal = &Refusal{now, tool, reason, status}
		if e.refusalEnd != nil {
			e.refusalEnd.Stop()
		}
		e.refusalEnd = time.AfterFunc(e.refusalKept, func() { e.forgive(func(r *Refusal) bool { return r.At.Equal(now) }) })
	}
	last, logged := e.refusalLog[reason]
	write := !logged || now.Sub(last) >= refusalPause
	if write {
		e.refusalLog[reason] = now
	}
	e.mu.Unlock()
	if write {
		e.log.Warn("refused", "tool", tool, "reason", reason, "status", status)
	}
	e.changed()
}

// forgive drops the last refusal if it is one of those.
func (e *Engine) forgive(which func(*Refusal) bool) {
	e.mu.Lock()
	if e.lastRefusal != nil && which(e.lastRefusal) {
		e.lastRefusal = nil
	}
	e.mu.Unlock()
	e.changed()
}

// learn updates the last errors with the outcome of a call.
func (e *Engine) learn(tool string, o router.Outcome) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.lastRefusal != nil && e.lastRefusal.Tool == tool { // its key was right this time
		e.lastRefusal = nil
	}
	for _, a := range o.Attempts {
		e.lastErrors[a.Ref.Provider] = ProviderError{time.Now(), a.Ref.Model, a.Reason, a.Status}
	}
	// An answer that broke off has its entry in Attempts as well.
	if o.Status == http.StatusOK && !slices.ContainsFunc(o.Attempts, func(a router.Attempt) bool { return a.Ref == o.Ref }) {
		delete(e.lastErrors, o.Ref.Provider)
	}
}

// forget drops what is known about the condition of a provider.
func (e *Engine) forget(id string) {
	e.router.Reset(id)
	e.mu.Lock()
	delete(e.lastErrors, id)
	e.mu.Unlock()
	e.changed()
}

// RetryProvider lets requests go to a provider again that was skipped after errors.
func (e *Engine) RetryProvider(id string) error {
	if _, found, _ := e.configured(id); !found {
		return fmt.Errorf("provider %q is not set up", id)
	}
	e.forget(id)
	return nil
}

// KeyHint returns the last 4 characters of the API key of a provider, so that the user
// can tell keys apart. It is empty if there is no key or a very short one.
func (e *Engine) KeyHint(id string) (string, error) {
	if _, found, _ := e.configured(id); !found {
		return "", fmt.Errorf("provider %q is not set up", id)
	}
	key, err := e.providerKey(id)
	if text := []rune(key.value); err == nil && len(text) > 8 {
		return string(text[len(text)-4:]), nil
	}
	return "", err
}
