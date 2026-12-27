package engine

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func serve(t *testing.T, h http.Handler) string {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return s.URL
}

// freePort returns a port that nothing listens on, and that Validate accepts.
func freePort(t *testing.T) int {
	t.Helper()
	ln, err := listen(0)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func realPorts(h *hooks) { h.listen = listen }

func TestStart(t *testing.T) {
	f := newFixture(t)
	f.start()
	host, _, _ := net.SplitHostPort(f.address())
	if host != "127.0.0.1" {
		t.Errorf("listening on %s", host)
	}
	if f.Start() == nil {
		t.Error("started twice")
	}
	f.stop()
	f.stop() // not an error
	f.start()
	f.add("up", upstream(t, answer))
	if status, _ := f.send(f.request(chatRequest)); status != 503 { // no model yet
		t.Errorf("status %d", status)
	}
	f.route("up/m")
	if status, body := f.send(f.request(chatRequest)); status != 200 {
		t.Errorf("a new route is not used: %d %s", status, body)
	}
}

func TestPortBusy(t *testing.T) {
	f := newFixture(t, realPorts)
	taken, err := listen(0)
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	_, port, _ := net.SplitHostPort(taken.Addr().String())
	busy := taken.Addr().(*net.TCPAddr).Port

	if err := f.SetPort(busy); err != nil { // only saved
		t.Fatal(err)
	}
	err = f.Start()
	if wantErr(t, err, ErrPortBusy); !strings.Contains(err.Error(), port) {
		t.Errorf("no port in %q", err)
	}
	if f.Status().Running {
		t.Error("running")
	}

	free := freePort(t)
	if err := f.SetPort(free); err != nil {
		t.Fatal(err)
	}
	f.start()
	wantErr(t, f.SetPort(busy), ErrPortBusy)
	if f.SetPort(80) == nil {
		t.Error("port 80 was accepted")
	}
	if s := f.Status(); !s.Running || s.Port != free {
		t.Errorf("status %+v", s)
	}
	if status, _ := f.send(f.request(chatRequest)); status != 503 {
		t.Errorf("status %d on the old port", status)
	}
}

// waiting is a provider that sends one event and the rest once released.
func waiting() (h http.HandlerFunc, release func(), cancelled chan bool) {
	next := make(chan bool)
	cancelled = make(chan bool, 1)
	return func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, chunkText)
		http.NewResponseController(w).Flush()
		select {
		case <-next:
			io.WriteString(w, chunkEnd)
		case <-r.Context().Done():
			cancelled <- true
		}
	}, func() { close(next) }, cancelled
}

func TestSetPortWhileRunning(t *testing.T) {
	f := newFixture(t, realPorts)
	h, release, _ := waiting()
	f.add("up", upstream(t, h))
	f.route("up/m")
	first, second := freePort(t), freePort(t)
	if err := f.SetPort(first); err != nil {
		t.Fatal(err)
	}
	f.start()
	old := f.address()
	resp := f.stream()
	if err := f.SetPort(second); err != nil {
		t.Fatal(err)
	}
	if err := f.SetPort(second); err != nil { // no change
		t.Error(err)
	}
	if c, err := net.Dial("tcp", old); err == nil {
		c.Close()
		t.Error("the old port still accepts connections")
	}
	if status, _ := f.send(mustGet(t, "http://"+f.address()+"/v1/models")); status != 401 {
		t.Errorf("status %d on the new port", status)
	}
	if err := f.SetPort(first); err != nil { // back, while the old server still drains
		t.Fatal(err)
	}
	release()
	if rest, err := io.ReadAll(resp.Body); err != nil || !strings.HasSuffix(string(rest), "[DONE]\n\n") {
		t.Errorf("the stream on the old port broke: %q %v", rest, err)
	}
	f.stop()
	if n := len(f.usage()); n != 1 {
		t.Errorf("%d usage records", n)
	}
	if got := f.Settings().Port; got != first {
		t.Errorf("port %d", got)
	}
}

