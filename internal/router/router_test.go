package router

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"drouter/internal/config"
	"drouter/internal/provider"
	"drouter/internal/secrets"
	"drouter/internal/translate"
)

const (
	first  = "deepseek/a"
	second = "gemini/b"
)

// Every row of the table in section 4.3 of the design that moves on.
func TestFailover(t *testing.T) {
	const forever = -1
	date := func(d time.Duration) string {
		return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(d).Format(http.TimeFormat)
	}
	for _, c := range []struct {
		name       string
		status     int
		retryAfter string
		reason     string
		state      State
		skipped    time.Duration
	}{
		{"500", 500, "", "server error", StateCooldown, 30 * time.Second},
		{"503", 503, "", "server error", StateCooldown, 30 * time.Second},
		{"529", 529, "", "server error", StateCooldown, 30 * time.Second},
		{"408", 408, "", "timed out", StateCooldown, 30 * time.Second},
		{"429", 429, "", "rate limited", StateCooldown, 60 * time.Second},
		{"429 seconds", 429, "7", "rate limited", StateCooldown, 7 * time.Second},
		{"429 date", 429, date(90 * time.Second), "rate limited", StateCooldown, 90 * time.Second},
		{"429 too long", 429, "86400", "rate limited", StateCooldown, 10 * time.Minute},
		{"401", 401, "", "API key rejected", StateCheckKey, forever},
		{"403", 403, "", "API key rejected", StateCheckKey, forever},
		{"402", 402, "", "payment required", StateCheckKey, forever},
		{"404", 404, "", "model not found", StateModelUnavailable, forever},
		{"400 for the key", 400, "", "API key rejected", StateCheckKey, forever},
	} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s stream=%t", c.name, stream), func(t *testing.T) {
				f := newFixture(t, first, second)
				message := "private"
				if c.status == 400 {
					message = "API key not valid. Please pass a valid API key."
				}
				f.handle("deepseek", reply(c.status, `[{"error":{"message":"`+message+`"}}]`, "Retry-After", c.retryAfter))
				call := Call{Client: provider.Chat, Model: "main", Body: []byte(chatRequest)}
				if stream {
					call.Body, call.Stream = []byte(chatStream), true
					f.handle("gemini", streamed(chatOKStream))
				}
				out, s, err := f.do(call)
				if err != nil {
					t.Fatal(err)
				}
				want := Outcome{
					Ref: f.settings.Main[1], Status: 200, Usage: translate.Usage{In: 5, Out: 2},
					Attempts: []Attempt{{f.settings.Main[0], c.status, c.reason}},
				}
				if !reflect.DeepEqual(out, want) {
					t.Errorf("outcome = %+v, want %+v", out, want)
				}
				if s.status != 200 || !strings.Contains(string(s.body)+s.text(), "hello") {
					t.Errorf("status %d, body %s", s.status, s.body)
				}

				key := first
				if c.state == StateCheckKey {
					key = "deepseek"
				}
				f.wantState(key, c.state)
				f.wantState("gemini", StateOK)
				f.wantState(second, StateOK)

				wait := c.skipped
				if wait == forever {
					wait = 1000 * time.Hour
				}
				f.clock.advance(wait - time.Millisecond)
				f.do(call)
				f.wantCalls(map[string]int{"deepseek": 1, "gemini": 2})
				f.clock.advance(time.Millisecond)
				if c.skipped == forever {
					f.wantState(key, c.state)
					f.Reset("deepseek")
				}
				f.wantState(key, StateOK)
				f.do(call)
				f.wantCalls(map[string]int{"deepseek": 2, "gemini": 3})
			})
		}
	}
}

