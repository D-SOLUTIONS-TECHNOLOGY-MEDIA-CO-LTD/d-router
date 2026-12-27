//go:build !darwin || purego || server

package main

import (
	"os"
	"strings"
)

func systemLanguage() string {
	if strings.HasPrefix(os.Getenv("LANG"), "vi") {
		return "vi"
	}
	return "en"
}
