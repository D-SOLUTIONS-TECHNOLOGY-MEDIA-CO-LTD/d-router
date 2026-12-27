package main

import (
	_ "embed"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

// appID is the bundle identifier as well.
const appID = "vn.dsolutions.drouter"

// toolEvent has the ID of a tool that the window shall offer to connect.
const toolEvent = "tool"

//go:embed build/menubar.png
var menuBarIcon []byte

// wailsDesktop is the window, the icon in the menu bar and the dialogs.
type wailsDesktop struct {
	app    *application.App
	window *application.WebviewWindow
	menu   *application.Menu

	mu    sync.Mutex
	shown []menuItem // what menu has
}

// singleInstance makes a second start show the window of the first.
func (d *wailsDesktop) singleInstance() *application.SingleInstanceOptions {
	return &application.SingleInstanceOptions{
		UniqueID: appID, OnSecondInstanceLaunch: func(application.SecondInstanceData) { d.show() },
	}
}

// start is called before the app runs.
func (d *wailsDesktop) start() {
	watchLaunch()
	menu := d.app.NewMenu() // the standard one can also reload the page
	menu.AddRole(application.AppMenu)
	menu.AddRole(application.EditMenu) // without it, Cmd+V does not work
	menu.AddRole(application.WindowMenu)
	d.app.Menu.Set(menu)

	d.window.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		e.Cancel()
		d.window.Hide()
		showInDock(false)
	})
	d.app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		if application.InvokeSyncWithResult(launchedAtLogin) {
			return
		}
		// Wails handles the same event at the same time: it takes the Dock icon away and
		// then reads the screens. An earlier show would lose the icon and the focus.
		for end := time.Now().Add(2 * time.Second); len(d.app.Screen.GetAll()) == 0 && time.Now().Before(end); {
			time.Sleep(10 * time.Millisecond)
		}
		d.show()
	})
	d.app.Event.OnApplicationEvent(events.Mac.ApplicationShouldHandleReopen, func(*application.ApplicationEvent) { d.show() })

	d.menu = d.app.NewMenu()
	tray := d.app.SystemTray.New()
	tray.SetTemplateIcon(menuBarIcon)
	tray.SetTooltip(appName)
	tray.SetMenu(d.menu)
}

func (d *wailsDesktop) show() {
	showInDock(true)
	d.window.Show()
	d.window.Focus()
}

func (d *wailsDesktop) showTool(id string) {
	d.show()
	d.app.Event.Emit(toolEvent, id)
}

func (d *wailsDesktop) quit() { d.app.Quit() }

// ask shows a dialog and returns the number of the button. The first one is the default,
// the last one is for the Escape key.
func (d *wailsDesktop) ask(title, text string, buttons ...string) int {
	showInDock(true) // so that the dialog comes to the front
	answer := make(chan int, 1)
	dialog := d.app.Dialog.Question().SetTitle(title).SetMessage(text)
	for i, label := range slices.Backward(buttons) { // Wails reverses them
		b := dialog.AddButton(label).OnClick(func() { answer <- i })
		switch i {
		case 0:
			b.SetAsDefault()
		case len(buttons) - 1:
			b.SetAsCancel()
		}
	}
	dialog.Show()
	i := <-answer
	if !d.window.IsVisible() {
		showInDock(false)
	}
	return i
}

// setMenu replaces the menu if it changes, or always if force is set: a click on a radio
// item has moved its mark already.
func (d *wailsDesktop) setMenu(items []menuItem, do func(menuItem), force bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !force && reflect.DeepEqual(items, d.shown) {
		return
	}
	d.shown = items
	application.InvokeSync(func() {
		d.menu.Clear()
		fillMenu(d.menu, items, do)
		d.menu.Update()
	})
}

func fillMenu(menu *application.Menu, items []menuItem, do func(menuItem)) {
	for _, i := range items {
		click := func(*application.Context) { go do(i) }
		switch {
		case i.Label == "":
			menu.AddSeparator()
		case len(i.Items) > 0:
			fillMenu(menu.AddSubmenu(i.Label), i.Items, do)
		case i.Tool != "":
			menu.AddRadio(i.Label, i.Checked).OnClick(click)
		default:
			menu.Add(i.Label).SetEnabled(i.Do != doNothing).OnClick(click)
		}
	}
}
