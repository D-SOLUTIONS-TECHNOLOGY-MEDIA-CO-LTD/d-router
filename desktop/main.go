// Command desktop is the D-Router app.
package main

import (
	"embed"
	"log"
	"log/slog"
	"net/http"
	"os"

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

	sys := &system{}
	api := &API{prefs: loadPrefs(dir), host: sys}
	app := application.New(application.Options{
		Name:     appName,
		Services: []application.Service{application.NewService(api)},
		Assets: application.AssetOptions{
			Handler:        application.BundledAssetFileServer(assets),
			Middleware:     withPolicy,
			DisableLogging: true,
		},
		LogLevel: slog.LevelWarn,
	})
	sys.app = app
	app.Window.NewWithOptions(application.WebviewWindowOptions{Title: appName, Width: 880, Height: 640, URL: "/"})

	logger := slog.New(slog.NewTextHandler(openLog(dir), nil))
	api.session = startSession(func() (*engine.Engine, error) {
		return engine.Open(engine.Options{DataDir: dir, Secrets: keys, Tools: toolconfig.New(home, keys, dir), Log: logger})
	}, api.opened, func() { app.Event.Emit(changedEvent) })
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