func TestRetryAfter(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for in, want := range map[string]time.Duration{
		"": time.Minute, "soon": time.Minute, "1.5": time.Minute,
		"0": 0, "-5": 0, " 12 ": 12 * time.Second, "601": 10 * time.Minute, "9000000000000000000": 10 * time.Minute,
		now.Add(-time.Hour).Format(http.TimeFormat):       0,
		now.Add(time.Hour).Format(http.TimeFormat):        10 * time.Minute,
		now.Add(5 * time.Second).Format(http.TimeFormat):  5 * time.Second,
		now.Add(5 * time.Second).Format(time.RFC850):      5 * time.Second,
		now.Add(5 * time.Second).UTC().Format(time.ANSIC): 5 * time.Second,
	} {
		if got := retryAfter(in, now); got != want {
			t.Errorf("%q: %v, want %v", in, got, want)
		}
	}
}

func TestRejectedDoesNotMoveOn(t *testing.T) {
	for _, status := range []int{400, 413, 422, 409, 418} {
		f := newFixture(t, first, second)
		f.handle("deepseek", reply(status, `{"error":{"message":"bad field zq9: 'API key not valid'"},"request":"invalid api key"}`))
		out, s, err := f.chat("main")
		var rejected *RejectedError
		if !errors.As(err, &rejected) || rejected.Status != status {
			t.Fatalf("%d: err = %v", status, err)
		}
		if !reflect.DeepEqual(translate.ErrorBody(provider.Chat, status, "bad field zq9: 'API key not valid'"), rejected.Body()) {
			t.Errorf("%d: body = %s", status, rejected.Body())
		}
		if text := fmt.Sprintf("%v %+v %+v %v", err, err, out, f.States()); strings.Contains(text, "zq9") {
			t.Errorf("provider message leaks: %s", text)
		}
		want := Outcome{Ref: f.settings.Main[0], Status: status, Attempts: []Attempt{{f.settings.Main[0], status, "request rejected"}}}
		if !reflect.DeepEqual(out, want) || s.starts != 0 {
			t.Errorf("%d: outcome = %+v, starts = %d", status, out, s.starts)
		}
		f.wantCalls(map[string]int{"deepseek": 1})
		f.wantState(first, StateOK)
		f.wantState("deepseek", StateOK)
	}
}

func TestConnectionErrors(t *testing.T) {
	t.Run("refused", func(t *testing.T) {
		f := newFixture(t, first, second)
		f.servers["deepseek"].Close()
		out, _, err := f.chat("main")
		if err != nil || out.Attempts[0] != (Attempt{f.settings.Main[0], 0, "connection failed"}) {
			t.Fatalf("%+v, %v", out, err)
		}
		f.wantState(first, StateCooldown)
		f.clock.advance(30 * time.Second)
		f.wantState(first, StateOK)
	})
	t.Run("redirect to another host", func(t *testing.T) {
		f := newFixture(t, first, second)
		f.handle("deepseek", reply(307, "", "Location", "https://api.openai.com/v1/chat/completions"))
		if out, _, err := f.chat("main"); err != nil || out.Attempts[0].Reason != "connection failed" {
			t.Fatalf("%+v, %v", out, err)
		}
		f.wantCalls(map[string]int{"deepseek": 1, "gemini": 1})
	})
	for _, stream := range []bool{true, false} {
		t.Run(fmt.Sprintf("timeout stream=%t", stream), func(t *testing.T) {
			f := newFixture(t, first)
			f.limits.header, f.limits.total = time.Hour, time.Hour
			if stream {
				f.limits.header = 50 * time.Millisecond
			} else {
				f.limits.total = 50 * time.Millisecond
			}
			f.handle("deepseek", func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
			out, _, err := f.do(Call{Client: provider.Chat, Model: "main", Body: []byte(chatRequest), Stream: stream})
			var exhausted *ExhaustedError
			if !errors.As(err, &exhausted) || exhausted.Status != 504 || out.Status != 504 || out.Attempts[0].Reason != "timed out" {
				t.Fatalf("%+v, %v", out, err)
			}
			f.wantState(first, StateCooldown)
		})
	}
}

// Each step until the header has its own limit.
func TestRequestSteps(t *testing.T) {
	const short, long = 100 * time.Millisecond, 250 * time.Millisecond
	slow := func(int) { time.Sleep(long) } // twice: the data and the end
	never := func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }
	hang := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	for _, c := range []struct {
		name string
		set  func(f *fixture)
		ok   bool
	}{
		{"slow upload", func(f *fixture) { f.limits.connect, f.limits.header, f.upload = short, short, slow }, true},
		{"slow upload on a used connection", func(f *fixture) {
			f.do(Call{Client: provider.Chat, Model: "main", Body: []byte(chatStream), Stream: true})
			f.limits.connect, f.limits.header, f.upload = short, short, slow
		}, true},
		{"upload too slow", func(f *fixture) { f.limits.write, f.upload = short, slow }, false},
		{"no connection", func(f *fixture) { f.limits.connect, f.dial = short, hang }, false},
		{"no answer", func(f *fixture) { f.limits.header = short; f.handle("deepseek", never) }, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t, first)
			f.handle("deepseek", streamed(chatOKStream))
			c.set(f)
			began := time.Now()
			out, _, err := f.do(Call{Client: provider.Chat, Model: "main", Body: []byte(chatStream), Stream: true})
			if c.ok {
				if err != nil || time.Since(began) < long {
					t.Errorf("%+v, %v", out, err)
				}
				return
			}
			if err == nil || out.Status != 504 || out.Attempts[0].Reason != "timed out" {
				t.Errorf("%+v, %v", out, err)
			}
			f.wantState(first, StateCooldown)
		})
	}
}

