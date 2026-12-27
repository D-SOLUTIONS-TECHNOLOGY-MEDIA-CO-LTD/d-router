package router

import (
	"strings"
	"sync"
	"time"

	"drouter/internal/config"
)

// State is the condition of a provider or of one of its models.
type State string

const (
	StateOK               State = "ok"
	StateCheckKey         State = "check_key"         // of a provider, until Reset or a success
	StateCooldown         State = "cooldown"          // of a model, for a limited time
	StateModelUnavailable State = "model_unavailable" // of a model, until Reset or a success
)

// health remembers which entries to skip. Everything not listed is ok.
type health struct {
	now func() time.Time

	mu sync.Mutex
	// Calls overlap, so every change has a number: the result of a call must not
	// undo what was learned after it began.
	last        int
	badKeys     map[string]int // by provider ID, the number of the change
	unavailable map[string]int // by "provider/model"
	cooldowns   map[string]cooldown
	resets      map[string]int // by provider ID
}

type cooldown struct {
	until  time.Time
	change int
}

func newHealth(now func() time.Time) *health {
	return &health{
		now:     now,
		badKeys: map[string]int{}, unavailable: map[string]int{},
		cooldowns: map[string]cooldown{}, resets: map[string]int{},
	}
}

// model returns the state of one model without regard to the key. The caller holds
// mu.
func (h *health) model(ref config.ModelRef) State {
	switch name := ref.String(); {
	case h.unavailable[name] > 0:
		return StateModelUnavailable
	case h.now().Before(h.cooldowns[name].until):
		return StateCooldown
	}
	return StateOK
}

// entry returns the state that decides whether an entry is tried. The caller holds
// mu.
func (h *health) entry(ref config.ModelRef) State {
	if h.badKeys[ref.Provider] > 0 {
		return StateCheckKey
	}
	return h.model(ref)
}

func (h *health) usable(ref config.ModelRef) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.entry(ref) == StateOK
}

// lastResort picks the entry to try when all were skipped: one that has become ok
// since, or the one whose cooldown ends first, or else the first one.
func (h *health) lastResort(refs []config.ModelRef) config.ModelRef {
	h.mu.Lock()
	defer h.mu.Unlock()
	best := refs[0]
	var ends time.Time
	for _, ref := range refs {
		switch until := h.cooldowns[ref.String()].until; h.entry(ref) {
		case StateOK:
			return ref
		case StateCooldown:
			if ends.IsZero() || until.Before(ends) {
				best, ends = ref, until
			}
		}
	}
	return best
}

// begin returns the mark to pass on with the result of an attempt that starts now.
func (h *health) begin() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.last
}

// fail records a failure, unless the provider was reset during the attempt: it may
// have used the old key.
func (h *health) fail(ref config.ModelRef, mark int, f *failure) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.resets[ref.Provider] > mark {
		return
	}
	h.last++
	name := ref.String()
	switch f.state {
	case StateCheckKey:
		h.badKeys[ref.Provider] = h.last
	case StateModelUnavailable:
		h.unavailable[name] = h.last
	case StateCooldown:
		// A parallel request may have learned of a longer one.
		until := h.now().Add(f.rest)
		if known := h.cooldowns[name].until; known.After(until) {
			until = known
		}
		h.cooldowns[name] = cooldown{until, h.last}
	}
}

// succeed clears what was recorded before the attempt began.
func (h *health) succeed(ref config.ModelRef, mark int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	name := ref.String()
	if h.badKeys[ref.Provider] <= mark {
		delete(h.badKeys, ref.Provider)
	}
	if h.unavailable[name] <= mark {
		delete(h.unavailable, name)
	}
	if h.cooldowns[name].change <= mark {
		delete(h.cooldowns, name)
	}
}

func (h *health) reset(providerID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.last++
	h.resets[providerID] = h.last
	delete(h.badKeys, providerID)
	for name := range h.unavailable {
		if strings.HasPrefix(name, providerID+"/") {
			delete(h.unavailable, name)
		}
	}
	for name := range h.cooldowns {
		if strings.HasPrefix(name, providerID+"/") {
			delete(h.cooldowns, name)
		}
	}
}

// States returns the state of every configured provider, by its ID, and of every
// model in the lists, by "provider/model".
func (r *Router) States() map[string]State {
	settings := r.deps.Settings()
	h := r.health
	h.mu.Lock()
	defer h.mu.Unlock()
	states := map[string]State{}
	for _, p := range settings.Providers {
		states[p.ID] = StateOK
		if h.badKeys[p.ID] > 0 {
			states[p.ID] = StateCheckKey
		}
	}
	for _, list := range [][]config.ModelRef{settings.Main, settings.Fast, settings.Extra} {
		for _, ref := range list {
			states[ref.String()] = h.model(ref)
		}
	}
	return states
}

// Reset forgets the state of a provider and its models. Call it when the user
// changes the key or asks to try again.
func (r *Router) Reset(providerID string) { r.health.reset(providerID) }
