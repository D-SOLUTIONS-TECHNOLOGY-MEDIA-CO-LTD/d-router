package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"drouter/internal/config"
	"drouter/internal/engine"
	"drouter/internal/provider"
	"drouter/internal/secrets"
)

// What the tool sends for itself. No provider may see any of it.
const (
	toolSecret = "tool-secret-0123456789"
	toolCookie = "tool-cookie-0123456789"
	prompt     = "Sửa lỗi chính tả trong notes.txt"
)

var privateValues = []string{toolSecret, toolCookie}

const (
	fileOne = "xin chao\n\"quoted\" \\ back\tslash"
	fileTwo = "" // an empty file
	edited  = "ok, 1 thay đổi 🎉"
	summary = "Đã sửa notes.txt: \"xin chào\" 🎉\nXong."

	argsEdit = `{"path":"notes.txt","old":"xin chao","new":"xin chào \"bạn\"\n\\d+ </tag> 🎉"}`
)

// script is what the model does: read two files at once, edit one, sum up.
var script = []answer{
	{text: "Tôi sẽ đọc hai tệp.", calls: []call{{"_1", "read_file", `{"path":"notes.txt"}`}, {"_2", "read_file", `{"path":"trống.txt"}`}}},
	{calls: []call{{"_3", "edit_file", argsEdit}}},
	{text: summary},
}

var outputs = [][]string{{fileOne, fileTwo}, {edited}}

// logBuffer is a log that can be read while it is written.
type logBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *logBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

type fixture struct {
	*engine.Engine
	t   *testing.T
	dir string
	log *logBuffer
	url string

	secrets   secrets.Store
	transport http.RoundTripper
}

// Stop and Close first drop the spare connections of the client: a server that shuts down
// waits 5 seconds for one that never had a request.
func (f *fixture) Stop(ctx context.Context) error {
	http.DefaultClient.CloseIdleConnections()
	return f.Engine.Stop(ctx)
}

func (f *fixture) Close() error {
	http.DefaultClient.CloseIdleConnections()
	return f.Engine.Close()
}

// open opens an engine that calls the providers through transport.
func open(t *testing.T, transport http.RoundTripper) *fixture {
	t.Helper()
	f := &fixture{t: t, dir: t.TempDir(), log: &logBuffer{}, secrets: secrets.NewMemory(), transport: transport}
	f.open()
	t.Cleanup(func() { f.Close() })
	return f
}

func (f *fixture) open() {
	f.t.Helper()
	var err error
	f.Engine, err = engine.Open(engine.Options{
		DataDir: f.dir, Secrets: f.secrets, HTTP: &http.Client{Transport: f.transport},
		Log: slog.New(slog.NewTextHandler(f.log, &slog.HandlerOptions{Level: slog.LevelDebug})),
	})
	if err != nil {
		f.t.Fatal(err)
	}
}

// start runs an engine whose main list has a model of each provider.
func start(t *testing.T, up http.RoundTripper, providers ...string) *fixture {
	t.Helper()
	f := open(t, up)
	var main []config.ModelRef
	for _, id := range providers {
		if err := f.AddProvider(t.Context(), config.Provider{ID: id, Preset: id}, keyMark+id); err != nil {
			t.Fatal(err)
		}
		main = append(main, config.ModelRef{Provider: id, Model: "model-of-" + id})
	}
	if err := f.SetRoutes(main, nil, nil); err != nil {
		t.Fatal(err)
	}
	f.listen()
	return f
}

// listen starts the engine on a free port.
func (f *fixture) listen() {
	f.t.Helper()
	for range 5 { // another program can take the port in between
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			f.t.Fatal(err)
		}
		port := ln.Addr().(*net.TCPAddr).Port
		ln.Close()
		if _, err := f.SetPort(port); err != nil {
			f.t.Fatal(err)
		}
		if err = f.Start(); err == nil {
			f.url = fmt.Sprintf("http://127.0.0.1:%d", port)
			return
		} else if !errors.Is(err, engine.ErrPortBusy) {
			f.t.Fatal(err)
		}
	}
	f.t.Fatal("no free port")
}

const toolAgent = "some-tool/1.2"

// tool returns a coding tool that uses the engine. up learns whose requests keep the
// User-Agent of the tool.
func (f *fixture) tool(up *upstream, format provider.Format, stream bool) *conversation {
	up.mu.Lock()
	up.agent = map[provider.Format]string{format: toolAgent}
	up.mu.Unlock()
	c := &conversation{format: format, stream: stream, url: f.url, header: http.Header{
		"X-Api-Key": {toolSecret}, "Authorization": {"Bearer " + f.LocalKey()}, "Cookie": {"s=" + toolCookie},
		"Api-Key": {toolSecret}, "User-Agent": {toolAgent},
	}}
	if format == provider.Messages {
		c.header.Set("Anthropic-Version", "2023-06-01")
	}
	switch format {
	case provider.Chat:
		c.extra = object{"max_tokens": maxTokens}
	case provider.Responses:
		c.extra = object{"max_output_tokens": maxTokens}
	}
	c.user(prompt)
	return c
}

