package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
)

const prefsName = "desktop.json"

// prefs are the settings of the app itself, which the command line does not need.
type prefs struct {
	path   string
	mu     sync.Mutex
	values prefValues
}

type prefValues struct {
	Language string `json:"language,omitempty"` // empty: that of the system
	Welcome  *bool  `json:"welcome,omitempty"`  // whether the first steps are still to do; nil: not known
}

// loadPrefs takes a missing or broken file as empty.
func loadPrefs(dir string) *prefs {
	p := &prefs{path: filepath.Join(dir, prefsName)}
	if b, err := os.ReadFile(p.path); err == nil && json.Unmarshal(b, &p.values) != nil {
		p.values = prefValues{}
	}
	if !knownLanguage(p.values.Language) {
		p.values.Language = ""
	}
	return p
}

func (p *prefs) get() prefValues {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.values
}

// update saves the change; it also holds for this run if that fails.
func (p *prefs) update(change func(*prefValues)) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	change(&p.values)
	b, err := json.Marshal(p.values)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p.path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(p.path), prefsName+".*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // fails after the rename
	_, err = f.Write(b)
	if err2 := f.Close(); err == nil {
		err = err2
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), p.path)
}

func knownLanguage(l string) bool { return l == "vi" || l == "en" }
