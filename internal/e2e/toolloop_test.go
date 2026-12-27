package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"drouter/internal/provider"
)

// This file has tool loops that lose the reasoning data of the provider. They run here
// with fake providers and in live_test.go with real ones.

// recorder keeps the bodies of the calls to providers, to look for reasoning data.
type recorder struct {
	next http.RoundTripper // nil for the network

	mu    sync.Mutex
	calls []*exchange
	down  string // this host answers 503
}

type exchange struct {
	host     string
	request  []byte
	response bytes.Buffer
}

func (r *recorder) RoundTrip(req *http.Request) (*http.Response, error) {
	next := r.next
	if next == nil {
		next = http.DefaultTransport
	}
	if req.Method != http.MethodPost {
		return next.RoundTrip(req)
	}
	body, err := io.ReadAll(req.Body)
	req.Body.Close()
	if err != nil {
		return nil, err
	}
	x := &exchange{host: req.URL.Host, request: body}
	r.mu.Lock()
	if r.down == x.host {
		r.mu.Unlock()
		return &http.Response{StatusCode: http.StatusServiceUnavailable, Header: http.Header{}, Body: http.NoBody, Request: req}, nil
	}
	r.calls = append(r.calls, x)
	r.mu.Unlock()
	req = req.Clone(req.Context())
	req.Body = io.NopCloser(bytes.NewReader(body))
	resp, err := next.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	resp.Body = struct {
		io.Reader
		io.Closer
	}{io.TeeReader(resp.Body, &x.response), resp.Body}
	return resp, nil
}

// breakLast takes the provider of the last call down.
func (r *recorder) breakLast() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.down = r.calls[len(r.calls)-1].host
}

// hosts lists the providers in the order of the calls, without repetitions.
func (r *recorder) hosts() (all []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, x := range r.calls {
		if len(all) == 0 || all[len(all)-1] != x.host {
			all = append(all, x.host)
		}
	}
	return all
}

// lost counts the answers with a tool call and the field whose next request does not
// have the field.
func (r *recorder) lost(field string) (n int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	filled := filledField(field)
	for i := range len(r.calls) - 1 {
		answer := r.calls[i].response.Bytes()
		called := bytes.Contains(answer, []byte(`"tool_calls"`)) || bytes.Contains(answer, []byte(`"tool_use"`))
		if called && filled.Match(answer) && !filled.Match(r.calls[i+1].request) {
			n++
		}
	}
	return n
}

// filledField matches a field with content. Without reasoning, an answer or a request
// can have the field too, as null or empty.
func filledField(field string) *regexp.Regexp {
	return regexp.MustCompile(`"` + field + `":\s*(\{|"[^"])`)
}

func (f *fixture) liveTool(format provider.Format, stream bool) *conversation {
	c := &conversation{format: format, stream: stream, url: f.url,
		header: http.Header{"Authorization": {"Bearer " + f.LocalKey()}, "User-Agent": {toolAgent}}}
	if format == provider.Messages {
		c.header.Set("Anthropic-Version", "2023-06-01")
	}
	return c
}

const editPrompt = "First read notes.txt with read_file. Then, in a second step, use edit_file to replace the wrong word helo by hello in it. " +
	"Make one tool call at a time. When the file is edited, answer with the word DONE."

// edit lets the model work on a file until it answers without a call. between may
// change the history before each further turn. It returns the number of tool turns.
func edit(ctx context.Context, c *conversation, between func()) (int, error) {
	file := "helo world\n"
	c.user(editPrompt)
	for turn := range 8 {
		if turn > 0 && between != nil {
			between()
		}
		a, err := c.send(ctx)
		if err != nil {
			return turn, fmt.Errorf("turn %d: %w", turn+1, err)
		}
		if len(a.calls) == 0 {
			switch {
			case file != "hello world\n":
				return turn, errors.New("the file was not edited")
			case strings.TrimSpace(a.text) == "":
				return turn, errors.New("the last answer is empty")
			}
			return turn, nil
		}
		var results []string
		for _, one := range a.calls {
			var args struct{ Path, Old, New string }
			result := "Error: unknown tool"
			switch err := json.Unmarshal([]byte(one.args), &args); {
			case err != nil:
				return turn, errors.New("the arguments of a call are not an object of strings")
			case one.name == "read_file":
				result = file
			case one.name == "edit_file" && args.Old != "" && strings.Contains(file, args.Old):
				file = strings.Replace(file, args.Old, args.New, 1)
				result = "The file was edited."
			case one.name == "edit_file":
				result = "Error: the old text is not in the file"
			}
			results = append(results, result)
		}
		c.results(a.calls, results)
	}
	return 8, errors.New("no end after 8 turns")
}

// restart replaces the engine by a new one on the same data directory. The reasoning
// data of the old one is gone.
func (f *fixture) restart() {
	f.t.Helper()
	if err := f.Close(); err != nil {
		f.t.Fatal(err)
	}
	f.open()
	f.listen()
}