func mustGet(t *testing.T, url string) *http.Request {
	t.Helper()
	r, err := http.NewRequest("GET", url, nil)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestStopWaitsForStream(t *testing.T) {
	f := newFixture(t)
	h, release, _ := waiting()
	f.add("up", upstream(t, h))
	f.route("up/m")
	f.start()
	resp := f.stream()
	stopped := make(chan error, 1)
	go func() { stopped <- f.Stop(context.Background()) }()
	eventually(t, "stopping", func() bool { return !f.Status().Running })
	select {
	case <-stopped:
		t.Fatal("Stop did not wait")
	case <-time.After(50 * time.Millisecond):
	}
	release()
	if rest, err := io.ReadAll(resp.Body); err != nil || !strings.HasSuffix(string(rest), "[DONE]\n\n") {
		t.Errorf("%q %v", rest, err)
	}
	if err := <-stopped; err != nil {
		t.Error(err)
	}
	if u := f.usage(); len(u) != 1 || u[0].Status != 200 {
		t.Errorf("usage %+v", u)
	}
}

func TestStopBehindAnotherStop(t *testing.T) {
	f := newFixture(t)
	h, release, _ := waiting()
	f.add("up", upstream(t, h))
	f.route("up/m")
	f.start()
	f.stream()
	stopped := make(chan error, 1)
	go func() { stopped <- f.Stop(context.Background()) }()
	eventually(t, "stopping", func() bool { return !f.Status().Running })
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	start := time.Now()
	wantErr(t, f.Stop(ctx), context.DeadlineExceeded)
	if d := time.Since(start); d > time.Second {
		t.Errorf("waited %v", d)
	}
	release()
	if err := <-stopped; err != nil {
		t.Error(err)
	}
}

// Everything at once, for the race detector.
func TestParallelUse(t *testing.T) {
	f := newFixture(t, func(h *hooks) { h.stopLimit = 100 * time.Millisecond })
	url := upstream(t, answer)
	f.add("up", url)
	f.route("up/m")
	f.start()
	base := "http://" + f.address()
	end := time.Now().Add(300 * time.Millisecond)
	var wg sync.WaitGroup
	for _, act := range []func(n int){
		func(int) { f.Start() },
		func(int) { f.Stop(t.Context()) },
		func(n int) { f.SetPort(20000 + n%100) },
		func(int) { f.AddProvider(t.Context(), custom("other", url), providerKey) },
		func(int) { f.RemoveProvider("other") },
		func(int) { f.SetRoutes(refs("up/m", "other/m"), nil, nil) },
		func(n int) { f.SetPaused(n%2 == 0); f.Status(); f.Settings() },
		func(int) {
			f.mu.Lock()
			if f.current != nil {
				base = "http://" + f.current.listener.Addr().String()
			}
			f.mu.Unlock()
			r, _ := http.NewRequest("POST", base+"/v1/chat/completions", strings.NewReader(chatRequest))
			r.Header.Set("x-api-key", f.LocalKey())
			if resp, err := http.DefaultClient.Do(r); err == nil {
				io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
			}
		},
	} {
		wg.Go(func() {
			for n := 0; time.Now().Before(end); n++ {
				act(n)
			}
		})
	}
	time.Sleep(time.Until(end) * 9 / 10)
	if err := f.Close(); err != nil { // in the middle of it
		t.Error(err)
	}
	wg.Wait()
	if f.Status().Running || f.Start() == nil {
		t.Error("the engine runs after Close")
	}
}

func TestStopLimit(t *testing.T) {
	for name, stop := range map[string]func(*fixture) error{
		"limit": func(f *fixture) error { return f.Stop(context.Background()) },
		"ctx": func(f *fixture) error {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			return f.Stop(ctx)
		},
		"draining": func(f *fixture) error { // the stream belongs to the former server
			f.Engine.SetPort(23456)
			return f.Stop(context.Background())
		},
		"close": func(f *fixture) error { return f.Close() },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, func(h *hooks) {
				if h.stopLimit = 100 * time.Millisecond; name == "ctx" {
					h.stopLimit = time.Minute
				}
			})
			h, _, cancelled := waiting()
			f.add("up", upstream(t, h))
			f.route("up/m")
			f.start()
			resp := f.stream()
			if err := stop(f); err != nil {
				t.Error(err)
			}
			select {
			case <-cancelled:
			case <-time.After(5 * time.Second):
				t.Error("the call to the provider goes on")
			}
			if _, err := io.ReadAll(resp.Body); err == nil {
				t.Error("the tool saw a complete answer")
			}
			if name == "close" {
				f.open()
			}
			if u := f.usage(); len(u) != 1 {
				t.Errorf("usage %+v", u)
			}
		})
	}
}

