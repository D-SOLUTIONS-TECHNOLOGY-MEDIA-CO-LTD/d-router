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

// commit changes the settings if the result is valid and can be saved. The caller
// holds edit.
func (e *Engine) commit(change func(*config.Settings)) error {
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
	return nil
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
		return storedKey{}, fmt.Errorf("read the API key: %w", err)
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
		return fmt.Errorf("store the API key: %w", err)
	}
	return nil
}

// AddProvider checks the key with the provider and saves both. A known ID changes
// that provider; an empty key then means the stored one. A custom provider may have
// no key. Nothing is saved if the check fails.
func (e *Engine) AddProvider(ctx context.Context, p config.Provider, key string) error {
	p.BaseURL = strings.TrimSpace(p.BaseURL)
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

	before, err := e.providerKey(p.ID)
	if err != nil {
		return err
	}
	key = provider.NormalizeKey(key)
	keep := key == ""
	if keep {
		key = before.value
	}
	if key == "" && p.Preset != provider.PresetCustom {
		return fmt.Errorf("%w: it is empty", provider.ErrBadKey)
	}
	ctx, cancel := context.WithTimeout(ctx, verifyLimit)
	defer cancel()
	if err := provider.Verify(ctx, e.client, def, key); err != nil {
		return err
	}

	e.edit.Lock()
	defer e.edit.Unlock()
	old, err := e.providerKey(p.ID)
	if err != nil {
		return err
	}
	if keep && old != before {
		return errors.New("the API key was changed at the same time; try again")
	}
	if checked := (storedKey{key, true}); old != checked {
		if err := e.setProviderKey(p.ID, checked); err != nil {
			return err
		}
	}
	if err := e.commit(func(s *config.Settings) { put(s, p) }); err != nil {
		return errors.Join(err, e.setProviderKey(p.ID, old))
	}
	e.router.Reset(p.ID)
	return nil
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
		})
		if err != nil {
			return err
		}
	} else if key, err := e.providerKey(id); err != nil {
		return err
	} else if !key.found {
		return fmt.Errorf("provider %q is not set up", id)
	}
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
