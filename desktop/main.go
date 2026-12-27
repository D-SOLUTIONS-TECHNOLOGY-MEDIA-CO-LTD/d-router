// Command desktop is the D-Router app.
package main

import (
	"embed"
	"log"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"github.com/wailsapp/wails/v3/pkg/application"

	"drouter/internal/engine"
	"drouter/internal/toolconfig"
)

const (
	appName = "D-Router"

	// changedEvent tells the interface to call View again.
	changedEvent = "changed"

	contentPolicy = "default-src 'self'; style-src 'self' 'unsafe-inline'"
)

//go:embed all:web/dist
var assets embed.FS

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	dir, keys, err := storage()
	if err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}

	sys, desk := newSystem(), &wailsDesktop{}
	api := &API{prefs: loadPrefs(dir), host: sys}
	sh := &shell{desktop: desk, language: api.language, tools: api.tools, setTool: api.SetTool, setPaused: api.SetPaused}
	sys.leave = sh.leave
	options := application.Options{
		Name:     appName,
		Services: []application.Service{application.NewService(api)},
		Assets: application.AssetOptions{
			Handler:        application.BundledAssetFileServer(assets),
			Middleware:     withPolicy,
			DisableLogging: true,
		},
		LogLevel:   slog.LevelWarn, // at Debug, Wails logs the API keys that the interface sends
		Mac:        application.MacOptions{ActivationPolicy: application.ActivationPolicyAccessory},
		ShouldQuit: func() bool { return sh.shouldQuit(quitBySystem()) },
		OnShutdown: func() { api.session.close() }, // on macOS, Run does not return
	}
	if !inBrowser {
		options.DisableDefaultSignalHandler = true     // it asks as if the user had quit
		options.SingleInstance = desk.singleInstance() // ends a second process in New
	}
	app := application.New(options)
	sys.app, desk.app = app, app
	desk.window = app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title: appName, Width: 880, Height: 640, MinWidth: 560, MinHeight: 480, URL: "/", Hidden: true,
		BackgroundColour: application.NewRGB(250, 250, 247),
		Mac:              application.MacWindow{Appearance: application.NSAppearanceNameAqua}, // the interface has no dark colours
	})
	if !inBrowser {
		desk.start()
		stop := make(chan os.Signal, 1)
		signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
		go func() {
			<-stop
			sh.leave()
		}()
	}

	var update func(force bool)
	update = func(force bool) {
		v := api.View()
		sh.saw(v)
		setServing(v.Phase == PhaseRunning)
		desk.setMenu(menuOf(v), func(i menuItem) {
			sh.do(i)
			update(true)
		}, force)
	}
	ready := make(chan struct{}) // closed when api can be used
	logger := slog.New(slog.NewTextHandler(openLog(dir), nil))
	api.session = startSession(func() (*engine.Engine, error) {
		return engine.Open(engine.Options{DataDir: dir, Secrets: keys, Tools: toolconfig.New(home, keys, dir), Log: logger})
	}, api.opened, func() {
		app.Event.Emit(changedEvent)
		if !inBrowser {
			<-ready
			update(false)
		}
	})
	close(ready)
	defer api.session.close()
	return app.Run()
}

// withPolicy lets the interface load nothing from elsewhere.
func withPolicy(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", contentPolicy)
		next.ServeHTTP(w, r)
	})
}