// The end of the upload must not start a limit once the answer has begun.
func TestAnswerBeforeUploadEnds(t *testing.T) {
	f := newFixture(t, first)
	f.limits.header = 100 * time.Millisecond
	f.unread = true
	answered := make(chan struct{})
	waited := false
	f.upload = func(sent int) {
		if sent >= 64<<10 && !waited {
			waited = true
			<-answered
		}
	}
	f.handle("deepseek", func(w http.ResponseWriter, r *http.Request) {
		if err := http.NewResponseController(w).EnableFullDuplex(); err != nil {
			t.Error(err)
		}
		io.WriteString(w, chunkText)
		w.(http.Flusher).Flush()
		io.Copy(io.Discard, r.Body)
		time.Sleep(300 * time.Millisecond)
		io.WriteString(w, chunkStop+chunkDone)
	})
	s := &sink{t: t, onEvent: func(n int) error {
		if n == 1 {
			close(answered)
		}
		return nil
	}}
	body := strings.Replace(chatStream, "hi", strings.Repeat("x", 1<<20), 1)
	if _, err := f.Do(context.Background(), Call{Client: provider.Chat, Model: "main", Body: []byte(body), Stream: true}, s); err != nil {
		t.Fatal(err)
	}
}

// A late report about a try that was given up does not count for the next one.
func TestStaleWriteReport(t *testing.T) {
	fired := make(chan struct{})
	p := &phases{limits: limits{header: 20 * time.Millisecond}, timer: time.AfterFunc(time.Hour, func() { close(fired) })}
	io.Copy(io.Discard, p.newUpload([]byte("body")))
	retry := p.newUpload([]byte("body"))
	p.wrote(httptrace.WroteRequestInfo{})
	select {
	case <-fired:
		t.Fatal("the wait for the header began during the upload")
	case <-time.After(60 * time.Millisecond):
	}
	io.Copy(io.Discard, retry)
	p.wrote(httptrace.WroteRequestInfo{})
	wait(t, fired)
}

// The limit until the header does not apply to the rest of a stream.
func TestSlowFirstToken(t *testing.T) {
	f := newFixture(t, first)
	f.limits.header = 100 * time.Millisecond
	f.handle("deepseek", func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, ": wait\n\n")
		w.(http.Flusher).Flush()
		time.Sleep(200 * time.Millisecond)
		io.WriteString(w, chatOKStream)
	})
	if out, _, err := f.do(Call{Client: provider.Chat, Model: "main", Body: []byte(chatStream), Stream: true}); err != nil {
		t.Fatalf("%+v, %v", out, err)
	}
}

