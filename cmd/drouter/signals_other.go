//go:build !unix

package main

import (
	"os"
	"syscall"
)

// stopSignals end the program in an orderly way. On Windows, closing the console window
// arrives as SIGTERM.
func stopSignals() []os.Signal { return []os.Signal{os.Interrupt, syscall.SIGTERM} }

func ignoreBrokenPipe() {}
