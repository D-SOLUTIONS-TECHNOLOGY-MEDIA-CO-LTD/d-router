package router

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"drouter/internal/provider"
	"drouter/internal/translate"
)

const (
	errorCooldown  = 30 * time.Second
	limitCooldown  = 60 * time.Second // a rate limit without a usable Retry-After
	maxRetryAfter  = 10 * time.Minute
	maxMessage     = 1000 // characters
	minRedacted    = 8    // bytes
	contextCode    = "context_length_exceeded"
	contextMessage = "prompt is too long"
)

// ErrInterrupted reports a response that broke after content was sent.
var ErrInterrupted = errors.New("the response was interrupted")

// ErrProviderChanged is for Deps.Key: the provider was removed, or has got another
// preset or address, since the call began.
var ErrProviderChanged = errors.New("the provider was changed")

// UnknownModelError reports a model name that is not set up (HTTP 404).
type UnknownModelError struct {
	Model string
	Valid []string
}

func (e *UnknownModelError) Error() string {
	// The name is not echoed: it could be a key pasted by mistake.
	return "unknown model; use one of: " + strings.Join(e.Valid, ", ")
}

// ExhaustedError reports that no entry could answer. Status is the one to give to
// the tool: that of the last failure, or 502 or 504 if there was no HTTP error. A
// problem with the key or the payment is 502 as well; Attempts has the real status.
type ExhaustedError struct {
	Attempts []Attempt // empty if no model has been set up
	Status   int
}

func (e *ExhaustedError) Error() string {
	if len(e.Attempts) == 0 {
		return "no model has been set up in D-Router"
	}
	parts := make([]string, len(e.Attempts))
	for i, a := range e.Attempts {
		parts[i] = a.Ref.String() + ": " + a.Reason
		if a.Status >= 400 {
			parts[i] += fmt.Sprintf(" (HTTP %d)", a.Status)
		}
	}
	return "no model could answer: " + strings.Join(parts, "; ")
}

// RejectedError reports a request the provider refused for a reason that another
// provider would not change. Its text is generic and safe to log.
type RejectedError struct {
	Status int
	body   []byte
}

func (e *RejectedError) Error() string {
	return fmt.Sprintf("the provider rejected the request (HTTP %d)", e.Status)
}

// Body is the response for the tool, in its own format. It contains the message of
// the provider, which can quote the request: send it to the tool only, and never
// log or store it.
func (e *RejectedError) Body() []byte { return e.body }

// errorStatus returns the HTTP status for an error of Do, or 0 for one that stopped
// the call.
func errorStatus(err error) int {
	var rejected *RejectedError
	var exhausted *ExhaustedError
	var unknown *UnknownModelError
	switch {
	case errors.As(err, &rejected):
		return rejected.Status
	case errors.As(err, &exhausted):
		return exhausted.Status
	case errors.As(err, &unknown):
		return http.StatusNotFound
	case errors.Is(err, translate.ErrInvalid):
		return http.StatusBadRequest
	}
	return 0
}

// failure is why an entry could not answer.
type failure struct {
	status  int    // of the upstream, 0 without an answer
	reason  string // short and fixed, it is stored and shown
	timeout bool
	state   State         // to record; empty leaves the health as it is
	rest    time.Duration // of a cooldown
	final   error         // ends the call instead of trying the next entry
}

func (f *failure) clientStatus() int {
	switch {
	case f.state == StateCheckKey:
		// Tools take 401 and the like as a problem of their own login.
		return http.StatusBadGateway
	case f.status >= 400:
		return f.status
	case f.timeout:
		return http.StatusGatewayTimeout
	}
	return http.StatusBadGateway
}

// broken is a failure that the next request may not see again.
func broken(status int, reason string) *failure {
	return &failure{status: status, reason: reason, state: StateCooldown, rest: errorCooldown}
}

func badKey(status int) *failure {
	return &failure{status: status, reason: "API key rejected", state: StateCheckKey}
}