// A tool that stops in the middle of its request must not hold up Stop.
func TestStopWithStalledRequest(t *testing.T) {
	f := newFixture(t, func(h *hooks) { h.stopLimit = 100 * time.Millisecond })
	f.start()
	c, err := net.Dial("tcp", f.address())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	fmt.Fprintf(c, "POST /v1/responses HTTP/1.1\r\nHost: localhost\r\nX-Api-Key: %s\r\nContent-Length: 99\r\n\r\n{", f.LocalKey())
	i := f.current
	eventually(t, "the request", func() bool {
		i.work.mu.Lock()
		defer i.work.mu.Unlock()
		return i.work.n == 1
	})
	start := time.Now()
	f.stop()
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("Stop took %v", d)
	}
}

// Stop returns only after the usage was written, even if the database is slow.
func TestStopWaitsForUsage(t *testing.T) {
	f := newFixture(t)
	f.start()
	i := f.current
	if !i.work.begin() {
		t.Fatal("no work accepted")
	}
	i.work.more() // the record of a request
	i.work.end()  // the request itself
	stopped := make(chan error, 1)
	go func() { stopped <- f.Stop(context.Background()) }()
	select {
	case <-stopped:
		t.Error("Stop did not wait")
	case <-time.After(50 * time.Millisecond):
	}
	i.work.end()
	if err := <-stopped; err != nil {
		t.Error(err)
	}
	if i.work.begin() {
		t.Error("a stopped server accepts work")
	}
}

// A failing database must not reach the tool.
func TestRecordFails(t *testing.T) {
	f := newFixture(t)
	f.add("up", upstream(t, answer))
	f.route("up/m")
	f.start()
	f.store.Close()
	before := f.address()
	if f.SetPort(23456) == nil || f.address() != before || f.Settings().Port == 23456 {
		t.Error("the port was changed without being saved")
	}
	if status, body := f.send(f.request(chatRequest)); status != 200 {
		t.Errorf("%d %s", status, body)
	}
	f.stop()
	if !strings.Contains(f.log.String(), "usage was not recorded") {
		t.Errorf("log %s", f.log)
	}
}

// Only a server that ends by itself is reported.
func TestFailures(t *testing.T) {
	f := newFixture(t, realPorts)
	none := func(when string) {
		t.Helper()
		select {
		case err := <-f.Failures():
			t.Errorf("%s: %v", when, err)
		case <-time.After(30 * time.Millisecond):
		}
	}
	ports := func() {
		t.Helper()
		if err := f.SetPort(freePort(t)); err != nil {
			t.Fatal(err)
		}
	}
	ports()
	f.start()
	ports()
	none("moved")
	f.stop()
	none("stopped")

	f.start()
	fail := func() {
		t.Helper()
		f.mu.Lock()
		ln := f.current.listener
		f.mu.Unlock()
		ln.Close()
		for end := time.Now().Add(5 * time.Second); f.Status().Running; time.Sleep(time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("still running")
			}
		}
	}
	fail() // nobody listens
	f.start()
	none("started again")
	fail()
	select {
	case err := <-f.Failures():
		if err == nil {
			t.Error("no reason")
		}
	case <-time.After(5 * time.Second):
		t.Error("not reported")
	}
}
