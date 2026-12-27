package translate

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"drouter/internal/provider"
	"drouter/internal/sse"
)

// Usage is the token count of one response. In is the total prompt, including
// tokens read from or written to a cache.
type Usage struct{ In, Out int }

// Stream translates the events of one upstream response.
//
// Events returned while HasContent is false, as in a passed-through stream, must
// be held by the caller and sent on once there is content or the stream ends
// normally. Until then it can discard them and switch to another provider.
type Stream interface {
	// Push translates one upstream event. After an error the stream is dead and
	// the caller ends it with Finish(err). Errors never quote the upstream.
	Push(sse.Event) ([]sse.Event, error)
	// Finish ends the stream; a nil cause means the upstream closed it. Unless
	// the response was complete, the result is an error event.
	Finish(cause error) []sse.Event
	// HasContent reports whether text, tool or thinking content was returned.
	HasContent() bool
	Usage() Usage
}

var (
	errUpstream    = errors.New("upstream reported an error")
	errUndecodable = errors.New("upstream sent data that cannot be decoded")
	errContent     = errors.New("upstream sent unsupported content")
	errToolCall    = errors.New("upstream sent an invalid tool call")
	errBuffer      = errors.New("upstream response exceeds the 16 MiB buffer")
)

var responses = map[pair]func(body []byte, model string, h Hints) ([]byte, Usage, error){
	{client: provider.Messages, upstream: provider.Chat}: chatToMessagesResponse,
}

var streams = map[pair]func(model string, h Hints) Stream{
	{client: provider.Messages, upstream: provider.Chat}: newChatToMessages,
}

func unsupportedResponse(upstream, client provider.Format) error {
	return fmt.Errorf("unsupported response translation from %s to %s", upstream, client)
}

// Response translates a complete response body. model is the name reported to the
// client. A body in the client's own format is returned unchanged.
func Response(upstream, client provider.Format, body []byte, model string, h Hints) ([]byte, Usage, error) {
	if upstream == client {
		usage, err := inspectResponse(client, body)
		if err != nil {
			return nil, Usage{}, err
		}
		return body, usage, nil
	}
	convert := responses[pair{client, upstream}]
	if convert == nil {
		return nil, Usage{}, unsupportedResponse(upstream, client)
	}
	return convert(body, model, h)
}

// NewStream returns the translator for one streaming response. model is the name
// reported to the client. Events in the client's own format are left unchanged.
func NewStream(upstream, client provider.Format, model string, h Hints) Stream {
	if upstream == client {
		return &passthrough{format: client}
	}
	if create := streams[pair{client, upstream}]; create != nil {
		return create(model, h)
	}
	return &passthrough{format: client, failed: unsupportedResponse(upstream, client)}
}

// checkObject rejects anything but a JSON object.
func checkObject(data []byte) error {
	if !json.Valid(data) || bytes.TrimLeft(data, " \t\r\n")[0] != '{' {
		return errUndecodable
	}
	return nil
}

// present reports whether an optional JSON value is there and not null.
func present(raw json.RawMessage) bool { return len(raw) > 0 && string(raw) != "null" }

// jsonEvent encodes a named event. Its values are strings, numbers and JSON that
// is already validated, so encoding cannot fail.
func jsonEvent(name string, v any) sse.Event {
	data, _ := marshal(v)
	return sse.Event{Name: name, Data: data}
}

// failure is the error event that ends a broken stream. It carries only a generic
// message, because cause may describe upstream internals.
func failure(client provider.Format, cause error, sequence int) sse.Event {
	message := "The upstream response failed before it was complete."
	if cause == nil {
		message = "The upstream response ended before it was complete."
	}
	switch client {
	case provider.Messages:
		return sse.Event{Name: "error", Data: ErrorBody(client, http.StatusBadGateway, message)}
	case provider.Responses:
		return jsonEvent("error", map[string]any{
			"type": "error", "code": "server_error", "message": message, "param": nil, "sequence_number": sequence,
		})
	}
	return sse.Event{Data: ErrorBody(client, http.StatusBadGateway, message)}
}

// ErrorBody encodes an HTTP error response in the client's native shape.
func ErrorBody(client provider.Format, status int, message string) []byte {
	var v any
	if client == provider.Messages {
		v = map[string]any{
			"type":  "error",
			"error": map[string]any{"type": messagesErrorType(status), "message": message},
		}
	} else {
		kind, code := openAIErrorType(status)
		v = map[string]any{
			"error": map[string]any{"message": message, "type": kind, "param": nil, "code": code},
		}
	}
	body, _ := marshal(v) // strings only, cannot fail
	return body
}

func messagesErrorType(status int) string {
	switch status {
	case http.StatusUnauthorized:
		return "authentication_error"
	case http.StatusPaymentRequired:
		return "billing_error"
	case http.StatusForbidden:
		return "permission_error"
	case http.StatusNotFound:
		return "not_found_error"
	case http.StatusRequestEntityTooLarge:
		return "request_too_large"
	case http.StatusTooManyRequests:
		return "rate_limit_error"
	case http.StatusGatewayTimeout:
		return "timeout_error"
	case 529:
		return "overloaded_error"
	}
	if status >= 500 {
		return "api_error"
	}
	return "invalid_request_error"
}

// openAIErrorType returns the type and code; a nil code encodes as null.
func openAIErrorType(status int) (kind string, code any) {
	switch status {
	case http.StatusUnauthorized:
		return "invalid_request_error", "invalid_api_key"
	case http.StatusPaymentRequired:
		return "insufficient_quota", "insufficient_quota"
	case http.StatusForbidden:
		return "permission_error", nil
	case http.StatusTooManyRequests:
		return "rate_limit_error", "rate_limit_exceeded"
	}
	if status >= 500 {
		return "server_error", nil
	}
	return "invalid_request_error", nil
}
