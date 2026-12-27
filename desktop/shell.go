package main

import (
	"fmt"
	"strings"
	"sync/atomic"
)

// desktop is what the shell needs from Wails.
type desktop interface {
	show()
	showTool(id string) // the window asks whether to connect it
	ask(title, text string, buttons ...string) int
	quit() // calls shouldQuit
}

// shell is the app outside of its window: the menu in the menu bar and quitting.
type shell struct {
	desktop
	language  func() string
	tools     func() []ToolView
	setTool   func(id string, connected bool) error
	setPaused func(bool) error

	known   atomic.Pointer[[]ToolView] // from the last View
	leaving atomic.Bool                // nothing is left to ask
	asking  atomic.Bool
}

type choice int

const (
	quitNow choice = iota
	askFirst
)

// quitChoice is called when the app shall quit. systemQuit: the user logs out or shuts
// the computer down.
func quitChoice(connected []string, systemQuit bool) choice {
	if len(connected) == 0 || systemQuit {
		return quitNow
	}
	return askFirst
}

// saw keeps what the main thread needs to know.
func (s *shell) saw(v View) { s.known.Store(&v.Tools) }

func (s *shell) connected() []ToolView { return onlyConnected(s.tools()) }

func onlyConnected(tools []ToolView) (all []ToolView) {
	for _, t := range tools {
		if t.Connected {
			all = append(all, t)
		}
	}
	return all
}

func names(tools []ToolView) (all []string) {
	for _, t := range tools {
		all = append(all, t.Name)
	}
	return all
}

// shouldQuit runs on the main thread, so it must not wait for a dialog, and not read the
// files of the tools: that can wait for the keychain.
func (s *shell) shouldQuit(systemQuit bool) bool {
	if s.leaving.Load() {
		return true
	}
	var known []string
	if all := s.known.Load(); all != nil {
		known = names(onlyConnected(*all))
	}
	if quitChoice(known, systemQuit) == quitNow {
		return true
	}
	if s.asking.CompareAndSwap(false, true) {
		go func() {
			defer s.asking.Store(false)
			s.askQuit()
		}()
	}
	return false
}

// leave quits without a question.
func (s *shell) leave() {
	s.leaving.Store(true)
	s.quit()
}

func (s *shell) askQuit() {
	x := textsOf(s.language())
	tools := s.connected()
	if len(tools) == 0 { // since the last View
		s.leave()
		return
	}
	switch s.ask(x.quitTitle, fmt.Sprintf(x.quitText, strings.Join(names(tools), ", ")), x.quitDisconnect, x.quitAnyway, x.stay) {
	case 0:
		var failed, flawed []string
		for _, t := range tools {
			switch done, err := s.disconnect(t.ID); {
			case !done:
				failed = append(failed, t.Name+": "+err.Error())
			case err != nil:
				flawed = append(flawed, t.Name)
			}
		}
		if len(failed) > 0 {
			s.ask(x.notDisconnected, strings.Join(failed, "\n"), x.stay)
			return
		}
		if len(flawed) > 0 {
			s.ask(x.flawTitle, fmt.Sprintf(x.flawText, strings.Join(flawed, ", ")), x.quit)
		}
		s.leave()
	case 1:
		s.leave()
	}
}

// disconnect reports true and an error if it was done with a flaw.
func (s *shell) disconnect(id string) (done bool, err error) {
	err = s.setTool(id, false)
	if err == nil {
		return true, nil
	}
	code := problemOf(err).Code
	return code == "originals_lost" || code == "credentials_withheld", err
}

type action int

const (
	doNothing action = iota
	doOpen
	doPause
	doResume
	doConnect
	doDisconnect
	doQuit
)

// menuItem without a label is a line, one with Items a submenu. The items of a submenu
// exclude each other.
type menuItem struct {
	Label   string
	Checked bool
	Do      action
	Tool    string
	Items   []menuItem
}

func menuOf(v View) []menuItem {
	x := textsOf(v.Language)
	status := x.phases[v.Phase]
	if v.Phase == PhaseRunning && len(v.Main) == 0 {
		status = x.noModel
	}
	if v.Phase == PhaseFailed && v.Problem != nil && v.Problem.Code == "keychain" {
		status = x.keychain
	}
	menu := []menuItem{{Label: status}, {}, {Label: x.open, Do: doOpen}}
	switch v.Phase {
	case PhaseRunning:
		menu = append(menu, menuItem{Label: x.pause, Do: doPause})
	case PhasePaused:
		menu = append(menu, menuItem{Label: x.resume, Do: doResume})
	}
	menu = append(menu, menuItem{})
	tools := 0
	for _, t := range v.Tools {
		if !t.Installed && !t.Connected {
			continue
		}
		tools++
		own, router := menuItem{Label: x.own, Checked: !t.Connected, Tool: t.ID}, menuItem{Label: appName, Checked: t.Connected, Tool: t.ID}
		if t.Connected {
			own.Do = doDisconnect
		} else {
			router.Do = doConnect
		}
		menu = append(menu, menuItem{Label: t.Name, Items: []menuItem{own, router}})
	}
	if tools > 0 {
		menu = append(menu, menuItem{})
	}
	return append(menu, menuItem{Label: x.quit, Do: doQuit})
}

// do runs an item of the menu. It can wait for a dialog.
func (s *shell) do(i menuItem) {
	switch i.Do {
	case doOpen:
		s.show()
	case doPause, doResume:
		_ = s.setPaused(i.Do == doPause) // fails only while the engine is not open
	case doConnect:
		s.showTool(i.Tool)
	case doDisconnect:
		x, name := textsOf(s.language()), i.Tool
		for _, t := range s.tools() {
			if t.ID == i.Tool {
				name = t.Name
			}
		}
		switch done, err := s.disconnect(i.Tool); {
		case !done:
			s.ask(x.notDisconnected, name+": "+err.Error(), x.ok)
		case err != nil:
			s.ask(x.flawTitle, fmt.Sprintf(x.flawText, name), x.ok)
		default:
			s.ask(fmt.Sprintf(x.disconnected, name), fmt.Sprintf(x.restart, name), x.ok)
		}
	case doQuit:
		s.quit()
	}
}
