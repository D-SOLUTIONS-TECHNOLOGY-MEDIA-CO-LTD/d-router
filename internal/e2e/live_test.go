//go:build live

package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"drouter/internal/config"
	"drouter/internal/provider"
)

// These tests call real providers and cost a little money. Each provider needs its key
// in a variable and is skipped without it:
//
//	DROUTER_LIVE_OPENAI_KEY, DROUTER_LIVE_ANTHROPIC_KEY, DROUTER_LIVE_GEMINI_KEY,
//	DROUTER_LIVE_OPENROUTER_KEY, DROUTER_LIVE_DEEPSEEK_KEY
//
// DROUTER_LIVE_<PROVIDER>_MODEL chooses the model; otherwise a small one is taken from
// the provider's own list. Run them with
//
//	go test -tags live -run Live -v ./internal/e2e

// smallModels says which model to take if none is given: the last match in the list.
var smallModels = map[string]*regexp.Regexp{
	"openai":     regexp.MustCompile(`^gpt-[0-9.]+-mini$|^gpt-mini`),
	"anthropic":  regexp.MustCompile(`haiku`),
	"gemini":     regexp.MustCompile(`^gemini-[a-z0-9.-]*flash(-latest)?$|^gemini-flash`),
	"openrouter": regexp.MustCompile(`^openai/gpt-[0-9.]+-mini$|-mini$`),
	"deepseek":   regexp.MustCompile(`^deepseek`),
}

func liveValue(id, what string) string {
	return provider.NormalizeKey(os.Getenv("DROUTER_LIVE_" + strings.ToUpper(id) + "_" + what))
}

// recorder keeps the bodies of the calls to a provider, to look for reasoning data.
type recorder struct {
	mu    sync.Mutex
	calls []*exchange
}

type exchange struct {
	request  []byte
	response bytes.Buffer
}

func (r *recorder) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodPost {
		return http.DefaultTransport.RoundTrip(req)
	}
	body, err := io.ReadAll(req.Body)
	req.Body.Close()
	if err != nil {
		return nil, err
	}
	x := &exchange{request: body}
	r.mu.Lock()
	r.calls = append(r.calls, x)
	r.mu.Unlock()
	req = req.Clone(req.Context())
	req.Body = io.NopCloser(bytes.NewReader(body))
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	resp.Body = struct {
		io.Reader
		io.Closer
	}{io.TeeReader(resp.Body, &x.response), resp.Body}
	return resp, nil
}

