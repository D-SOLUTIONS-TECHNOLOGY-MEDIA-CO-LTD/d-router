package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"sync"
	"sync/atomic"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/services/dock"
)

// actions is what the menu and the control server can do.
type actions struct {
	app      *application.App
	win      *application.WebviewWindow
	dock     *dock.DockService
	launches atomic.Int64

	mu      sync.Mutex
	lastErr string
}

func (a *actions) show() {
	a.dock.ShowAppIcon()
	a.win.Show()
	a.win.Focus()
}

func (a *actions) hide() {
	a.win.Hide()
	a.dock.HideAppIcon()
}

func (a *actions) note(err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.lastErr = ""
	if err != nil {
		a.lastErr = err.Error()
		log.Print(err)
	}
}

func (a *actions) update() {
	ctx := context.Background()
	release, err := a.app.Updater.Check(ctx)
	if err == nil && release == nil {
		err = errors.New("no update")
	}
	if err == nil {
		err = a.app.Updater.DownloadAndInstall(ctx)
	}
	if err == nil {
		err = a.app.Updater.Restart(ctx)
	}
	a.note(err)
}

type state struct {
	Version           string `json:"version"`
	PID               int    `json:"pid"`
	WindowVisible     bool   `json:"windowVisible"`
	DockVisible       bool   `json:"dockVisible"`
	Launches          int64  `json:"launches"`
	AtLogin           *bool  `json:"atLogin"` // null: not known
	Autostart         bool   `json:"autostart"`
	AutostartStrategy string `json:"autostartStrategy"`
	AutostartError    string `json:"autostartError"`
	Path              string `json:"path"`
	Updater           string `json:"updater"`
	LastError         string `json:"lastError"`
}

func (a *actions) state() state {
	s := state{Version: version, PID: os.Getpid(), WindowVisible: a.win.IsVisible(), DockVisible: dockVisible(),
		Launches: a.launches.Load(), AtLogin: launchedAtLogin(), Updater: fmt.Sprint(a.app.Updater.State())}
	s.Path, _ = os.Executable()
	if auto, err := a.app.Autostart.Status(); err != nil {
		s.AutostartError = err.Error()
	} else {
		s.Autostart, s.AutostartStrategy = auto.Enabled, string(auto.Strategy)
	}
	a.mu.Lock()
	s.LastError = a.lastErr
	a.mu.Unlock()
	return s
}
