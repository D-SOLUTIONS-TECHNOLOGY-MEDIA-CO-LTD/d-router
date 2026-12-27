package main

import (
	"context"
	"net"
	"strconv"
	"syscall"
	"testing"
	"time"
)

// If the server ends by itself, so does the program, with an error.
func TestServerFailure(t *testing.T) {
	c := newCLI(t)
	c.setUp()
	port := freePort(t)
	c.ok("port", port)
	c.ok("tool", "connect", "codex")
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	done := make(chan result, 1)
	go func() { done <- c.runWith(ctx, "", "serve") }()
	for !(&app{ctx: ctx}).running(atoi(t, port)) {
		select {
		case r := <-done:
			t.Fatalf("serve does not answer: %+v", r)
		case <-time.After(10 * time.Millisecond):
		}
	}
	// Break the listening socket under the server.
	broken := false
	for fd := 3; fd < 256; fd++ {
		listening, err := syscall.GetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_ACCEPTCONN)
		if err != nil || listening == 0 {
			continue
		}
		name, _ := syscall.Getsockname(fd)
		if a, ok := name.(*syscall.SockaddrInet4); ok && a.Port == atoi(t, port) && net.IP(a.Addr[:]).IsLoopback() {
			broken = syscall.Shutdown(fd, syscall.SHUT_RDWR) == nil
		}
	}
	if !broken {
		t.Fatal("the socket was not found")
	}
	r := <-done
	c.fails(1, r, "stopped by itself", "--secrets dev serve")
	c.contains(r.out, "Codex CLI still points to D-Router")
	c.ok("port", port) // the data directory is free again
}

func atoi(t *testing.T, s string) int {
	t.Helper()
	n, err := strconv.Atoi(s)
	if err != nil {
		t.Fatal(err)
	}
	return n
}