// liveEngine starts an engine with one real provider, or skips the test.
func liveEngine(t *testing.T, id string) (*fixture, *recorder, string) {
	t.Helper()
	key := liveValue(id, "KEY")
	if key == "" {
		t.Skipf("no key in DROUTER_LIVE_%s_KEY", strings.ToUpper(id))
	}
	rec := &recorder{}
	f := open(t, rec)
	if err := f.AddProvider(t.Context(), config.Provider{ID: id, Preset: id}, key); err != nil {
		t.Fatal(err) // its texts have no key
	}
	model := liveValue(id, "MODEL")
	if model == "" {
		all, err := f.Models(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range slices.Backward(all) {
			if smallModels[id].MatchString(name) {
				model = name
				break
			}
		}
		if model == "" {
			t.Fatalf("no small model found, choose one with DROUTER_LIVE_%s_MODEL", strings.ToUpper(id))
		}
	}
	t.Logf("model %s", model)
	if err := f.SetRoutes([]config.ModelRef{{Provider: id, Model: model}}, nil, nil); err != nil {
		t.Fatal(err)
	}
	f.listen()
	return f, rec, model
}

func (f *fixture) liveTool(format provider.Format, stream bool) *conversation {
	c := &conversation{format: format, stream: stream, url: f.url,
		header: http.Header{"Authorization": {"Bearer " + f.LocalKey()}, "User-Agent": {toolAgent}}}
	if format == provider.Messages {
		c.header.Set("Anthropic-Version", "2023-06-01")
	}
	return c
}

// explain describes an error for the test log, with the start of the provider's message
// and without the key.
func explain(id string, err error) string {
	var status *statusError
	if !errors.As(err, &status) {
		return err.Error()
	}
	var body object
	_ = json.Unmarshal([]byte(status.body), &body)
	message := []rune(strings.ReplaceAll(str(at(body, "error", "message")), liveValue(id, "KEY"), "****"))
	return fmt.Sprintf("%v: %s", err, string(message[:min(len(message), 300)]))
}

func liveContext(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	t.Cleanup(cancel)
	return ctx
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

// checkReasoning looks whether what a provider wants back came back: the field of a
// tool call answer has to be in the next request.
func checkReasoning(t *testing.T, rec *recorder, field string) {
	t.Helper()
	rec.mu.Lock()
	defer rec.mu.Unlock()
	mark := []byte(`"` + field + `"`)
	checked := 0
	for i := range len(rec.calls) - 1 {
		answer := rec.calls[i].response.Bytes()
		if !bytes.Contains(answer, []byte(`"tool_calls"`)) || !bytes.Contains(answer, mark) {
			continue
		}
		checked++
		if !bytes.Contains(rec.calls[i+1].request, mark) {
			t.Errorf("%s came with the calls of answer %d and is not in the next request", field, i+1)
		}
	}
	if checked == 0 {
		t.Logf("NOT CHECKED: no answer with tool calls had %s", field)
	} else {
		t.Logf("%s was sent back %d times", field, checked)
	}
}

func TestLive(t *testing.T) {
	reasoning := map[string]string{"gemini": "extra_content", "deepseek": "reasoning_content"}
	for _, id := range provider.Presets() {
		t.Run(id, func(t *testing.T) {
			f, rec, _ := liveEngine(t, id)
			for _, format := range formats {
				for _, stream := range []bool{false, true} {
					t.Run(fmt.Sprintf("%s stream=%v", format, stream), func(t *testing.T) {
						c := f.liveTool(format, stream)
						c.user("Answer with the single word: pong")
						a, err := c.send(liveContext(t))
						if err != nil {
							t.Fatalf("text: %s", explain(id, err))
						}
						if !strings.Contains(strings.ToLower(a.text), "pong") {
							t.Errorf("text: an answer of %d characters without the word", len(a.text))
						}

						rec.mu.Lock()
						rec.calls = nil
						rec.mu.Unlock()
						turns, err := edit(liveContext(t), f.liveTool(format, stream), nil)
						if err != nil {
							t.Fatalf("tools: %s", explain(id, err))
						}
						if turns < 2 {
							t.Errorf("%d tool turns, want 2", turns)
						}
						// A tool that speaks Chat keeps the data itself.
						if field := reasoning[id]; field != "" && format != provider.Chat {
							checkReasoning(t, rec, field)
						}
					})
				}
			}
		})
	}
}

// After a failover, history in the middle of a tool loop has no thinking blocks that
// Anthropic knows, while the tool still asks for thinking.
func TestLiveAnthropicThinkingMissing(t *testing.T) {
	f, _, _ := liveEngine(t, "anthropic")
	var last error
	// Which of the two a model takes depends on its age.
	for _, thinking := range []object{{"type": "enabled", "budget_tokens": 1024}, {"type": "adaptive"}} {
		c := f.liveTool(provider.Messages, true)
		c.extra = object{"thinking": thinking}
		turns, err := edit(liveContext(t), c, func() {
			for _, m := range c.history {
				m := m.(object)
				if m["role"] != "assistant" {
					continue
				}
				// As another provider would have left it: thinking without a signature.
				blocks := []any{object{"type": "thinking", "thinking": "I will use a tool.", "signature": ""}}
				for _, b := range list(m["content"]) {
					if kind := at(b, "type"); kind != "thinking" && kind != "redacted_thinking" {
						blocks = append(blocks, b)
					}
				}
				m["content"] = blocks
			}
		})
		if err == nil {
			t.Logf("thinking %v: accepted, %d tool turns", thinking["type"], turns)
			return
		}
		last = err
		t.Logf("thinking %v: %s", thinking["type"], explain("anthropic", err))
	}
	t.Errorf("neither form works: %s", explain("anthropic", last))
}

// Tools of the Chat format may set both. Some models of Anthropic take only one.
func TestLiveAnthropicSampling(t *testing.T) {
	f, _, _ := liveEngine(t, "anthropic")
	for _, extra := range []object{{"temperature": 0.5}, {"top_p": 0.9}, {"temperature": 0.5, "top_p": 0.9}} {
		c := f.liveTool(provider.Chat, false)
		c.extra = extra
		c.user("Answer with the single word: pong")
		if _, err := c.send(liveContext(t)); err != nil {
			t.Errorf("%v: %s", extra, explain("anthropic", err))
		}
	}
}

// OpenRouter also has a Messages endpoint. It is called directly, D-Router does not use
// it. The result is only logged: it decides whether the catalogue should have it.
func TestLiveOpenRouterMessages(t *testing.T) {
	_, _, model := liveEngine(t, "openrouter")
	for _, stream := range []bool{false, true} {
		c := &conversation{format: provider.Messages, stream: stream, url: "https://openrouter.ai/api",
			header: http.Header{"Authorization": {"Bearer " + liveValue("openrouter", "KEY")}, "Anthropic-Version": {"2023-06-01"}},
			extra:  object{"model": model}}
		if turns, err := edit(liveContext(t), c, nil); err != nil {
			t.Logf("RESULT stream=%v: failed, %s", stream, explain("openrouter", err))
		} else {
			t.Logf("RESULT stream=%v: works, %d tool turns", stream, turns)
		}
	}
}
