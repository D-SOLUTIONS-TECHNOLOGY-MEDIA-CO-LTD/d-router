// Package translate converts requests between API wire formats.
package translate

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"

	"drouter/internal/provider"
)

// Hints is what the response direction needs to know about the request.
type Hints struct{ CustomTools map[string]bool }

// Result is a translated request.
type Result struct {
	Body    []byte
	Dropped []string // sorted unique names of fields and blocks left out, never values
	Hints   Hints
}

// ErrInvalid reports a malformed request from the client (HTTP 400).
var ErrInvalid = errors.New("invalid request")

type pair struct{ client, upstream provider.Format }

var converters = map[pair]func(body []byte, model string) (Result, error){
	{provider.Messages, provider.Chat}: messagesToChat,
}

// Request converts body from the client format to the upstream format and sets
// the upstream model name.
func Request(client, upstream provider.Format, body []byte, model string) (Result, error) {
	if client == upstream {
		return sameFormat(client, body, model)
	}
	convert := converters[pair{client, upstream}]
	if convert == nil {
		return Result{}, fmt.Errorf("unsupported translation from %s to %s", client, upstream)
	}
	return convert(body, model)
}

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalid}, args...)...)
}

// sameFormat changes only the model, and for Chat streams asks for usage. All
// other bytes of the body are kept.
func sameFormat(format provider.Format, body []byte, model string) (Result, error) {
	members, err := scanObject(body)
	if err != nil {
		return Result{}, err
	}
	last := map[string][]byte{}
	for _, m := range members {
		last[m.key] = body[m.start:m.end]
	}
	if last["model"] == nil {
		return Result{}, invalid("model is required")
	}
	name, err := marshal(model)
	if err != nil {
		return Result{}, err
	}
	set := map[string][]byte{"model": name}

	if format == provider.Chat && string(last["stream"]) == "true" {
		options := last["stream_options"]
		if options == nil || string(options) == "null" {
			options = []byte("{}")
		}
		inner, err := scanObject(options)
		if err != nil {
			return Result{}, invalid("stream_options must be an object")
		}
		set["stream_options"] = splice(options, inner, map[string][]byte{"include_usage": []byte("true")})
	}
	return Result{Body: splice(body, members, set)}, nil
}

// member is the position of one value of a JSON object.
type member struct {
	key        string
	start, end int
}

// scanObject locates the top-level values of a JSON object.
func scanObject(b []byte) ([]member, error) {
	if !json.Valid(b) || bytes.TrimLeft(b, " \t\r\n")[0] != '{' {
		return nil, invalid("body is not a JSON object")
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	if _, err := dec.Token(); err != nil {
		return nil, invalid("body is not a JSON object")
	}
	var members []member
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return nil, invalid("body is not a JSON object")
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return nil, invalid("body is not a JSON object")
		}
		end := int(dec.InputOffset())
		members = append(members, member{key.(string), end - len(value), end})
	}
	return members, nil
}

// splice replaces the values of the keys in set, appending keys that are absent.
func splice(obj []byte, members []member, set map[string][]byte) []byte {
	var out []byte
	done := 0
	found := map[string]bool{}
	for _, m := range members {
		if v, ok := set[m.key]; ok {
			out = append(append(out, obj[done:m.start]...), v...)
			done = m.end
			found[m.key] = true
		}
	}
	closing := bytes.LastIndexByte(obj, '}')
	out = append(out, obj[done:closing]...)
	empty := len(members) == 0
	for _, key := range slices.Sorted(maps.Keys(set)) {
		if found[key] {
			continue
		}
		if !empty {
			out = append(out, ',')
		}
		empty = false
		out = append(append(append(append(out, '"'), key...), '"', ':'), set[key]...)
	}
	return append(out, obj[closing:]...)
}

// marshal encodes v without HTML escaping.
func marshal(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}

// object is a decoded JSON object with its null members removed.
type object map[string]json.RawMessage

func parseObject(raw []byte, what string) (object, error) {
	var o object
	if json.Unmarshal(raw, &o) != nil || o == nil {
		return nil, invalid("%s must be a JSON object", what)
	}
	maps.DeleteFunc(o, func(_ string, v json.RawMessage) bool { return string(v) == "null" })
	return o, nil
}

func parseArray(raw []byte, what string) ([]json.RawMessage, error) {
	var a []json.RawMessage
	if json.Unmarshal(raw, &a) != nil || a == nil {
		return nil, invalid("%s must be an array", what)
	}
	return a, nil
}

// str returns the string member key, or "" when it is absent.
func (o object) str(key string) (string, error) {
	var s string
	if raw, ok := o[key]; ok && json.Unmarshal(raw, &s) != nil {
		return "", invalid("%s must be a string", key)
	}
	return s, nil
}

func (o object) boolean(key string) (bool, error) {
	var v bool
	if raw, ok := o[key]; ok && json.Unmarshal(raw, &v) != nil {
		return false, invalid("%s must be a boolean", key)
	}
	return v, nil
}

// required returns the non-empty string member key.
func (o object) required(key, what string) (string, error) {
	s, err := o.str(key)
	if err == nil && s == "" {
		err = invalid("%s requires %s", what, key)
	}
	return s, err
}

// drops collects the names of what a translation leaves out.
type drops map[string]bool

// unknown records the members of o that are not in known.
func (d drops) unknown(o object, known ...string) {
	for key := range o {
		if !slices.Contains(known, key) {
			d[key] = true
		}
	}
}

func (d drops) names() []string { return slices.Sorted(maps.Keys(d)) }
