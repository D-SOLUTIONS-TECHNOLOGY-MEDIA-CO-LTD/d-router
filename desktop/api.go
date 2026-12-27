package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"drouter/internal/config"
	"drouter/internal/engine"
	"drouter/internal/provider"
	"drouter/internal/version"
)

// tryLimit is for the whole trial, which may go through several models.
const tryLimit = 90 * time.Second

// host is what the app needs from the system and from Wails.
type host interface {
	InPlace() bool // the app runs from the Applications folder
	MoveToApplications() error
	Autostart() bool
	SetAutostart(on bool) error
	OpenURL(url string) error
	Language() string // of the system, "vi" or "en"
}

// API is what the interface can call. No method returns an API key or the local key.
// The errors are of type *Problem.
type API struct {
	session *session
	prefs   *prefs
	host    host
}

type View struct {
	Phase     Phase          `json:"phase"`
	Problem   *Problem       `json:"problem"` // why it does not run
	Version   string         `json:"version"`
	Language  string         `json:"language"` // "vi" or "en"
	Port      int            `json:"port"`
	Welcome   bool           `json:"welcome"` // the first steps are still to do
	InPlace   bool           `json:"inPlace"`
	Autostart bool           `json:"autostart"`
	Providers []ProviderView `json:"providers"`
	Main      []ModelView    `json:"main"`
	Fast      []ModelView    `json:"fast"`
	Tools     []ToolView     `json:"tools"`
	Refusal   *RefusalView   `json:"refusal"` // a tool that uses an old key
	Today     TodayView      `json:"today"`
}

type ProviderView struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Preset    string     `json:"preset"`
	BaseURL   string     `json:"baseURL"` // of a custom one
	State     string     `json:"state"`   // "ok" or "check_key"
	LastError *ErrorView `json:"lastError"`
}

type ErrorView struct {
	At     int64  `json:"at"` // milliseconds since 1970
	Model  string `json:"model"`
	Reason string `json:"reason"`
	Status int    `json:"status"`
}

type ModelView struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	State    string `json:"state"` // "ok", "cooldown" or "model_unavailable"
}

type ToolView struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	File      string `json:"file"`
	Installed bool   `json:"installed"`
	Connected bool   `json:"connected"`
	Changed   bool   `json:"changed"`   // somebody else changed our settings in its file
	WrongPort bool   `json:"wrongPort"` // connect it again to repair that
}

type RefusalView struct {
	At   int64  `json:"at"`
	Tool string `json:"tool"` // its ID, or "other"
}

type TodayView struct {
	Requests int `json:"requests"`
	Tokens   int `json:"tokens"`
	Switched int `json:"switched"`
}

type Preset struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	KeyURL string `json:"keyURL"`
}

// ProviderInput has an empty ID for a new provider, and an empty Key to keep the
// stored one.
type ProviderInput struct {
	ID      string `json:"id"`
	Preset  string `json:"preset"`
	BaseURL string `json:"baseURL"`
	Key     string `json:"key"`
}

type ModelList struct {
	Models        []string `json:"models"`
	SuggestedMain string   `json:"suggestedMain"`
	SuggestedFast string   `json:"suggestedFast"`
}

type Preview struct {
	Changes []ChangeView `json:"changes"`
	Notes   []string     `json:"notes"` // "profile", "address left"
}

// ChangeView has an empty Before or After if the setting is absent. Keys are masked.
type ChangeView struct {
	Path   string `json:"path"`
	Before string `json:"before"`
	After  string `json:"after"`
}

type TrialView struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	MS       int64  `json:"ms"`
	Switched bool   `json:"switched"`
}

