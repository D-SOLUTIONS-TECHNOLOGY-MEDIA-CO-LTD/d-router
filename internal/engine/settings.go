package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"drouter/internal/config"
	"drouter/internal/provider"
	"drouter/internal/router"
	"drouter/internal/secrets"
)

const verifyLimit = 30 * time.Second

// Settings returns a copy of the settings.
func (e *Engine) Settings() config.Settings {
	e.mu.Lock()
	defer e.mu.Unlock()
	return clone(e.settings)
}

func clone(s config.Settings) config.Settings {
	s.Providers = slices.Clone(s.Providers)
	s.Main, s.Fast, s.Extra = slices.Clone(s.Main), slices.Clone(s.Fast), slices.Clone(s.Extra)
	return s
}

// commit changes the settings if the result is valid and can be saved. The keys of
// the providers in settled fit their addresses from then on. The caller holds edit.
func (e *Engine) commit(change func(*config.Settings), settled ...string) error {
	next := e.Settings()
	change(&next)
	if err := next.Validate(); err != nil {
		return err
	}
	if err := e.store.Save(next); err != nil {
		return fmt.Errorf("save settings: %w", err)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.settings = next
	e.version++
	e.changed()
	for _, id := range settled {
		delete(e.moving, id)
	}
	return nil
}

// setMoving marks a provider whose key and address do not change together.
func (e *Engine) setMoving(id string, moving bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.version++
	if moving {
		e.moving[id] = true
	} else {
		delete(e.moving, id)
	}
}

// configured returns the provider with this ID, whether there is one, and whether it
// is marked as moving.
func (e *Engine) configured(id string) (p config.Provider, found, moving bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if i := slices.IndexFunc(e.settings.Providers, func(p config.Provider) bool { return p.ID == id }); i >= 0 {
		return e.settings.Providers[i], true, e.moving[id]
	}
	return config.Provider{}, false, false
}

// setup is a provider together with its key.
type setup struct {
	provider config.Provider
	found    bool // false: not set up, and the rest is empty
	moving   bool
	key      storedKey
}

// setupOf reads both as they belong together. No lock is held while the keychain is
// read, which can take long; if something changed meanwhile, both are read again.
func (e *Engine) setupOf(id string) (setup, error) {
	version := func() int {
		e.mu.Lock()
		defer e.mu.Unlock()
		return e.version
	}
	for {
		before := version()
		var s setup
		if s.provider, s.found, s.moving = e.configured(id); !s.found {
			return setup{}, nil
		}
		var err error
		s.key, err = e.providerKey(id)
		if version() == before {
			return s, err
		}
	}
}

// keyFor is how the router reads a key. It returns one only if p is still set up like
// that, so a key never goes to an address it was not given for.
func (e *Engine) keyFor(p config.Provider) (string, error) {
	s, err := e.setupOf(p.ID)
	switch {
	case !s.found || s.moving || s.provider != p:
		return "", router.ErrProviderChanged
	case err != nil:
		return "", err
	case !s.key.found:
		return "", secrets.ErrNotFound
	}
	return s.key.value, nil
}

// put adds p, or replaces the provider with its ID.
func put(s *config.Settings, p config.Provider) {
	if i := slices.IndexFunc(s.Providers, func(old config.Provider) bool { return old.ID == p.ID }); i >= 0 {
		s.Providers[i] = p
		return
	}
	s.Providers = append(s.Providers, p)
}

// storedKey is a provider key as it is in the secret store.
type storedKey struct {
	value string
	found bool
}

func (e *Engine) providerKey(id string) (storedKey, error) {
	value, err := e.secrets.Get(secrets.ProviderKey(id))
	if errors.Is(err, secrets.ErrNotFound) {
		return storedKey{}, nil
	}
	if err != nil {
		return storedKey{}, fmt.Errorf("%w: read the API key: %w", ErrKeychain, err)
	}
	return storedKey{value, true}, nil
}

func (e *Engine) setProviderKey(id string, key storedKey) error {
	var err error
	if key.found {
		err = e.secrets.Set(secrets.ProviderKey(id), key.value)
	} else if err = e.secrets.Delete(secrets.ProviderKey(id)); errors.Is(err, secrets.ErrNotFound) {
		err = nil
	}
	if err != nil {
		return fmt.Errorf("%w: store the API key: %w", ErrKeychain, err)
	}
	return nil
}

// reuse returns what an update of p without a key relies on, with the stored key. One
// that was left behind by a removed provider is not used, nor is one given for
// another address.
func (e *Engine) reuse(p config.Provider) (setup, error) {
	s, err := e.setupOf(p.ID)
	if err != nil {
		return setup{}, err
	}
	if s.key.value != "" && (s.moving || s.provider != p) {
		return setup{}, errors.New("enter the API key again: the stored one was given for another address")
	}
	return s, nil
}

// AddProvider checks the key with the provider and saves both. A known ID changes
// that provider; an empty key then means the stored one, unless the preset or the
// address changes. A custom provider may have no key. Nothing is saved if the check
// fails.
func (e *Engine) AddProvider(ctx context.Context, p config.Provider, key string) error {
	p.BaseURL = strings.TrimSuffix(strings.TrimSpace(p.BaseURL), "/")
	if p.Preset != provider.PresetCustom {
		p.BaseURL = "" // not used
	}
	def, err := provider.Resolve(p)
	if err != nil {
		return err
	}
	preview := e.Settings()
	put(&preview, p)
	if err := preview.Validate(); err != nil {
		return err
	}

	key = provider.NormalizeKey(key)
	keep := key == ""
	var kept setup
	if keep {
		if kept, err = e.reuse(p); err != nil {
			return err
		}
		key = kept.key.value
	}
	if key == "" && p.Preset != provider.PresetCustom {
		return fmt.Errorf("%w: it is empty", provider.ErrBadKey)
	}
	if e.localKey != "" && key == e.localKey {
		// With its own address as well, D-Router would call itself without end.
		return errors.New("this is the key of D-Router itself; enter the API key of the provider")
	}
	ctx, cancel := context.WithTimeout(ctx, verifyLimit)
	defer cancel()
	if err := provider.Verify(ctx, e.client, def, key); err != nil {
		return err
	}

	e.edit.Lock()
	defer e.edit.Unlock()
	if keep {
		now, err := e.reuse(p)
		if err != nil {
			return err
		}
		if now != kept {
			return errors.New("the provider was changed at the same time; try again")
		}
	}
	if err := e.saveProvider(p, storedKey{key, true}); err != nil {
		return err
	}
	e.forget(p.ID)
	return nil
}

// saveProvider stores the key and then the settings, or neither. The caller holds
// edit.
func (e *Engine) saveProvider(p config.Provider, key storedKey) error {
	old, err := e.providerKey(p.ID)
	if err != nil {
		return err
	}
	now, found, wasMoving := e.configured(p.ID)
	moves := found && now != p
	if moves {
		e.setMoving(p.ID, true)
	}
	if old != key {
		err = e.setProviderKey(p.ID, key)
	}
	if err == nil {
		if err = e.commit(func(s *config.Settings) { put(s, p) }, p.ID); err == nil {
			return nil
		}
		err = errors.Join(err, e.setProviderKey(p.ID, old))
	}
	if moves && !wasMoving {
		// The mark stays if the new key may still be there: it must not go to the old
		// address.
		if left, readErr := e.providerKey(p.ID); readErr == nil && left == old {
			e.setMoving(p.ID, false)
		}
	}
	return err
}

// Models returns the sorted names of the models that a configured provider offers.
// The errors are those of provider.ListModels.
func (e *Engine) Models(ctx context.Context, providerID string) ([]string, error) {
	s, err := e.setupOf(providerID)
	switch {
	case err != nil:
		return nil, err
	case !s.found:
		return nil, errors.New("this provider is not set up")
	case s.moving:
		return nil, router.ErrProviderChanged
	case s.key.value == "" && s.provider.Preset != provider.PresetCustom:
		return nil, fmt.Errorf("%w: there is none", provider.ErrBadKey)
	}
	def, err := provider.Resolve(s.provider)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, verifyLimit)
	defer cancel()
	return provider.ListModels(ctx, e.client, def, s.key.value)
}

