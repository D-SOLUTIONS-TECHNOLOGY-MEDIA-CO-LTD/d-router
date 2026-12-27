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

	mu          sync.Mutex
	badKeys     map[string]bool // by provider ID
	unavailable map[string]bool // by "provider/model"
	cooldowns   map[string]time.Time
	resets      map[string]int // by provider ID
}

func newHealth(now func() time.Time) *health {
	return &health{
		now:     now,
		badKeys: map[string]bool{}, unavailable: map[string]bool{},
		cooldowns: map[string]time.Time{}, resets: map[string]int{},
	}
}

// model returns the state of one model without regard to the key. The caller holds
// mu.
func (h *health) model(ref config.ModelRef) State {
	switch name := ref.String(); {
	case h.unavailable[name]:
		return StateModelUnavailable
	case h.now().Before(h.cooldowns[name]):
		return StateCooldown
	}
	return StateOK
}

// entry returns the state that decides whether an entry is tried. The caller holds
// mu.
func (h *health) entry(ref config.ModelRef) State {
	if h.badKeys[ref.Provider] {
		return StateCheckKey
	}
	return h.model(ref)
}

func (h *health) usable(ref config.ModelRef) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.entry(ref) == StateOK
}

// lastResort picks the entry to try when all are skipped: the one whose cooldown
// ends first, or else the first one.
func (h *health) lastResort(refs []config.ModelRef) config.ModelRef {
	h.mu.Lock()
	defer h.mu.Unlock()
	best := refs[0]
	var ends time.Time
	for _, ref := range refs {
		until := h.cooldowns[ref.String()]
		if h.entry(ref) == StateCooldown && (ends.IsZero() || until.Before(ends)) {
			best, ends = ref, until
		}
	}
	return best
}

// generation changes with every reset of the provider. A failure is recorded only
// if it has not changed since the attempt began: a request that was sent with the
// old key must not mark the new one.
func (h *health) generation(providerID string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.resets[providerID]
}

func (h *health) fail(ref config.ModelRef, generation int, f *failure) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.resets[ref.Provider] != generation {
		return
	}
	name := ref.String()
	switch f.state {
	case StateCheckKey:
		h.badKeys[ref.Provider] = true
	case StateModelUnavailable:
		h.unavailable[name] = true
	case StateCooldown:
		// A parallel request may have learned of a longer one.
		if until := h.now().Add(f.rest); until.After(h.cooldowns[name]) {
			h.cooldowns[name] = until
		}
	}
}

func (h *health) succeed(ref config.ModelRef) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.badKeys, ref.Provider)
	delete(h.unavailable, ref.String())
	delete(h.cooldowns, ref.String())
}

func (h *health) reset(providerID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.resets[providerID]++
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
		if h.badKeys[p.ID] {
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
