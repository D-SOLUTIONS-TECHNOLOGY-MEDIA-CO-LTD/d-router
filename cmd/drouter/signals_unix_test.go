//go:build unix

package main

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Closing the terminal: a hangup, maybe two, and nobody who reads the output.
func TestHangup(t *testing.T) {
	c := newCLI(t)
	c.setUp()
	port := freePort(t)
	c.ok("port", port)
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	logs := filepath.Join(t.TempDir(), "log")
	for _, broken := range []bool{false, true} {
		cmd := exec.Command(os.Args[0], c.args([]string{"serve"})...)
		cmd.Env = append(os.Environ(), "DROUTER_TEST_RUN_MAIN=1")
		if broken {
			cmd.Stdout, cmd.Stderr = w, w
		} else {
			f, err := os.Create(logs)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			cmd.Stdout, cmd.Stderr = f, f
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { cmd.Process.Kill() })
		for end := time.Now().Add(10 * time.Second); !strings.Contains(c.ok("status"), "running at"); time.Sleep(20 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("serve does not answer")
			}
		}
		if broken {
			r.Close()
			w.Close()
		}
		// The server waits for this connection, so the second one comes while it stops.
		busy, err := net.Dial("tcp4", "127.0.0.1:"+port)
		if err != nil {
			t.Fatal(err)
		}
		defer busy.Close()
		if err := cmd.Process.Signal(syscall.SIGHUP); err != nil {
			t.Fatal(err)
		}
		for end := time.Now().Add(10 * time.Second); strings.Contains(c.ok("status"), "running at"); time.Sleep(20 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("serve goes on")
			}
		}
		if err := cmd.Process.Signal(syscall.SIGHUP); err != nil {
			t.Fatal(err)
		}
		time.Sleep(50 * time.Millisecond)
		busy.Close()
		if err := cmd.Wait(); err != nil {
			t.Errorf("output closed %v: %v", broken, err)
		}
	}
	c.contains(c.read(logs), "Stopping", "server stopped")
}

// Under nohup the program goes on.
func TestHangupIgnored(t *testing.T) {
	c := newCLI(t)
	c.ok("port", freePort(t))
	args := append([]string{"-c", `trap "" HUP; exec "$0" "$@"`, os.Args[0]}, c.args([]string{"serve"})...)
	cmd := exec.Command("/bin/sh", args...)
	cmd.Env = append(os.Environ(), "DROUTER_TEST_RUN_MAIN=1")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	if _, err := out.Read(make([]byte, 100)); err != nil {
		t.Fatal(err)
	}
	cmd.Process.Signal(syscall.SIGHUP)
	time.Sleep(200 * time.Millisecond)
	c.contains(c.ok("status"), "running at")
}

// A command from a hint gets the path as it is.
func TestQuoted(t *testing.T) {
	for _, path := range []string{
		"/usr/local/bin/drouter", "/a b/c", "it's", "''", `"$HOME"`, "`id`", `back\slash`, "$(id)", "a;b|c&d", "*?[x]", "~/x", "#x",
		"line\nbreak", "Dữ liệu", "!!", "a=b", "",
	} {
		out, err := exec.Command("/bin/sh", "-c", "printf %s "+quoted(path)).Output()
		if err != nil || string(out) != path {
			t.Errorf("%q became %q as %s, %v", path, out, quoted(path), err)
		}
	}
	if got := quoted("/usr/local/bin/drouter-1.0"); strings.Contains(got, "'") {
		t.Errorf("%s needs no quotes", got)
	}
}