// The timeout of the caller's client covers the whole body, so it is not used.
func TestClientTimeoutIsIgnored(t *testing.T) {
	f := newFixture(t, first)
	f.client.Timeout = 50 * time.Millisecond
	f.handle("deepseek", func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(100 * time.Millisecond)
		io.WriteString(w, chatOK)
	})
	if _, err := New(f.deps).Do(context.Background(), Call{Client: provider.Chat, Model: "main", Body: []byte(chatRequest)}, &sink{t: t}); err != nil {
		t.Fatal(err)
	}
	if f.client.Timeout != 50*time.Millisecond {
		t.Error("the HTTP client was modified")
	}
}

// A 200 answer that breaks before content is invisible to the tool.
func TestUnusableReplies(t *testing.T) {
	const html = "<html><body>login</body></html>"
	const start = "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":9}}}\n\n"
	for _, c := range []struct {
		name, provider string
		stream         bool
		handler        http.HandlerFunc
		reason         string
	}{
		{"html", "deepseek", false, reply(200, html), "unreadable response"},
		{"error body", "deepseek", false, reply(200, `{"error":{"message":"m"}}`), "unreadable response"},
		{"empty", "deepseek", false, reply(204, ""), "unreadable response"},
		{"redirect", "deepseek", false, reply(304, ""), "unreadable response"},
		{"too large", "deepseek", false, reply(200, strings.Repeat(" ", 5000)+chatOK), "response too large"},
		{"cut body", "deepseek", false, reply(200, "{", "Content-Length", "50"), "connection failed"},
		{"html stream", "deepseek", true, reply(200, html), "response incomplete"},
		{"json stream", "deepseek", true, reply(200, chatOK), "response incomplete"},
		{"no content", "deepseek", true, streamed(chunkRole), "response incomplete"},
		{"garbage", "deepseek", true, streamed("data: x\n\n"), "unreadable response"},
		{"error event", "deepseek", true, streamed(chunkRole + "data: {\"error\":{\"message\":\"m\"}}\n\n"), "unreadable response"},
		{"messages error event", "anthropic", true, streamed(start + "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"overloaded_error\"}}\n\n"), "unreadable response"},
		{"cut stream", "deepseek", true, func(w http.ResponseWriter, _ *http.Request) {
			io.WriteString(w, chunkRole)
			w.(http.Flusher).Flush()
			panic(http.ErrAbortHandler)
		}, "connection failed"},
	} {
		for _, client := range []provider.Format{provider.Messages, provider.Chat, provider.Responses} {
			t.Run(c.name+" "+string(client), func(t *testing.T) {
				f := newFixture(t, c.provider+"/a", second)
				f.limits.body = 4000
				f.handle(c.provider, c.handler)
				f.handle("gemini", reply(200, chatOK))
				body := map[provider.Format]string{
					provider.Messages: messagesStream, provider.Chat: chatStream, provider.Responses: responsesStream,
				}[client]
				if c.stream {
					f.handle("gemini", streamed(chatOKStream))
				} else {
					body = strings.Replace(body, `"stream":true,`, "", 1)
				}
				out, s, err := f.do(Call{Client: client, Model: "main", Body: []byte(body), Stream: c.stream})
				if err != nil {
					t.Fatal(err)
				}
				if out.Attempts[0].Reason != c.reason || out.Usage != (translate.Usage{In: 5, Out: 2}) {
					t.Errorf("outcome = %+v", out)
				}
				got := string(s.body) + s.text()
				wantContains(t, got, "hello")
				if n := strings.Count(got, `"role":"assistant","content":""`); n > 1 || strings.Contains(got, "input_tokens\":9") {
					t.Errorf("events of the first entry were sent: %s", got)
				}
				f.wantState(c.provider+"/a", StateCooldown)
				f.clock.advance(30 * time.Second)
				f.wantState(c.provider+"/a", StateOK)
			})
		}
	}
}