// expected is what a provider has to see in the request for a turn. IDs are filled in
// from the calls the tool got.
func expected(got [][]call, turn int) []entry {
	all := []entry{{"system", "", "", system}, {"user", "", "", prompt}}
	for i := range turn {
		if script[i].text != "" {
			all = append(all, entry{"assistant", "", "", script[i].text})
		}
		for n, c := range script[i].calls {
			all = append(all, entry{"call", got[i][n].id, c.name, c.args})
		}
		for n := range script[i].calls {
			all = append(all, entry{"result", got[i][n].id, "", outputs[i][n]})
		}
	}
	return all
}

func compare(t *testing.T, turn int, got, want []entry) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("turn %d: the provider saw\n%q\nwant\n%q", turn+1, got, want)
	}
	for i := range want {
		g, w := got[i], want[i]
		if w.kind == "call" && sameJSON(g.text, w.text) {
			g.text = w.text
		}
		if g != w {
			t.Errorf("turn %d, entry %d: %q, want %q", turn+1, i, g, w)
		}
	}
}

// stops is how an answer with calls ends in each format, and one without.
var stops = map[provider.Format][2]string{
	provider.Messages: {"tool_use", "end_turn"}, provider.Chat: {"tool_calls", "stop"}, provider.Responses: {"completed", "completed"},
}

// converse goes through the script and checks both sides. before runs ahead of every
// turn. The result has the provider of each request.
func converse(t *testing.T, up *upstream, c *conversation, before func(turn int)) (used []string) {
	t.Helper()
	var got [][]call
	for turn, want := range script {
		if before != nil {
			before(turn)
		}
		first := len(up.requests())
		a, err := c.send(t.Context())
		if err != nil {
			var status *statusError
			errors.As(err, &status)
			t.Fatalf("turn %d: %v %+v", turn+1, err, status)
		}
		if a.text != want.text || len(a.calls) != len(want.calls) {
			t.Fatalf("turn %d: answer %+v, want %+v", turn+1, a, want)
		}
		reason := stops[c.format][1]
		if len(want.calls) > 0 {
			reason = stops[c.format][0]
		}
		if c.stop != reason {
			t.Errorf("turn %d: the answer ends with %q, want %q", turn+1, c.stop, reason)
		}
		requests := up.requests()[first:]
		for _, r := range requests { // more than one after a failure
			compare(t, turn, r.entries, expected(got, turn))
			if r.stream != c.stream {
				t.Errorf("turn %d: stream %v", turn+1, r.stream)
			}
			used = append(used, r.provider)
		}
		last := requests[len(requests)-1].provider
		for i, one := range a.calls {
			if one.name != want.calls[i].name || !sameJSON(one.args, want.calls[i].args) {
				t.Errorf("turn %d: call %+v, want %+v", turn+1, one, want.calls[i])
			}
			if one.id != last+want.calls[i].id {
				t.Errorf("turn %d: call ID %q, the provider gave %q", turn+1, one.id, last+want.calls[i].id)
			}
		}
		got = append(got, a.calls)
		if len(a.calls) > 0 {
			c.results(a.calls, outputs[turn])
		}
	}
	return used
}

var formats = []provider.Format{provider.Messages, provider.Chat, provider.Responses}

// Every tool format with every provider format, whole and streamed.
func TestConversation(t *testing.T) {
	for _, client := range formats {
		for _, id := range []string{"anthropic", "openai", "gemini"} {
			// What the provider has to be asked in: its own format if the tool speaks it.
			want := map[string]provider.Format{"anthropic": provider.Messages, "openai": provider.Chat, "gemini": provider.Chat}[id]
			if id == "openai" && client == provider.Responses {
				want = provider.Responses
			}
			for _, stream := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s to %s stream=%v", client, id, stream), func(t *testing.T) {
					up := newUpstream(t, script)
					f := start(t, up, id)
					if used := converse(t, up, f.tool(up, client, stream), nil); len(used) != 3 {
						t.Errorf("requests to %v", used)
					}
					for _, r := range up.requests() {
						if r.format != want {
							t.Errorf("asked in %s, want %s", r.format, want)
						}
					}
					if err := f.Stop(context.Background()); err != nil { // until all is recorded
						t.Error(err)
					}
					if s := f.Status(); s.Totals != (engine.Totals{Requests: 3, Tokens: 3 * 18}) {
						t.Errorf("totals %+v", s.Totals)
					}
				})
			}
		}
	}
}

// The first provider breaks in the middle of a conversation. The next one gets all of
// it, with calls and results that belong together, and keeps it.
func TestFailoverInConversation(t *testing.T) {
	for _, client := range formats {
		for _, order := range [][2]string{{"anthropic", "gemini"}, {"gemini", "anthropic"}, {"openai", "anthropic"}} {
			for _, stream := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s %v stream=%v", client, order, stream), func(t *testing.T) {
					up := newUpstream(t, script)
					f := start(t, up, order[:]...)
					used := converse(t, up, f.tool(up, client, stream), func(turn int) {
						if turn == 1 {
							up.mu.Lock()
							defer up.mu.Unlock()
							up.fault = func(w http.ResponseWriter, _ *http.Request, name string) bool {
								if name == order[0] {
									w.WriteHeader(http.StatusServiceUnavailable)
								}
								return name == order[0]
							}
						}
					})
					if want := []string{order[0], order[0], order[1], order[1]}; fmt.Sprint(used) != fmt.Sprint(want) {
						t.Errorf("requests to %v, want %v", used, want)
					}
				})
			}
		}
	}
}