// View returns everything the interface shows. It does not read the keychain, but
// waits while SetTool does.
func (a *API) View() View {
	phase, err, e := a.session.state()
	saved := a.prefs.get()
	v := View{
		Phase: phase, Problem: problemOf(err), Version: version.Version, Language: a.language(),
		Welcome: saved.Welcome != nil && *saved.Welcome,
		InPlace: a.host.InPlace(), Autostart: a.host.Autostart(),
		Providers: []ProviderView{}, Main: []ModelView{}, Fast: []ModelView{}, Tools: []ToolView{},
	}
	if e == nil {
		return v
	}
	settings, status := e.Settings(), e.Status()
	v.Port = settings.Port
	v.Today = TodayView{status.Requests, status.Tokens, status.Switched}
	if r := status.LastRefusal; r != nil {
		v.Refusal = &RefusalView{r.At.UnixMilli(), r.Tool}
	}
	for _, p := range settings.Providers {
		view := ProviderView{ID: p.ID, Name: p.ID, Preset: p.Preset, BaseURL: p.BaseURL, State: string(status.Providers[p.ID])}
		if def, err := provider.Resolve(p); err == nil && p.Preset != provider.PresetCustom {
			view.Name = def.Name
		}
		if last, ok := status.LastErrors[p.ID]; ok {
			view.LastError = &ErrorView{last.At.UnixMilli(), last.Model, last.Reason, last.Status}
		}
		v.Providers = append(v.Providers, view)
	}
	models := func(refs []config.ModelRef) []ModelView {
		all := []ModelView{}
		for _, r := range refs {
			all = append(all, ModelView{r.Provider, r.Model, string(status.Providers[r.String()])})
		}
		return all
	}
	v.Main, v.Fast = models(settings.Main), models(settings.Fast)
	v.Tools = append(v.Tools, a.tools()...)
	return v
}

func (a *API) tools() (all []ToolView) {
	_, _, e := a.session.state()
	if e == nil {
		return nil
	}
	port := e.Settings().Port
	for _, t := range e.Tools() {
		all = append(all, ToolView{
			ID: t.ID, Name: t.Name, File: t.File, Installed: t.Installed, Connected: t.Connected,
			Changed: t.UserModified, WrongPort: t.Connected && t.Port != port,
		})
	}
	return all
}

func (a *API) language() string {
	if l := a.prefs.get().Language; l != "" {
		return l
	}
	return a.host.Language()
}

// opened is called with the engine before the interface sees it.
func (a *API) opened(e *engine.Engine) {
	if a.prefs.get().Welcome == nil {
		welcome := len(e.Settings().Providers) == 0
		_ = a.prefs.update(func(v *prefValues) { v.Welcome = &welcome })
	}
}

var errNotOpen = fmt.Errorf("%w: the settings are not open", engine.ErrNotRunning)

func (a *API) engine() (*engine.Engine, error) {
	_, err, e := a.session.state()
	switch {
	case e != nil:
		return e, nil
	case err != nil:
		return nil, problemOf(err)
	}
	return nil, problemOf(errNotOpen)
}

// do runs an action that needs the engine.
func (a *API) do(action func(*engine.Engine) error) error {
	e, err := a.engine()
	if err != nil {
		return err
	}
	return asProblem(action(e))
}

// Retry makes another attempt to open the settings and the port.
func (a *API) Retry() error {
	a.session.again()
	return nil
}

// Presets returns the providers that D-Router knows, without the custom one.
func (a *API) Presets() []Preset {
	var all []Preset
	for _, id := range provider.Presets() {
		if def, err := provider.Resolve(config.Provider{ID: id, Preset: id}); err == nil {
			all = append(all, Preset{id, def.Name, def.KeyURL})
		}
	}
	return all
}

// SaveProvider checks the key with the provider and stores both.
func (a *API) SaveProvider(ctx context.Context, p ProviderInput) error {
	if p.ID == "" {
		p.ID = p.Preset
	}
	return a.do(func(e *engine.Engine) error {
		return e.AddProvider(ctx, config.Provider{ID: p.ID, Preset: p.Preset, BaseURL: p.BaseURL}, p.Key)
	})
}

func (a *API) RemoveProvider(id string) error {
	return a.do(func(e *engine.Engine) error { return e.RemoveProvider(id) })
}

func (a *API) RetryProvider(id string) error {
	return a.do(func(e *engine.Engine) error { return e.RetryProvider(id) })
}

