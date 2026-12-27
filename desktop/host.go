package main

import (
	"errors"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// system is the host of the real app.
type system struct {
	app *application.App
}

func (s *system) InPlace() bool             { return true }
func (s *system) MoveToApplications() error { return errors.New("not supported") }
func (s *system) OpenURL(url string) error  { return s.app.Browser.OpenURL(url) }
func (s *system) Language() string          { return systemLanguage() }

func (s *system) Autostart() bool {
	on, err := s.app.Autostart.IsEnabled()
	return err == nil && on
}

func (s *system) SetAutostart(on bool) error {
	if on {
		return s.app.Autostart.Enable()
	}
	return s.app.Autostart.Disable()
}
