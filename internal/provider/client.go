package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"unicode"
)

var (
	// ErrBadKey means the provider rejected the API key, or it is malformed.
	ErrBadKey = errors.New("API key was rejected")
	// ErrOffline means the provider could not be reached.
	ErrOffline = errors.New("cannot reach the provider")

	errRedirect = errors.New("provider redirected to another address")
)

const (
	maxBody      = 16 << 20
	maxRedirects = 10
)

// NormalizeKey trims the white space and invisible characters picked up when a key
// is pasted.
func NormalizeKey(s string) string {
	return strings.TrimFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || r == '\u200b' || r == '\ufeff'
	})
}

// Authorize adds the provider's headers to h. An empty key, as used by local
// servers, adds no credential.
func (d Definition) Authorize(h http.Header, key string) {
	if key != "" {
		h.Set(d.AuthHeader, d.AuthPrefix+key)
	}
	for name, value := range d.ExtraHeaders {
		h.Set(name, value)
	}
}

// Verify reports whether the provider accepts key. A rate limit or an empty
// balance still means the key was accepted.
func Verify(ctx context.Context, c *http.Client, d Definition, key string) error {
	u := d.VerifyURL
	if u == "" {
		u = d.ModelsURL
	}
	status, body, err := get(ctx, c, d, u, key)
	if err != nil {
		return err
	}
	if status == http.StatusPaymentRequired || status == http.StatusTooManyRequests {
		return nil
	}
	return statusErr(status, body)
}

// ListModels returns the sorted IDs of the models the provider offers.
func ListModels(ctx context.Context, c *http.Client, d Definition, key string) ([]string, error) {
	status, body, err := get(ctx, c, d, d.ModelsURL, key)
	if err != nil {
		return nil, err
	}
	if err := statusErr(status, body); err != nil {
		return nil, err
	}
	var list struct {
		Data json.RawMessage `json:"data"` // null is an empty list, as some local servers send
	}
	var models []struct {
		ID string `json:"id"`
	}
	// The decoder's error can quote the body, so it is not wrapped.
	if json.Unmarshal(body, &list) != nil || json.Unmarshal(list.Data, &models) != nil {
		return nil, errors.New("provider returned an unexpected model list")
	}
	ids := make([]string, 0, len(models))
	for _, m := range models {
		// Gemini prefixes its IDs with "models/".
		if id := strings.TrimPrefix(m.ID, "models/"); id != "" {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return slices.Compact(ids), nil
}

// statusErr maps a response status to an error that does not quote the body,
// which may echo the key.
func statusErr(status int, body []byte) error {
	switch {
	case status >= 200 && status < 300:
		return nil
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return ErrBadKey
	// Gemini answers a wrong key with 400 rather than 401.
	case status == http.StatusBadRequest && mentionsKey(body):
		return ErrBadKey
	default:
		return fmt.Errorf("provider returned HTTP %d", status)
	}
}

func mentionsKey(body []byte) bool {
	b := bytes.ToLower(body)
	return bytes.Contains(b, []byte("api key")) || bytes.Contains(b, []byte("api_key_invalid"))
}

// get sends an authorized GET and reads at most maxBody bytes of the answer.
// Transport errors are replaced, because they can quote what the server sent.
func get(ctx context.Context, c *http.Client, d Definition, url, key string) (int, []byte, error) {
	key = NormalizeKey(key)
	if strings.ContainsFunc(key, unicode.IsControl) {
		return 0, nil, ErrBadKey
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, nil, errors.New("provider URL is invalid")
	}
	d.Authorize(req.Header, key)

	resp, err := SameHostOnly(c).Do(req)
	if err != nil {
		return 0, nil, transportErr(ctx, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return 0, nil, transportErr(ctx, err)
	}
	if len(body) > maxBody {
		return 0, nil, errors.New("provider response is too large")
	}
	return resp.StatusCode, body, nil
}

func transportErr(ctx context.Context, err error) error {
	switch {
	case errors.Is(ctx.Err(), context.Canceled):
		return ctx.Err()
	case errors.Is(err, errRedirect):
		return errRedirect
	default:
		return ErrOffline
	}
}

// SameHostOnly returns a copy of c that does not follow a redirect to another
// host or scheme, which could send the key elsewhere or in clear text.
func SameHostOnly(c *http.Client) *http.Client {
	guarded := *c
	guarded.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		first := via[0].URL
		if req.URL.Host != first.Host || req.URL.Scheme != first.Scheme || len(via) >= maxRedirects {
			return errRedirect
		}
		return nil
	}
	return &guarded
}
