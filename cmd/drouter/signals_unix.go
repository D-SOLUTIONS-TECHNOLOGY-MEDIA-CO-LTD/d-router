//go:build unix

package main

import (
	"os"
	"os/signal"
	"syscall"
)

// stopSignals end the program in an orderly way. A hangup comes when the terminal is
// closed; nohup makes the program ignore it, and that stays so.
func stopSignals() []os.Signal {
	all := []os.Signal{os.Interrupt, syscall.SIGTERM}
	if !signal.Ignored(syscall.SIGHUP) {
		all = append(all, syscall.SIGHUP)
	}
	return all
}

// ignoreBrokenPipe keeps a write to a closed stdout or stderr from ending the program.
func ignoreBrokenPipe() { signal.Ignore(syscall.SIGPIPE) }