func TestFailureAfterContent(t *testing.T) {
	for name, rest := range map[string]http.HandlerFunc{
		"end":   func(http.ResponseWriter, *http.Request) {},
		"abort": func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) },
		"event": func(w http.ResponseWriter, _ *http.Request) {
			io.WriteString(w, "data: {\"error\":{\"message\":\"private zq9\"}}\n\n")
		},
		"silence": func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() },
	} {
		for client, want := range map[provider.Format]struct{ body, last string }{
			provider.Messages:  {messagesStream, `"type":"error"`},
			provider.Chat:      {chatStream, `{"error":`},
			provider.Responses: {responsesStream, `"type":"response.failed"`},
		} {
			t.Run(name+" "+string(client), func(t *testing.T) {
				f := newFixture(t, first, second)
				f.limits.idle = 150 * time.Millisecond
				f.handle("deepseek", func(w http.ResponseWriter, r *http.Request) {
					io.WriteString(w, chunkRole+chunkText)
					w.(http.Flusher).Flush()
					rest(w, r)
				})
				out, s, err := f.do(Call{Client: client, Model: "main", Body: []byte(want.body), Stream: true})
				if !errors.Is(err, ErrInterrupted) {
					t.Fatalf("err = %v", err)
				}
				if out.Ref != f.settings.Main[0] || out.Status != 200 || len(out.Attempts) != 1 || out.Attempts[0].Status != 200 {
					t.Errorf("outcome = %+v", out)
				}
				wantContains(t, s.text(), "hello")
				wantContains(t, string(s.events[len(s.events)-1].Data), want.last)
				if strings.Contains(s.text()+err.Error()+fmt.Sprint(out), "zq9") {
					t.Error("provider message leaks")
				}
				f.wantCalls(map[string]int{"deepseek": 1})
				f.wantState(first, StateCooldown)
			})
		}
	}
}

func TestEmptyStreamIsSent(t *testing.T) {
	f := newFixture(t, first, second)
	f.handle("deepseek", streamed(chunkRole+chunkStop+chunkDone))
	out, s, err := f.do(Call{Client: provider.Chat, Model: "main", Body: []byte(chatStream), Stream: true})
	if err != nil || len(out.Attempts) != 0 || s.text() != chunkRole+chunkStop+chunkDone {
		t.Fatalf("%+v, %v, %s", out, err, s.text())
	}
}

// Some servers keep the connection open after the last event, and tools leave when
// they have it. Both are complete answers.
func TestEndOfStream(t *testing.T) {
	f := newFixture(t, first)
	gone := make(chan struct{})
	f.handle("deepseek", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, chatOKStream)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		close(gone)
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := &sink{t: t}
	s.onEvent = func(n int) error {
		if n == strings.Count(chatOKStream, "data: ") {
			cancel()
		}
		return nil
	}
	out, err := f.Do(ctx, Call{Client: provider.Chat, Model: "main", Body: []byte(chatStream), Stream: true}, s)
	if err != nil || out.Usage != (translate.Usage{In: 5, Out: 2}) || s.text() != chatOKStream {
		t.Fatalf("%+v, %v, %s", out, err, s.text())
	}
	wait(t, gone)
}

func wait(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("the upstream connection was not closed within a second")
	}
}

func TestStopped(t *testing.T) {
	errWrite := errors.New("write failed")
	for _, c := range []struct {
		name    string
		content bool // before the call is stopped
		sinkErr error
		want    error
	}{
		{"cancelled before content", false, nil, context.Canceled},
		{"cancelled after content", true, nil, context.Canceled},
		{"sink error", true, errWrite, errWrite},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t, first, second)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			gone := make(chan struct{})
			f.handle("deepseek", func(w http.ResponseWriter, r *http.Request) {
				io.WriteString(w, chunkRole)
				if c.content {
					io.WriteString(w, chunkText)
				}
				w.(http.Flusher).Flush()
				if !c.content {
					cancel()
				}
				<-r.Context().Done()
				close(gone)
			})
			s := &sink{t: t, onEvent: func(int) error {
				if c.sinkErr == nil {
					cancel()
				}
				return c.sinkErr
			}}
			out, err := f.Do(ctx, Call{Client: provider.Chat, Model: "main", Body: []byte(chatStream), Stream: true}, s)
			if !errors.Is(err, c.want) || out.Ref != f.settings.Main[0] || len(out.Attempts) != 0 {
				t.Errorf("%+v, %v", out, err)
			}
			wait(t, gone)
			f.wantCalls(map[string]int{"deepseek": 1})
			f.wantState("deepseek", StateOK)
			f.wantState(first, StateOK)
		})
	}
	t.Run("before the header", func(t *testing.T) {
		f := newFixture(t, first, second)
		ctx, cancel := context.WithCancel(context.Background())
		f.handle("deepseek", func(_ http.ResponseWriter, r *http.Request) {
			cancel()
			<-r.Context().Done()
		})
		out, err := f.Do(ctx, Call{Client: provider.Chat, Model: "main", Body: []byte(chatRequest)}, &sink{t: t})
		if !errors.Is(err, context.Canceled) || out.Status != 0 {
			t.Errorf("%+v, %v", out, err)
		}
		f.wantCalls(map[string]int{"deepseek": 1})
		f.wantState(first, StateOK)
	})
}

