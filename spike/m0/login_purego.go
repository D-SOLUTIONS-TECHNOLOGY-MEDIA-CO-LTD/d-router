//go:build purego

// Only so that the rest can be compiled on Linux.
package main

func watchLaunch()           {}
func launchedAtLogin() *bool { return nil }
func dockVisible() bool      { return false }
