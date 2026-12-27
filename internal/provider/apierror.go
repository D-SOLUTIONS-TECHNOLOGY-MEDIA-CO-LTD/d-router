package provider

import (
	"encoding/json"
	"slices"
	"strings"
)

// APIError is what a provider says about a failed request. Its text can quote the
// request, so it must not be logged or stored.
type APIError struct {
	Message, Code, Type string
	// Wrapped is the error of the actual provider when an aggregator reports one.
	Wrapped *APIError

	status  string   // of Google APIs
	reasons []string // from the details of Google APIs
}

// ParseAPIError reads the common JSON shapes of an error body or event. Anything
// else gives an empty result.
func ParseAPIError(raw []byte) APIError {
	var list []json.RawMessage // Gemini can wrap the object in an array
	if json.Unmarshal(raw, &list) == nil && len(list) > 0 {
		raw = list[0]
	}
	body := members(raw)
	if s := text(body["error"]); s != "" {
		return APIError{Message: s, Code: text(body["code"]), Type: text(body["type"])}
	}
	e := members(body["error"])
	if len(e) == 0 {
		e = members(members(body["response"])["error"]) // a response.failed event
	}
	if len(e) == 0 {
		e = body
	}
	out := APIError{Message: text(e["message"]), Code: text(e["code"]), Type: text(e["type"]), status: text(e["status"])}
	if out.Message == "" {
		out.Message = text(e["detail"])
	}
	var details []json.RawMessage
	_ = json.Unmarshal(e["details"], &details)
	for _, detail := range details {
		out.reasons = append(out.reasons, text(members(detail)["reason"]))
	}
	// OpenRouter passes the original body on, as a string or as an object.
	if inner := members(e["metadata"])["raw"]; len(inner) > 0 {
		wrapped := APIError{Message: text(inner)}
		if wrapped.Message != "" {
			inner = []byte(wrapped.Message)
		}
		if parsed := ParseAPIError(inner); parsed.Message+parsed.Code+parsed.Type != "" {
			wrapped = parsed
		}
		out.Wrapped = &wrapped
	}
	return out
}

func members(raw []byte) map[string]json.RawMessage {
	var o map[string]json.RawMessage
	_ = json.Unmarshal(raw, &o)
	return o
}

func text(raw []byte) string {
	var s string
	_ = json.Unmarshal(raw, &s)
	return s
}

// BadKey reports that the error is about the API key, which some providers answer
// with 400 rather than 401. The message counts only by how it begins, because it can
// go on to quote the request.
func (e APIError) BadKey() bool {
	for _, code := range append([]string{e.Code, e.Type, e.status}, e.reasons...) {
		if strings.EqualFold(code, "api_key_invalid") || strings.EqualFold(code, "invalid_api_key") {
			return true
		}
	}
	m := strings.ToLower(strings.TrimSpace(e.Message))
	return slices.ContainsFunc([]string{
		"api key not valid", "please pass a valid api key", "api key expired", "api key not found",
		"invalid api key", "incorrect api key", "missing api key", "api key is invalid", "api_key_invalid",
	}, func(start string) bool { return strings.HasPrefix(m, start) })
}
