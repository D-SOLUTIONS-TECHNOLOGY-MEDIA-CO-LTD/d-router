// Package version holds the version of the program.
package version

// Version is set by the release build with -ldflags "-X drouter/internal/version.Version=...".
var Version = "dev"

// UserAgent is how the program names itself to providers.
func UserAgent() string { return "D-Router/" + Version }
