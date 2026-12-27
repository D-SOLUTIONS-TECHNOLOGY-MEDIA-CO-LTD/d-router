//go:build live

package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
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

// liveEngine starts an engine with these real providers, or skips the test.
func liveEngine(t *testing.T, ids ...string) (*fixture, *recorder, []config.ModelRef) {
	t.Helper()
	for _, id := range ids {
		if liveValue(id, "KEY") == "" {
			t.Skipf("no key in DROUTER_LIVE_%s_KEY", strings.ToUpper(id))
		}
	}
	rec := &recorder{}
	f := open(t, rec)
	var refs []config.ModelRef
	for _, id := range ids {
		if err := f.AddProvider(t.Context(), config.Provider{ID: id, Preset: id}, liveValue(id, "KEY")); err != nil {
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
		t.Logf("%s: model %s", id, model)
		refs = append(refs, config.ModelRef{Provider: id, Model: model})
	}
	if err := f.SetRoutes(refs, nil, nil); err != nil {
		t.Fatal(err)
	}
	f.listen()
	return f, rec, refs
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

// The engine keeps reasoning data only in memory. Here it is replaced between every tool
// call and its result, as by a restart of D-Router. A failure means that the user cannot
// go on with a running task then.
func TestLiveReasoningLost(t *testing.T) {
	for id, field := range map[string]string{"gemini": "extra_content", "deepseek": "reasoning_content"} {
		t.Run(id, func(t *testing.T) {
			// A tool that speaks Chat keeps the data itself.
			for _, format := range []provider.Format{provider.Messages, provider.Responses} {
				t.Run(string(format), func(t *testing.T) {
					f, rec, _ := liveEngine(t, id)
					turns, err := editAfterLoss(liveContext(t), f, f.liveTool(format, true), false)
					reportLoss(t, rec, id, field, turns, err)
				})
			}
		})
	}
	t.Run("anthropic", func(t *testing.T) {
		// Tools send thinking back themselves. The second case is a tool that does not.
		for _, forget := range []bool{false, true} {
			t.Run(fmt.Sprintf("forget=%v", forget), func(t *testing.T) {
				f, rec, _ := liveEngine(t, "anthropic")
				// Which of the two a model takes depends on its age.
				for _, thinking := range []object{{"type": "enabled", "budget_tokens": 1024}, {"type": "adaptive"}} {
					c := f.liveTool(provider.Messages, true)
					c.extra = object{"thinking": thinking}
					turns, err := editAfterLoss(liveContext(t), f, c, forget)
					if turns == 0 && err != nil {
						t.Logf("thinking %v is not for this model: %s", thinking["type"], explain("anthropic", err))
						continue
					}
					if forget {
						reportLoss(t, rec, "anthropic", "signature", turns, err)
					} else if err != nil {
						t.Errorf("anthropic, with its thinking in the history: %s", explain("anthropic", err))
					}
					return
				}
				t.Error("neither form of thinking works")
			})
		}
	})
}

// reportLoss fails the test if a loop without reasoning data did not end well.
func reportLoss(t *testing.T, rec *recorder, id, field string, turns int, err error) {
	t.Helper()
	if n := rec.lost(field); n > 0 {
		t.Logf("%s was missing in %d requests", field, n)
	} else {
		t.Logf("NOT CHECKED: no answer with a tool call had %s, or it was sent back", field)
	}
	if err != nil {
		t.Error(lossFailure(id, turns, err, explain(id, err)))
	}
}

// The provider of a running tool loop goes down after the first tool call. The next one
// gets a history that has calls of someone else and no reasoning data of its own. With
// keys for more than two providers, each is the next one once.
func TestLiveFailoverInToolLoop(t *testing.T) {
	var ids []string
	for _, id := range provider.Presets() {
		if liveValue(id, "KEY") != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) < 2 {
		t.Skipf("keys for two providers are needed, there are %d", len(ids))
	}
	for i, from := range ids {
		to := ids[(i+1)%len(ids)]
		for _, format := range formats {
			t.Run(fmt.Sprintf("%s to %s, %s", from, to, format), func(t *testing.T) {
				f, rec, _ := liveEngine(t, from, to)
				turns, err := editAcross(liveContext(t), rec, f.liveTool(format, true))
				used := rec.hosts()
				if err != nil && len(used) < 2 {
					t.Fatalf("%s failed before the failover: %s", from, explain(from, err))
				}
				if err != nil {
					t.Fatalf("after %s: %s", from, lossFailure(to, turns, err, explain(to, err)))
				}
				if len(used) != 2 {
					t.Errorf("used %v, want two providers", used)
				}
			})
		}
	}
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
	_, _, refs := liveEngine(t, "openrouter")
	for _, stream := range []bool{false, true} {
		c := &conversation{format: provider.Messages, stream: stream, url: "https://openrouter.ai/api",
			header: http.Header{"Authorization": {"Bearer " + liveValue("openrouter", "KEY")}, "Anthropic-Version": {"2023-06-01"}},
			extra:  object{"model": refs[0].Model}}
		if turns, err := edit(liveContext(t), c, nil); err != nil {
			t.Logf("RESULT stream=%v: failed, %s", stream, explain("openrouter", err))
		} else {
			t.Logf("RESULT stream=%v: works, %d tool turns", stream, turns)
		}
	}
}
