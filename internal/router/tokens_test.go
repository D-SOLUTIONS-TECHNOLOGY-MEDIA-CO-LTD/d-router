package router

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"drouter/internal/translate"
)

func TestCountTokens(t *testing.T) {
	f := newFixture(t, "anthropic/a", first)
	f.handle("anthropic", reply(200, `{"input_tokens":42}`))
	body := []byte(`{"model":"main","messages":[{"role":"user","content":"12345678"}]}`)
	count := func(model string) string {
		t.Helper()
		got, err := f.CountTokens(context.Background(), body, model, toolHeader)
		if err != nil {
			t.Fatal(err)
		}
		return string(got)
	}
	const estimate = `{"input_tokens":2}`

	if got := count("main"); got != `{"input_tokens":42}` {
		t.Errorf("got %s", got)
	}
	r := f.seen("anthropic")[0]
	if r.path != "/v1/messages/count_tokens" || !strings.Contains(r.body, `"model":"a"`) ||
		r.header.Get("X-Api-Key") != "key-anthropic" || r.header.Get("User-Agent") != "tool/1" || r.header.Get("Cookie") != "" {
		t.Errorf("request = %+v", r)
	}
	if got := count(first); got != estimate {
		t.Errorf("other provider: %s", got)
	}

	for name, h := range map[string]http.HandlerFunc{
		"status": reply(500, ""), "html": reply(200, "<html>"), "no count": reply(200, `{}`), "bad key": reply(401, ""),
	} {
		f.handle("anthropic", h)
		if got := count("main"); got != estimate {
			t.Errorf("%s: %s", name, got)
		}
		f.wantState("anthropic", StateOK)
		f.wantState("anthropic/a", StateOK)
	}

	// While the first entry is skipped, the next one decides.
	f.handle("anthropic", reply(500, ""))
	f.chat("main")
	calls := len(f.seen("anthropic"))
	if got := count("main"); got != estimate || len(f.seen("anthropic")) != calls {
		t.Errorf("skipped entry: %s", got)
	}

	// When all are, none is asked.
	f.settings.Main = f.settings.Main[:1]
	if got := count("main"); got != estimate || len(f.seen("anthropic")) != calls {
		t.Errorf("all skipped: %s", got)
	}

	var unknown *UnknownModelError
	if _, err := f.CountTokens(context.Background(), body, "x", nil); !errors.As(err, &unknown) {
		t.Errorf("unknown model: %v", err)
	}
	if _, err := f.CountTokens(context.Background(), []byte(`[`), "main", nil); !errors.Is(err, translate.ErrInvalid) {
		t.Errorf("invalid body: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	f.Reset("anthropic")
	if _, err := f.CountTokens(ctx, body, "main", nil); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
}

func TestEstimateTokens(t *testing.T) {
	data := strings.Repeat("A", 9000)
	image := `{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + data + `"}}`
	for body, want := range map[string]int{
		`{}`:                    0,
		`{"system":"12345678"}`: 2,
		`{"system":[{"type":"text","text":"tiếng Việt!!"}]}`:                                                                        3,
		`{"messages":[{"role":"assistant","content":[{"type":"tool_use","name":"abcd","input":{ "k": "\u1ec7<>" }}]}]}`:             3, // abcd{"k":"ệ<>"}
		`{"messages":[{"role":"user","content":[` + image + `,{"type":"text","text":"1234"}]}]}`:                                    1601,
		`{"messages":[{"role":"user","content":[{"type":"tool_result","content":[` + image + `,{"type":"text","text":"1234"}]}]}]}`: 1601,
		`{"messages":[{"role":"user","content":[{"type":"document","source":{"type":"base64","data":"` + data + `"}}]}]}`:           0,
		`{"messages":[{"role":"user","content":[{"type":"document","source":{"type":"text","data":"12345678"}}]}]}`:                 2,
		`{"tools":[{"name":"abc","description":"d"}]}`:                                                                              8,
	} {
		if got, err := estimateTokens([]byte(body)); err != nil || got != want {
			t.Errorf("%.80s: %d, %v, want %d", body, got, err, want)
		}
	}
}