func TestModelNames(t *testing.T) {
	f := newFixture(t, first, second)
	model := func(id string) string {
		requests := f.seen(id)
		var v struct{ Model string }
		json.Unmarshal([]byte(requests[len(requests)-1].body), &v)
		return v.Model
	}
	if out, _, err := f.chat("fast"); err != nil || out.Ref != f.settings.Main[0] || model("deepseek") != "a" {
		t.Errorf("empty fast: %+v, %v", out, err)
	}
	f.settings.Fast = refs(t, "openai/small", first)
	f.settings.Extra = refs(t, "openai/vendor/x", second)
	if out, _, err := f.chat("fast"); err != nil || out.Ref != f.settings.Fast[0] || model("openai") != "small" {
		t.Errorf("fast: %+v, %v", out, err)
	}
	if _, _, err := f.chat("openai/vendor/x"); err != nil || model("openai") != "vendor/x" {
		t.Errorf("direct: %v", err)
	}

	for _, name := range []string{"openai/other", "a", "", "Main"} {
		out, _, err := f.chat(name)
		var unknown *UnknownModelError
		if !errors.As(err, &unknown) || unknown.Model != name || out.Status != 404 {
			t.Fatalf("%q: %+v, %v", name, out, err)
		}
		want := []string{"main", "fast", first, second, "openai/small", "openai/vendor/x"}
		if !reflect.DeepEqual(unknown.Valid, want) {
			t.Errorf("valid = %v", unknown.Valid)
		}
		wantContains(t, err.Error(), "main, fast, "+first)
	}

	f.settings.Main, f.settings.Fast = nil, nil
	for _, name := range []string{"main", "fast"} {
		_, _, err := f.chat(name)
		var exhausted *ExhaustedError
		if !errors.As(err, &exhausted) || len(exhausted.Attempts) != 0 || !strings.Contains(err.Error(), "no model has been set up") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestDirectCall(t *testing.T) {
	f := newFixture(t, first, second)
	f.handle("deepseek", reply(429, ""))
	for range 2 { // the second one ignores the cooldown
		_, _, err := f.chat(first)
		var exhausted *ExhaustedError
		if !errors.As(err, &exhausted) || exhausted.Status != 429 || len(exhausted.Attempts) != 1 {
			t.Fatalf("err = %v", err)
		}
	}
	f.wantCalls(map[string]int{"deepseek": 2})
	f.wantState(first, StateCooldown)
	f.handle("deepseek", reply(200, chatOK))
	if _, _, err := f.chat(first); err != nil {
		t.Fatal(err)
	}
	f.wantState(first, StateOK)
}

func TestExhausted(t *testing.T) {
	f := newFixture(t, first, second)
	f.handle("deepseek", reply(500, "private zq9"))
	f.handle("gemini", reply(429, "private zq9"))
	out, s, err := f.chat("main")
	var exhausted *ExhaustedError
	if !errors.As(err, &exhausted) || exhausted.Status != 429 || out.Status != 429 || !reflect.DeepEqual(out.Attempts, exhausted.Attempts) {
		t.Fatalf("%+v, %v", out, err)
	}
	if want := "no model could answer: deepseek/a: server error (HTTP 500); gemini/b: rate limited (HTTP 429)"; err.Error() != want {
		t.Errorf("err = %v", err)
	}
	if s.starts != 0 || out.Ref != (config.ModelRef{}) {
		t.Errorf("starts = %d, ref = %v", s.starts, out.Ref)
	}

	// All are skipped now: the one whose cooldown ends first is tried, once.
	f.chat("main")
	f.wantCalls(map[string]int{"deepseek": 2, "gemini": 1})
	f.handle("deepseek", reply(200, chatOK))
	if _, _, err := f.chat("main"); err != nil {
		t.Fatal(err)
	}
	f.wantState(first, StateOK)
	f.wantState(second, StateCooldown)
}

func TestLastResortWithoutCooldown(t *testing.T) {
	f := newFixture(t, first, second)
	f.handle("deepseek", reply(401, ""))
	f.handle("gemini", reply(404, ""))
	f.chat("main")
	f.handle("deepseek", reply(200, chatOK))
	if _, _, err := f.chat("main"); err != nil {
		t.Fatal(err)
	}
	f.wantCalls(map[string]int{"deepseek": 2, "gemini": 1})
	f.wantState("deepseek", StateOK)
	f.wantState(second, StateModelUnavailable)
	f.wantState("gemini", StateOK)
}

// A cooldown is for one model, a bad key for all models of the provider.
func TestStateScope(t *testing.T) {
	f := newFixture(t, "deepseek/a", "deepseek/b")
	f.handle("deepseek", reply(500, ""))
	f.chat("main")
	f.wantCalls(map[string]int{"deepseek": 2})

	f.Reset("deepseek")
	f.handle("deepseek", reply(401, ""))
	f.chat("main")
	f.wantCalls(map[string]int{"deepseek": 3})
	f.wantState("deepseek/b", StateOK)
}

// A failure does not shorten what is already known.
func TestLongerStateWins(t *testing.T) {
	f := newFixture(t, first)
	f.handle("deepseek", reply(429, "", "Retry-After", "300"))
	f.chat("main")
	f.handle("deepseek", reply(500, ""))
	f.chat("main")
	f.clock.advance(299 * time.Second)
	f.wantState(first, StateCooldown)
	f.handle("deepseek", reply(404, ""))
	f.chat("main")
	f.handle("deepseek", reply(500, ""))
	f.chat("main")
	f.clock.advance(time.Hour)
	f.wantState(first, StateModelUnavailable)
}

// Tools run calls in parallel. A success tells nothing about what was learned after
// its call began.
func TestOverlappingCalls(t *testing.T) {
	type step struct {
		handler http.HandlerFunc
		reset   bool
	}
	limited := reply(429, "", "Retry-After", "600")
	for _, c := range []struct {
		name   string
		before http.HandlerFunc // recorded before the successful call begins
		during []step
		model  State
		key    State
	}{
		{"cooldown", nil, []step{{handler: limited}}, StateCooldown, StateOK},
		{"bad key", nil, []step{{handler: reply(401, "")}}, StateOK, StateCheckKey},
		{"unavailable", nil, []step{{handler: reply(404, "")}}, StateModelUnavailable, StateOK},
		{"reset and failures", nil, []step{{handler: limited}, {reset: true}, {handler: reply(401, "")}}, StateOK, StateCheckKey},
		{"reset", nil, []step{{handler: limited}, {reset: true}}, StateOK, StateOK},
		{"same failure again", limited, []step{{handler: reply(500, "")}}, StateCooldown, StateOK},
		{"earlier cooldown", limited, nil, StateOK, StateOK},
		{"earlier bad key", reply(401, ""), nil, StateOK, StateOK},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t, first)
			if c.before != nil {
				f.handle("deepseek", c.before)
				f.chat(first)
			}
			f.handle("deepseek", func(w http.ResponseWriter, r *http.Request) {
				for _, s := range c.during {
					if s.reset {
						f.Reset("deepseek")
						continue
					}
					f.handle("deepseek", s.handler)
					f.chat(first)
				}
				reply(200, chatOK)(w, r)
			})
			if _, _, err := f.chat(first); err != nil {
				t.Fatal(err)
			}
			f.wantState(first, c.model)
			f.wantState("deepseek", c.key)
		})
	}
}

