package main

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// system is the host of the real app.
type system struct {
	app        *application.App
	executable string
	leave      func()
}

func newSystem() *system {
	path, _ := os.Executable()
	return &system{executable: path}
}

func (s *system) InPlace() bool            { return inPlace(s.executable) }
func (s *system) OpenURL(url string) error { return s.app.Browser.OpenURL(url) }
func (s *system) Language() string         { return systemLanguage() }

func (s *system) MoveToApplications() error {
	bundle := bundleOf(s.executable)
	if bundle == "" {
		return errors.New("this is not an app bundle")
	}
	dest := filepath.Join(applications, appName+".app")
	if err := moveToApplications(bundle, dest); err != nil {
		return err
	}
	if err := openAfterExit(dest); err != nil {
		return err
	}
	s.leave()
	return nil
}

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