// RemoveProvider removes a provider, its models from all lists, and its key. If the
// key cannot be deleted, it can be called again.
func (e *Engine) RemoveProvider(id string) error {
	e.edit.Lock()
	defer e.edit.Unlock()
	isIt := func(p config.Provider) bool { return p.ID == id }
	if slices.ContainsFunc(e.Settings().Providers, isIt) {
		err := e.commit(func(s *config.Settings) {
			s.Providers = slices.DeleteFunc(s.Providers, isIt)
			for _, list := range []*[]config.ModelRef{&s.Main, &s.Fast, &s.Extra} {
				*list = slices.DeleteFunc(*list, func(r config.ModelRef) bool { return r.Provider == id })
			}
		}, id)
		if err != nil {
			return err
		}
	} else if key, err := e.providerKey(id); err != nil {
		return err
	} else if !key.found {
		return fmt.Errorf("provider %q is not set up", id)
	}
	e.forget(id)
	return e.setProviderKey(id, storedKey{})
}

// SetRoutes replaces the model lists. It takes effect with the next request.
func (e *Engine) SetRoutes(main, fast, extra []config.ModelRef) error {
	for _, list := range [][]config.ModelRef{main, fast, extra} {
		seen := map[config.ModelRef]bool{}
		for _, r := range list {
			if seen[r] {
				return fmt.Errorf("model %q is twice in the same list", r)
			}
			seen[r] = true
		}
	}
	e.edit.Lock()
	defer e.edit.Unlock()
	return e.commit(func(s *config.Settings) {
		s.Main, s.Fast, s.Extra = slices.Clone(main), slices.Clone(fast), slices.Clone(extra)
	})
}