func TestLastResortPrefersOK(t *testing.T) {
	f := newFixture(t, first, second, "openai/c")
	f.health.fail(f.settings.Main[0], 0, broken(500, ""))
	f.health.fail(f.settings.Main[2], 0, broken(500, ""))
	if got := f.health.lastResort(f.settings.Main); got != f.settings.Main[1] {
		t.Errorf("got %v", got)
	}
}

// Tools take 401, 402 and 403 as a problem of their own login.
func TestKeyStatusIsHidden(t *testing.T) {
	for _, status := range []int{401, 402, 403} {
		for _, model := range []string{"main", first} {
			f := newFixture(t, first)
			f.handle("deepseek", reply(status, ""))
			out, _, err := f.chat(model)
			var exhausted *ExhaustedError
			if !errors.As(err, &exhausted) || exhausted.Status != 502 || out.Status != 502 || exhausted.Attempts[0].Status != status {
				t.Errorf("%d %s: %+v, %v", status, model, out, err)
			}
		}
	}
}

// A request sent with the old key must not mark the new one.
func TestResetDuringCall(t *testing.T) {
	f := newFixture(t, first)
	f.handle("deepseek", func(w http.ResponseWriter, _ *http.Request) {
		f.Reset("deepseek")
		w.WriteHeader(401)
	})
	f.chat("main")
	f.wantState("deepseek", StateOK)
}