// editAfterLoss is edit with a new engine between every tool call and its result. With
// forget, the tool does not send thinking blocks back either.
func editAfterLoss(ctx context.Context, f *fixture, c *conversation, forget bool) (int, error) {
	return edit(ctx, c, func() {
		f.restart()
		c.url = f.url
		if !forget {
			return
		}
		for _, m := range c.history {
			if m := m.(object); m["role"] == "assistant" {
				m["content"] = slices.DeleteFunc(list(m["content"]), func(b any) bool {
					kind := at(b, "type")
					return kind == "thinking" || kind == "redacted_thinking"
				})
			}
		}
	})
}

// editAcross is edit with the provider of the first tool call down from then on.
func editAcross(ctx context.Context, rec *recorder, c *conversation) (int, error) {
	first := true
	return edit(ctx, c, func() {
		if first {
			rec.breakLast()
		}
		first = false
	})
}

// lossFailure says what went wrong in a loop without reasoning data. text describes err.
func lossFailure(id string, turns int, err error, text string) string {
	var status *statusError
	if turns > 0 && errors.As(err, &status) && (status.status == http.StatusBadRequest || status.status == http.StatusUnprocessableEntity) {
		return fmt.Sprintf("%s REFUSED A HISTORY WITHOUT ITS REASONING DATA: %s", id, text)
	}
	return fmt.Sprintf("%s failed for another reason than missing reasoning data: %s", id, text)
}

// editScript is a model that does what editPrompt says.
var editScript = []answer{
	{calls: []call{{"_1", "read_file", `{"path":"notes.txt"}`}}},
	{calls: []call{{"_2", "edit_file", `{"path":"notes.txt","old":"helo","new":"hello"}`}}},
	{text: "DONE"},
}

// loopFixture is an engine with fake providers behind a recorder, and a tool for it.
func loopFixture(t *testing.T, format provider.Format, stream bool, ids ...string) (*fixture, *upstream, *recorder, *conversation) {
	up := newUpstream(t, editScript)
	up.agent[format] = toolAgent
	rec := &recorder{next: up}
	f := start(t, rec, ids...)
	c := f.liveTool(format, stream)
	switch format {
	case provider.Chat:
		c.extra = object{"max_tokens": maxTokens}
	case provider.Responses:
		c.extra = object{"max_output_tokens": maxTokens}
	}
	return f, up, rec, c
}

// A provider that wants its data back refuses the call, and the tests can tell. One that
// does not goes on.
func TestLoopAfterLoss(t *testing.T) {
	for _, client := range formats {
		for _, id := range []string{"gemini", "anthropic"} {
			for _, stream := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s to %s stream=%v", client, id, stream), func(t *testing.T) {
					f, up, rec, c := loopFixture(t, client, stream, id)
					up.refuse = true
					field := map[string]string{"gemini": "extra_content", "anthropic": "signature"}[id]
					turns, err := editAfterLoss(t.Context(), f, c, client == provider.Messages)
					// A tool that speaks Chat keeps the data itself.
					if id == "gemini" && client != provider.Chat {
						if text := lossFailure(id, turns, err, "x"); err == nil || !strings.Contains(text, "REFUSED") {
							t.Errorf("%d turns, %v", turns, err)
						}
						if n := rec.lost(field); n != 1 {
							t.Errorf("lost %d times", n)
						}
						return
					}
					if err != nil || turns != 2 {
						t.Errorf("%d turns, %v", turns, err)
					}
					want := 2
					if id == "gemini" {
						want = 0
					}
					if n := rec.lost(field); n != want {
						t.Errorf("lost %d times, want %d", n, want)
					}
				})
			}
		}
	}
}

func TestLoopAcrossProviders(t *testing.T) {
	for _, client := range formats {
		for _, ids := range [][]string{{"gemini", "anthropic"}, {"anthropic", "gemini"}, {"openai", "gemini"}} {
			t.Run(fmt.Sprintf("%s %v", client, ids), func(t *testing.T) {
				_, up, rec, c := loopFixture(t, client, true, ids...)
				up.refuse = true
				if turns, err := editAcross(t.Context(), rec, c); err != nil || turns != 2 {
					t.Errorf("%d turns, %v", turns, err)
				}
				if used := rec.hosts(); len(used) != 2 || hosts[used[0]] != ids[0] || hosts[used[1]] != ids[1] {
					t.Errorf("used %v", used)
				}
			})
		}
	}
}

func TestLossFailure(t *testing.T) {
	refused := fmt.Errorf("turn 2: %w", &statusError{status: 400})
	for _, c := range []struct {
		turns int
		err   error
		want  bool
	}{
		{1, refused, true}, {0, refused, false}, {1, &statusError{status: 502}, false}, {2, errors.New("the file was not edited"), false},
	} {
		if got := strings.Contains(lossFailure("x", c.turns, c.err, ""), "REFUSED"); got != c.want {
			t.Errorf("%d, %v: %v", c.turns, c.err, got)
		}
	}
}
