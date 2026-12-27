package router

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"unicode/utf8"

	"drouter/internal/config"
	"drouter/internal/provider"
	"drouter/internal/translate"
)

const (
	charsPerToken = 4
	imageTokens   = 1600
)

// CountTokens answers a Messages count_tokens request. If the entry that would be
// used first has such an endpoint it is asked, and otherwise, or if that fails, the
// count is an estimate. An entry that is resting is never asked. The health of the entry is not changed.
func (r *Router) CountTokens(ctx context.Context, body []byte, model string, h http.Header) ([]byte, error) {
	settings := r.deps.Settings()
	refs, _, err := resolve(settings, model)
	if err != nil {
		return nil, err
	}
	if i := slices.IndexFunc(refs, r.health.usable); i >= 0 {
		if counted := r.countUpstream(ctx, settings, refs[i], body, h); counted != nil {
			return counted, nil
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	n, err := estimateTokens(body)
	if err != nil {
		return nil, err
	}
	return fmt.Appendf(nil, `{"input_tokens":%d}`, n), nil
}

// countUpstream returns the provider's answer, or nil if there is none.
func (r *Router) countUpstream(ctx context.Context, settings config.Settings, ref config.ModelRef, body []byte, h http.Header) []byte {
	configured, def, failed := lookup(settings, ref.Provider)
	if failed != nil || def.CountTokensURL == "" {
		return nil
	}
	translated, err := translate.Request(provider.Messages, provider.Messages, body, ref.Model)
	if err != nil {
		return nil
	}
	key, failed := r.key(configured)
	if failed != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, r.limits.header)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, def.CountTokensURL, bytes.NewReader(translated.Body))
	if err != nil {
		return nil
	}
	req.Header = upstreamHeader(def, key, h, false)
	resp, err := r.client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
	var count struct {
		InputTokens *int `json:"input_tokens"`
	}
	if err != nil || resp.StatusCode != http.StatusOK || json.Unmarshal(answer, &count) != nil || count.InputTokens == nil {
		return nil
	}
	return answer
}

// estimateTokens guesses the size of a Messages request from its text.
func estimateTokens(body []byte) (int, error) {
	var request map[string]json.RawMessage
	if json.Unmarshal(body, &request) != nil || request == nil {
		return 0, fmt.Errorf("%w: body is not a JSON object", translate.ErrInvalid)
	}
	var e estimate
	e.content(request["system"])
	var messages []struct {
		Content json.RawMessage `json:"content"`
	}
	_ = json.Unmarshal(request["messages"], &messages) // counts what can be read
	for _, m := range messages {
		e.content(m.Content)
	}
	var tools []json.RawMessage
	_ = json.Unmarshal(request["tools"], &tools)
	for _, tool := range tools {
		e.json(tool)
	}
	return e.chars/charsPerToken + e.images*imageTokens, nil
}

func text(raw []byte) string {
	var s string
	_ = json.Unmarshal(raw, &s)
	return s
}

type estimate struct{ chars, images int }

// content counts a string or an array of blocks. Encoded data is left out.
func (e *estimate) content(raw json.RawMessage) {
	if s := text(raw); s != "" {
		e.chars += utf8.RuneCountInString(s)
		return
	}
	var blocks []struct {
		Type     string          `json:"type"`
		Text     string          `json:"text"`
		Thinking string          `json:"thinking"`
		Name     string          `json:"name"`
		Input    json.RawMessage `json:"input"`
		Content  json.RawMessage `json:"content"`
		Source   struct {
			Type    string          `json:"type"`
			Data    string          `json:"data"`
			Content json.RawMessage `json:"content"`
		} `json:"source"`
	}
	_ = json.Unmarshal(raw, &blocks)
	for _, b := range blocks {
		if b.Type == "image" {
			e.images++
			continue
		}
		e.chars += utf8.RuneCountInString(b.Text) + utf8.RuneCountInString(b.Thinking) + utf8.RuneCountInString(b.Name)
		e.json(b.Input)
		e.content(b.Content)
		if b.Source.Type == "text" {
			e.chars += utf8.RuneCountInString(b.Source.Data)
		}
		e.content(b.Source.Content)
	}
}

// json counts a value in its compact form without escapes.
func (e *estimate) json(raw json.RawMessage) {
	var v any
	if len(raw) == 0 || json.Unmarshal(raw, &v) != nil {
		return
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if enc.Encode(v) == nil {
		e.chars += utf8.RuneCount(b.Bytes()) - 1 // the line break
	}
}