type lockedStore struct{ secrets.Store }

func (s lockedStore) Get(name string) (string, error) {
	if name == secrets.ProviderKey("deepseek") {
		return "", errors.New("keychain is locked zq9")
	}
	return s.Store.Get(name)
}

func TestKeyProblems(t *testing.T) {
	f := newFixture(t, first, second)
	f.deps.Secrets = lockedStore{f.secrets}
	out, _, err := f.chat("main")
	if err != nil || out.Attempts[0] != (Attempt{f.settings.Main[0], 0, "API key cannot be read"}) {
		t.Errorf("locked: %+v, %v", out, err)
	}
	f.wantState("deepseek", StateOK)
	f.deps.Secrets = f.secrets

	f.secrets.Set(secrets.ProviderKey("deepseek"), "a\nb")
	if out, _, err = f.chat("main"); err != nil || out.Attempts[0].Reason != "API key rejected" {
		t.Errorf("malformed: %+v, %v", out, err)
	}
	f.Reset("deepseek")

	f.secrets.Delete(secrets.ProviderKey("deepseek"))
	if out, _, err = f.chat("main"); err != nil || out.Attempts[0] != (Attempt{f.settings.Main[0], 0, "no API key"}) {
		t.Errorf("missing: %+v, %v", out, err)
	}
	f.wantState("deepseek", StateCheckKey)
	f.wantCalls(map[string]int{"gemini": 3})
}

func TestInvalidRequest(t *testing.T) {
	f := newFixture(t, first, second)
	f.secrets.Delete(secrets.ProviderKey("deepseek"))
	out, s, err := f.do(Call{Client: provider.Messages, Model: "main", Body: []byte(`{"model":"main","messages":1}`)})
	if !errors.Is(err, translate.ErrInvalid) || out.Status != 400 || s.starts != 0 {
		t.Fatalf("%+v, %v", out, err)
	}
	f.wantCalls(nil)
	f.wantState("deepseek", StateOK)
}

func TestConcurrentCalls(t *testing.T) {
	f := newFixture(t, first, second)
	f.handle("deepseek", reply(429, "", "Retry-After", "0"))
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 10 {
				if _, _, err := f.chat("main"); err != nil {
					t.Error(err)
				}
				f.States()
				f.Reset("deepseek")
			}
		})
	}
	wg.Wait()
}
