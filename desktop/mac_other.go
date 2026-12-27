//go:build !darwin || purego || server

package main

import (
	"os"
	"strings"
)

func watchLaunch()          {}
func launchedAtLogin() bool { return false }
func quitBySystem() bool    { return false }
func showInDock(bool)       {}
func setServing(bool)       {}

func systemLanguage() string {
	if strings.HasPrefix(os.Getenv("LANG"), "vi") {
		return "vi"
	}
	return "en"
}
