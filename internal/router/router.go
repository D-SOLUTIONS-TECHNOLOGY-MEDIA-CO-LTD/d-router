// Package router sends a request to the first working model of a list and moves on
// to the next one when a provider fails.
package router

import (
	"context"
	"iter"
	"net/http"
	"time"

	"drouter/internal/config"
	"drouter/internal/provider"
	"drouter/internal/secrets"
	"drouter/internal/sse"
	"drouter/internal/translate"
)

// Names of the two model lists.
const (
	mainList = "main"
	fastList = "fast"
)

// Call is one request of a tool.
type Call struct {
	Client provider.Format // format of the request and of the answer
	Model  string          // "main", "fast" or "provider/model"
	Body   []byte          // uncompressed JSON
	Header http.Header     // as the tool sent it
	Stream bool
}

// Attempt is one entry that failed. Reason is a short fixed phrase.
type Attempt struct {
	Ref    config.ModelRef
	Status int // of the upstream, 0 without an answer
	Reason string
}

// Outcome describes how a call went. It holds nothing the provider or the tool
// wrote, so it can be stored.
type Outcome struct {
	Ref      config.ModelRef // the entry that ended the call; zero if none could
	Attempts []Attempt       // the entries that failed, in order
	Usage    translate.Usage
	Status   int // given to Sink.Start, or of the error; 0 if cancelled before either
	// Dropped names the request fields that the entry of Ref could not be given,
	// never their values.
	Dropped []string
}

// Sink receives the answer. Start is called at most once and before anything else,
// only when there is something to send. Then Event is called for a streaming call,
// or Body once for any other. An error stops the call.
type Sink interface {
	Start(status int, h http.Header)
	Event(sse.Event) error
	Body([]byte) error
}

// Deps is what a Router works with. Settings is read once per call. Key, HTTP, Now
// and Reasoning may be nil.
type Deps struct {
	Settings func() config.Settings
	Secrets  secrets.Store
	// Key returns the API key for a provider as the call knows it, or
	// ErrProviderChanged if the key now belongs to another address. Without it the key
	// is taken from Secrets.
	Key       func(config.Provider) (string, error)
	HTTP      *http.Client
	Now       func() time.Time
	Reasoning *translate.ReasoningCache
}

// limits are fields of the Router so that tests can lower them.
type limits struct {
	// A streaming call until the response header:
	connect time.Duration // until there is a connection
	write   time.Duration // to send the request
	header  time.Duration // from then on

	total time.Duration // for a whole call without streaming
	idle  time.Duration // without a byte during a stream
	body  int64         // size of a response without streaming
}

// Router is safe for concurrent use.
type Router struct {
	deps   Deps
	client *http.Client
	health *health
	limits limits
}

// New returns a Router.
func New(d Deps) *Router {
	if d.HTTP == nil {
		d.HTTP = &http.Client{}
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	client := provider.SameHostOnly(d.HTTP) // a copy
	client.Timeout = 0                      // it would cut long streams
	return &Router{
		deps:   d,
		client: client,
		health: newHealth(d.Now),
		limits: limits{
			connect: 30 * time.Second, write: 5 * time.Minute, header: 30 * time.Second,
			total: 10 * time.Minute, idle: 5 * time.Minute, body: 64 << 20,
		},
	}
}

// Do answers c through s. Its error is one of:
//   - translate.ErrInvalid (wrapped), *UnknownModelError, *RejectedError or
//     *ExhaustedError: s was not started and the caller answers;
//   - ErrInterrupted (wrapped): the stream broke after content, and s has received
//     the error event that ends it;
//   - the error of ctx or of s: the call was stopped, maybe after s was started.
//
// The error texts never quote the provider.
func (r *Router) Do(ctx context.Context, c Call, s Sink) (Outcome, error) {
	settings := r.deps.Settings()
	refs, direct, err := resolve(settings, c.Model)
	if err != nil {
		return Outcome{Status: errorStatus(err)}, err
	}
	var out Outcome
	exhausted := &ExhaustedError{}
	for ref := range r.candidates(refs, direct) {
		mark := r.health.begin()
		a := &attempt{router: r, call: c, sink: s, ref: ref}
		failed, err := a.run(ctx, settings)
		out.Usage = a.usage
		if a.started {
			out.Status = http.StatusOK
		}
		if failed == nil {
			if err == nil {
				r.health.succeed(ref, mark)
			} else if !a.started {
				out.Status = errorStatus(err)
			}
			out.Ref, out.Dropped = ref, a.dropped
			return out, err
		}
		r.health.fail(ref, mark, failed)
		out.Attempts = append(out.Attempts, Attempt{Ref: ref, Status: failed.status, Reason: failed.reason})
		if failed.final != nil {
			out.Ref, out.Dropped = ref, a.dropped
			if !a.started {
				out.Status = errorStatus(failed.final)
			}
			return out, failed.final
		}
		exhausted.Status = failed.clientStatus()
	}
	exhausted.Attempts = out.Attempts
	out.Status = exhausted.Status
	return out, exhausted
}

// resolve returns the entries for a model name, never none. A direct one is not
// replaced by another.
func resolve(s config.Settings, model string) (refs []config.ModelRef, direct bool, err error) {
	switch model {
	case mainList:
		refs = s.Main
	case fastList:
		if refs = s.Fast; len(refs) == 0 {
			refs = s.Main
		}
	default:
		valid := []string{mainList, fastList}
		seen := map[config.ModelRef]bool{}
		for _, list := range [][]config.ModelRef{s.Main, s.Fast, s.Extra} {
			for _, ref := range list {
				if ref.String() == model {
					return []config.ModelRef{ref}, true, nil
				}
				if !seen[ref] {
					seen[ref] = true
					valid = append(valid, ref.String())
				}
			}
		}
		return nil, false, &UnknownModelError{Model: model, Valid: valid}
	}
	if len(refs) == 0 {
		return nil, false, &ExhaustedError{Status: http.StatusServiceUnavailable}
	}
	return refs, false, nil
}

// candidates yields the entries to try. The state is checked right before each one,
// because a failure can rule out later entries of the same provider.
func (r *Router) candidates(refs []config.ModelRef, direct bool) iter.Seq[config.ModelRef] {
	return func(yield func(config.ModelRef) bool) {
		tried := false
		for _, ref := range refs {
			if !direct && !r.health.usable(ref) {
				continue
			}
			tried = true
			if !yield(ref) {
				return
			}
		}
		if !tried {
			yield(r.health.lastResort(refs))
		}
	}
}