// KeyHint returns the last 4 characters of a key. It can wait for the keychain.
func (a *API) KeyHint(id string) (hint string, err error) {
	err = a.do(func(e *engine.Engine) error {
		hint, err = e.KeyHint(id)
		return err
	})
	return hint, err
}

func (a *API) Models(ctx context.Context, id string) (ModelList, error) {
	list := ModelList{Models: []string{}}
	err := a.do(func(e *engine.Engine) error {
		models, err := e.Models(ctx, id)
		if err != nil {
			return err
		}
		list.Models = append(list.Models, models...)
		settings := e.Settings()
		if i := slices.IndexFunc(settings.Providers, func(p config.Provider) bool { return p.ID == id }); i >= 0 {
			list.SuggestedMain, list.SuggestedFast = provider.Suggest(settings.Providers[i].Preset, models)
		}
		return nil
	})
	return list, err
}

// SetRoutes replaces the models that the tools use. It leaves the extra ones alone,
// which only the command line can set.
func (a *API) SetRoutes(main, fast []config.ModelRef) error {
	return a.do(func(e *engine.Engine) error { return e.SetRoutes(main, fast, e.Settings().Extra) })
}

func (a *API) PreviewTool(id string) (Preview, error) {
	p := Preview{Changes: []ChangeView{}, Notes: []string{}}
	err := a.do(func(e *engine.Engine) error {
		changes, notes, err := e.PreviewTool(id)
		for _, c := range changes {
			p.Changes = append(p.Changes, ChangeView{c.Path, c.Before, c.After})
		}
		for _, n := range notes {
			p.Notes = append(p.Notes, string(n))
		}
		return err
	})
	return p, err
}

// SetTool connects or disconnects a tool. When it disconnects, the problems
// originals_lost and credentials_withheld mean that this was done, with a flaw.
func (a *API) SetTool(id string, connected bool) error {
	return a.do(func(e *engine.Engine) error {
		if !connected {
			return e.DisconnectTool(id)
		}
		if !a.host.InPlace() {
			return errNotInPlace // the tool would depend on an app that is gone with its disk image
		}
		return e.ConnectTool(id)
	})
}

// Try sends a short question to the main models, as a tool would.
func (a *API) Try(ctx context.Context) (TrialView, error) {
	ctx, cancel := context.WithTimeout(ctx, tryLimit)
	defer cancel()
	var v TrialView
	err := a.do(func(e *engine.Engine) error {
		t, err := e.Try(ctx)
		if err == nil {
			v = TrialView{t.Ref.Provider, t.Ref.Model, t.Duration.Milliseconds(), t.Switched}
		}
		return err
	})
	return v, err
}

func (a *API) SetPaused(paused bool) error {
	return a.do(func(e *engine.Engine) error {
		e.SetPaused(paused)
		return nil
	})
}

func (a *API) SetAutostart(on bool) error {
	if on && !a.host.InPlace() {
		return asProblem(errNotInPlace)
	}
	defer a.session.touch()
	return asProblem(a.host.SetAutostart(on))
}

func (a *API) SetLanguage(language string) error {
	if !knownLanguage(language) {
		return asProblem(errors.New("unknown language"))
	}
	defer a.session.touch()
	return asProblem(a.prefs.update(func(v *prefValues) { v.Language = language }))
}

// FinishWelcome ends the first steps.
func (a *API) FinishWelcome() error {
	defer a.session.touch()
	done := false
	return asProblem(a.prefs.update(func(v *prefValues) { v.Welcome = &done }))
}

// MoveToApplications does not return if it succeeds: the app starts again from there.
func (a *API) MoveToApplications() error { return asProblem(a.host.MoveToApplications()) }

// OpenKeyPage opens the page where a provider gives out API keys, in the browser.
func (a *API) OpenKeyPage(preset string) error {
	def, err := provider.Resolve(config.Provider{ID: preset, Preset: preset})
	if err != nil || !strings.HasPrefix(def.KeyURL, "https://") {
		return asProblem(errors.New("there is no page for this provider"))
	}
	return asProblem(a.host.OpenURL(def.KeyURL))
}
