package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"drouter/internal/config"
	"drouter/internal/router"
	"drouter/internal/version"
)

// ownTool is the name of D-Router itself in the usage records.
const ownTool = "d-router"

// Reasoning counts towards max_tokens, and some providers answer with an error if it
// uses them up.
const trialRequest = `{"model":"main","max_tokens":1024,"messages":[{"role":"user","content":"Hi"}]}`

var (
	// ErrNotRunning reports that the server is stopped or paused.
	ErrNotRunning = errors.New("D-Router is not running or is paused")
	// ErrNoModel reports that the list `main` is empty.
	ErrNoModel = errors.New("no main model is chosen")
)

// Trial describes a successful Try. Ref is the model that answered.
type Trial struct {
	Ref      config.ModelRef
	Duration time.Duration
	Switched bool // it was not the first one
}

// TrialError reports that no model answered. Status is that of the local server.
type TrialError struct {
	Status   int
	Attempts []router.Attempt
}

func (e *TrialError) Error() string {
	if len(e.Attempts) == 0 {
		return fmt.Sprintf("the trial failed with status %d", e.Status)
	}
	var all []string
	for _, a := range e.Attempts {
		all = append(all, fmt.Sprintf("%s: %s (%d)", a.Ref, a.Reason, a.Status))
	}
	return "no model answered: " + strings.Join(all, "; ")
}

// Try sends a short question to the main models in the way a tool does, through the
// local port and with the local key. It costs the user a few tokens. The errors are
// ErrNotRunning, ErrNoModel, a *TrialError or that of ctx, or say that the local
// server cannot be reached.
func (e *Engine) Try(ctx context.Context) (Trial, error) {
	select {
	case e.trying <- struct{}{}:
	case <-ctx.Done():
		return Trial{}, ctx.Err()
	}
	done := func() { <-e.trying }

	e.mu.Lock()
	current, hasModel := e.current, len(e.settings.Main) > 0
	e.mu.Unlock()
	switch {
	case current == nil || e.paused.Load():
		done()
		return Trial{}, ErrNotRunning
	case !hasModel:
		done()
		return Trial{}, ErrNoModel
	}
	select { // left by a request that was not from here
	case <-e.tried:
	default:
	}

	begin := time.Now()
	status, err := e.ask(ctx, "http://"+current.listener.Addr().String()+"/v1/messages")
	if err != nil {
		// The next one must not take the outcome of this one for its own.
		go func() {
			defer done()
			select {
			case <-e.tried:
			case <-time.After(time.Second):
			}
		}()
		if ctx.Err() != nil {
			return Trial{}, ctx.Err()
		}
		return Trial{}, fmt.Errorf("D-Router does not answer on its own port: %w", err)
	}
	defer done()
	var o router.Outcome
	select { // it is there before the end of the reply
	case o = <-e.tried:
	default:
	}
	if status != http.StatusOK {
		return Trial{}, &TrialError{status, o.Attempts}
	}
	return Trial{o.Ref, time.Since(begin), switched(o)}, nil
}

// ask returns the status of the answer once that is complete.
func (e *Engine) ask(ctx context.Context, url string) (int, error) {
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(trialRequest))
	if err != nil {
		return 0, err
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Anthropic-Version", "2023-06-01")
	r.Header.Set("X-Api-Key", e.localKey)
	r.Header.Set("User-Agent", version.UserAgent())
	client := http.Client{Transport: &http.Transport{DisableKeepAlives: true}} // and no proxy
	resp, err := client.Do(r)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, err = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode, err
}

// triedWith hands the outcome of a request of ours to Try.
func (e *Engine) triedWith(o router.Outcome) {
	select {
	case e.tried <- o:
	default:
	}
}