// statusFailure classifies an HTTP error status, or returns nil if the request
// itself was refused.
func statusFailure(status int, h http.Header, now time.Time) *failure {
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return badKey(status)
	case status == http.StatusPaymentRequired:
		return &failure{status: status, reason: "payment required", state: StateCheckKey}
	case status == http.StatusNotFound:
		return &failure{status: status, reason: "model not found", state: StateModelUnavailable}
	case status == http.StatusTooManyRequests:
		rest := retryAfter(h.Get("Retry-After"), now)
		return &failure{status: status, reason: "rate limited", state: StateCooldown, rest: rest}
	case status == http.StatusRequestTimeout:
		return broken(status, "timed out")
	case status >= 500:
		return broken(status, "server error")
	case status >= 400:
		return nil
	}
	return broken(status, "unreadable response") // a redirect without a target
}

// retryAfter reads seconds or an HTTP date.
func retryAfter(value string, now time.Time) time.Duration {
	value = strings.TrimSpace(value)
	var rest time.Duration
	if seconds, err := strconv.Atoi(value); err == nil {
		// Clamped before the multiplication, which could overflow.
		rest = time.Duration(min(max(seconds, 0), int(maxRetryAfter/time.Second))) * time.Second
	} else if date, err := http.ParseTime(value); err == nil {
		rest = date.Sub(now)
	} else {
		return limitCooldown
	}
	return min(max(rest, 0), maxRetryAfter)
}

// contextOverflow reports that the conversation is too long for the model. Tools
// react to it by compacting.
func contextOverflow(e provider.APIError) bool {
	// The code or type can be longer, as in exceed_context_size_error.
	s := strings.ToLower(e.Code + "\n" + e.Type + "\n" + e.Message)
	for _, sign := range []string{
		contextCode, contextMessage, "maximum context length", "exceed_context_size", "exceed context limit",
	} {
		if strings.Contains(s, sign) {
			return true
		}
	}
	return strings.Contains(s, "input token count") && strings.Contains(s, "exceeds the maximum") // Gemini
}

// redact removes the key from a message, also where it is escaped. Very short keys,
// as local servers use, are no secret and could be a part of any word.
func redact(message, key string) string {
	if len(key) < minRedacted {
		return message
	}
	var plain bytes.Buffer
	enc := json.NewEncoder(&plain)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(key) // a string, cannot fail
	html, _ := json.Marshal(key)
	inner := strings.TrimSuffix(plain.String(), "\n")
	for _, form := range []string{
		key, url.QueryEscape(key), url.PathEscape(key), inner[1 : len(inner)-1], string(html[1 : len(html)-1]),
	} {
		message = strings.ReplaceAll(message, form, "[redacted]")
	}
	return message
}

// rejection builds the failure for a request the provider refused with e.
func (a *attempt) rejection(status, clientStatus int, e provider.APIError) *failure {
	overflow := contextOverflow(e)
	if e.Wrapped != nil && contextOverflow(*e.Wrapped) {
		e, overflow = *e.Wrapped, true
	}
	// Before cutting, which could leave a part of the key.
	message, code, reason := redact(e.Message, a.key), "", "request rejected"
	if strings.TrimSpace(message) == "" {
		message = fmt.Sprintf("The provider rejected the request (HTTP %d).", clientStatus)
	}
	if overflow {
		code, reason = contextCode, "context limit exceeded"
		if a.call.Client == provider.Messages && !strings.HasPrefix(message, contextMessage) {
			message = contextMessage + ": " + message
		}
	}
	if runes := []rune(message); len(runes) > maxMessage {
		message = string(runes[:maxMessage])
	}
	return &failure{status: status, reason: reason, final: &RejectedError{
		Status: clientStatus,
		body:   translate.ErrorBodyWithCode(a.call.Client, clientStatus, message, code),
	}}
}

// badReply classifies a 200 response whose body or event raw could not be used. A
// context overflow can be reported this way too.
func (a *attempt) badReply(raw []byte) *failure {
	e := provider.ParseAPIError(raw)
	if contextOverflow(e) || e.Wrapped != nil && contextOverflow(*e.Wrapped) {
		return a.rejection(http.StatusOK, http.StatusBadRequest, e)
	}
	return broken(http.StatusOK, "unreadable response")
}
