// Command m0 is a throwaway app that tries the parts of Wails that D-Router needs.
package main

import (
	"embed"
	"encoding/base64"
	"log"
	"os"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"github.com/wailsapp/wails/v3/pkg/icons"
	"github.com/wailsapp/wails/v3/pkg/services/dock"
	"github.com/wailsapp/wails/v3/pkg/updater"
	"github.com/wailsapp/wails/v3/pkg/updater/providers/endpoint"
)

//go:embed assets
var assets embed.FS

// Set by check/build.sh.
var (
	version   = "0.0.0"
	publicKey string // base64 of the DER form
	broken    string // not empty: exit at once
)

func main() {
	if broken != "" {
		os.Exit(1)
	}
	key, err := base64.StdEncoding.DecodeString(publicKey)
	if err != nil {
		log.Fatal(err)
	}
	a := &actions{dock: dock.New()}
	// In the updater's helper process, New does not return.
	a.app = application.New(application.Options{
		Name:     "D-Router M0",
		Assets:   application.AssetOptions{Handler: application.BundledAssetFileServer(assets)},
		Services: []application.Service{application.NewService(a.dock)},
		Mac:      application.MacOptions{ActivationPolicy: application.ActivationPolicyAccessory},
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID: "vn.dsolutions.drouter.m0",
			OnSecondInstanceLaunch: func(application.SecondInstanceData) {
				a.launches.Add(1)
				a.show()
			},
		},
	})
	watchLaunch()

	a.win = a.app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title: "D-Router M0", Width: 640, Height: 420, Hidden: true, URL: "/",
	})
	a.win.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		e.Cancel()
		a.hide()
	})
	a.app.Event.OnApplicationEvent(events.Mac.ApplicationShouldHandleReopen, func(*application.ApplicationEvent) { a.show() })

	source, err := endpoint.New(endpoint.Config{URL: "http://127.0.0.1:8099/manifest.json"})
	if err != nil {
		log.Fatal(err)
	}
	if err := a.app.Updater.Init(updater.Config{
		CurrentVersion: version, PublicKey: key,
		Providers: []updater.Provider{source}, Window: updater.WindowNone,
	}); err != nil {
		log.Fatal(err)
	}

	menu := a.app.NewMenu()
	add := func(label string, do func()) {
		menu.Add(label).OnClick(func(*application.Context) { do() })
	}
	add("Mở", a.show)
	add("Bật tự chạy", func() { a.note(a.app.Autostart.Enable()) })
	add("Tắt tự chạy", func() { a.note(a.app.Autostart.Disable()) })
	add("Cập nhật", a.update)
	menu.AddSeparator()
	add("Thoát", a.app.Quit)
	tray := a.app.SystemTray.New()
	tray.SetTemplateIcon(icons.SystrayMacTemplate)
	tray.SetMenu(menu)

	go a.serve()
	if err := a.app.Run(); err != nil {
		log.Fatal(err)
	}
}