// When the user stops the tool, the provider's connection is closed at once, and the
// provider is not blamed.
func TestCancel(t *testing.T) {
	for _, client := range formats {
		for _, id := range []string{"anthropic", "openai"} {
			t.Run(fmt.Sprintf("%s to %s", client, id), func(t *testing.T) {
				up := newUpstream(t, script)
				closed := make(chan struct{})
				up.fault = func(w http.ResponseWriter, r *http.Request, name string) bool {
					body := map[provider.Format]string{
						provider.Messages: "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"m\",\"role\":\"assistant\",\"content\":[],\"usage\":{\"input_tokens\":1}}}\n\n" +
							"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
							"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"begin\"}}\n\n",
						provider.Chat: "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"begin\"}}]}\n\n",
						provider.Responses: "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"r\",\"output\":[]}}\n\n" +
							"event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"output_index\":0,\"delta\":\"begin\"}\n\n",
					}[paths[r.URL.Path]]
					io.WriteString(w, body)
					http.NewResponseController(w).Flush()
					select {
					case <-r.Context().Done():
						close(closed)
					case <-time.After(10 * time.Second):
					}
					return true
				}
				f := start(t, up, id, "gemini")
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				r, err := f.tool(up, client, true).request(ctx)
				if err != nil {
					t.Fatal(err)
				}
				resp, err := http.DefaultClient.Do(r)
				if err != nil {
					t.Fatal(err)
				}
				defer resp.Body.Close()
				var got []byte
				for !bytes.Contains(got, []byte("begin")) {
					part := make([]byte, 512)
					n, err := resp.Body.Read(part)
					if err != nil {
						t.Fatal(err)
					}
					got = append(got, part[:n]...)
				}
				cancel()
				select {
				case <-closed:
				case <-time.After(3 * time.Second):
					t.Fatal("the provider goes on")
				}
				if err := f.Stop(context.Background()); err != nil {
					t.Error(err)
				}
				if n := len(up.requests()); n != 1 {
					t.Errorf("%d requests", n)
				}
				for ref, state := range f.Status().Providers {
					if state != "" && state != "ok" {
						t.Errorf("%s is %q", ref, state)
					}
				}
			})
		}
	}
}

// Keys and content stay out of the data directory, the log and the texts of errors.
func TestNothingLeaks(t *testing.T) {
	up := newUpstream(t, script)
	f := start(t, up, "openai", "anthropic")
	secret := []string{keyMark, f.LocalKey(), toolSecret, toolCookie, prompt, "chính tả", "xin chao", "xin chào", "Xong."}
	for _, client := range formats {
		converse(t, up, f.tool(up, client, client != provider.Chat), nil)
	}
	// Providers that quote everything they get.
	var failed []string
	for _, status := range []int{400, 401, 429, 500} {
		up.mu.Lock()
		up.fault = func(w http.ResponseWriter, r *http.Request, name string) bool {
			text, _ := json.Marshal(prompt + r.Header.Get("Authorization") + r.Header.Get("X-Api-Key"))
			w.WriteHeader(status)
			fmt.Fprintf(w, `{"error":{"type":"x","code":%s,"message":%s}}`, text, text)
			return true
		}
		up.mu.Unlock()
		for _, client := range formats {
			_, err := f.tool(up, client, true).send(t.Context())
			var refused *statusError
			if !errors.As(err, &refused) {
				t.Fatalf("status %d: %v", status, err)
			}
			for _, s := range secret {
				// The message of a refused request is for the tool, which knows its prompt.
				if strings.Contains(refused.body, s) && (status != 400 || !strings.Contains(prompt, s)) {
					t.Errorf("status %d: %q in the error %s", status, s, refused.body)
				}
			}
			failed = append(failed, refused.body)
		}
	}
	if len(failed) != 12 {
		t.Errorf("%d errors", len(failed))
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	log := f.log.String()
	if !strings.Contains(log, "model-of-openai") {
		t.Errorf("log:\n%s", log)
	}
	files := 0
	err := filepath.WalkDir(f.dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(path)
		if bytes.Contains(b, []byte("model-of-openai")) {
			files++
		}
		for _, s := range secret {
			if bytes.Contains(b, []byte(s)) {
				t.Errorf("%q is in %s", s, d.Name())
			}
		}
		return err
	})
	if err != nil || files == 0 {
		t.Errorf("%d files with the settings, %v", files, err)
	}
	for _, s := range secret {
		if strings.Contains(log, s) {
			t.Errorf("%q is in the log", s)
		}
	}
}
