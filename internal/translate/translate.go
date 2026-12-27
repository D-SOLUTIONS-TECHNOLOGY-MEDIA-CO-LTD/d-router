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

// Hints is what the response direction needs to know about the request. The keys
// are the tool names the upstream sees.
type Hints struct {
	CustomTools map[string]bool           // tools that take free text
	Namespaced  map[string]NamespacedTool // tools declared in a Responses namespace
}

// NamespacedTool is the client's name for a tool.
type NamespacedTool struct{ Namespace, Name string }

func (t NamespacedTool) String() string {
	if t.Namespace == "" {
		return fmt.Sprintf("tool %q without a namespace", clip(t.Name))
	}
	return fmt.Sprintf("tool %q in namespace %q", clip(t.Name), clip(t.Namespace))
}

// Result is a translated request.
type Result struct {
	Body    []byte
	Dropped []string // sorted unique names of fields and blocks left out, never values
	Hints   Hints
}

// ErrInvalid reports a malformed request from the client (HTTP 400).
var ErrInvalid = errors.New("invalid request")

type pair struct{ client, upstream provider.Format }

type requestConverter = func(body []byte, model string) (Result, error)

var converters = map[pair]requestConverter{
	{client: provider.Messages, upstream: provider.Chat}:  messagesToChat,
	{client: provider.Responses, upstream: provider.Chat}: responsesToChat,
	{client: provider.Chat, upstream: provider.Messages}:  chatToMessages,
}

// Request converts body from the client format to the upstream format and sets
// the upstream model name.
func Request(client, upstream provider.Format, body []byte, model string) (Result, error) {
	if client == upstream {
		return sameFormat(client, body, model)
	}
	if convert := converters[pair{client, upstream}]; convert != nil {
		return convert(body, model)
	}
	toChat, fromChat := converters[pair{client, provider.Chat}], converters[pair{provider.Chat, upstream}]
	if toChat == nil || fromChat == nil {
		return Result{}, fmt.Errorf("unsupported translation from %s to %s", client, upstream)
	}
	return chainRequest(toChat, fromChat, body, model)
}

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalid}, args...)...)
}

// sameFormat changes only the model, and for Chat streams asks for usage. In a
// Messages request it also drops thinking that Anthropic would reject. All other
// bytes of the body are kept.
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
	var dropped []string
	if format == provider.Messages {
		messages, err := dropUnsigned(last["messages"])
		if err != nil {
			return Result{}, err
		}
		if messages != nil {
			set["messages"] = messages
			dropped = []string{"thinking"}
		}
	}
	return Result{Body: splice(body, members, set), Dropped: dropped}, nil
}

// dropUnsigned removes the thinking blocks without a signature, which another
// provider produced, and assistant messages that become empty. It returns nil when
// there is nothing to remove. Unexpected shapes are left for the provider to judge.
func dropUnsigned(raw []byte) ([]byte, error) {
	var messages, kept []json.RawMessage
	if json.Unmarshal(raw, &messages) != nil {
		return nil, nil
	}
	changed := false
	for _, message := range messages {
		var m struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		}
		var content, left []json.RawMessage
		if json.Unmarshal(message, &m) != nil || m.Role != "assistant" || json.Unmarshal(m.Content, &content) != nil {
			kept = append(kept, message)
			continue
		}
		for _, item := range content {
			var b struct{ Type, Signature string }
			if json.Unmarshal(item, &b) != nil || b.Type != "thinking" || b.Signature != "" {
				left = append(left, item)
			}
		}
		if len(left) == len(content) {
			kept = append(kept, message)
			continue
		}
		changed = true
		if len(left) == 0 {
			continue
		}
		members, err := scanObject(message)
		if err != nil {
			return nil, err
		}
		kept = append(kept, splice(message, members, map[string][]byte{"content": joinArray(left)}))
	}
	if !changed {
		return nil, nil
	}
	if len(kept) == 0 {
		return nil, invalid("messages have no content that can be sent to this provider")
	}
	return joinArray(kept), nil
}

// joinArray builds a JSON array and keeps the bytes of its items.
func joinArray(items []json.RawMessage) []byte {
	out := []byte("[")
	for i, item := range items {
		if i > 0 {
			out = append(out, ',')
		}
		out = append(out, item...)
	}
	return append(out, ']')
}

// RenameMaxTokens renames the top-level max_tokens of a Chat request to
// max_completion_tokens, unless the request has that too. All other bytes are kept.
func RenameMaxTokens(chatRequest []byte) []byte {
	members, err := scanObject(chatRequest)
	if err != nil || slices.ContainsFunc(members, func(m member) bool { return m.key == "max_completion_tokens" }) {
		return chatRequest
	}
	var out []byte
	done := 0
	for _, m := range members {
		if m.key == "max_tokens" {
			out = append(append(out, chatRequest[done:m.keyStart]...), `"max_completion_tokens"`...)
			done = m.keyEnd
		}
	}
	if done == 0 {
		return chatRequest
	}
	return append(out, chatRequest[done:]...)
}

// member is the position of one key and its value in a JSON object.
type member struct {
	key              string
	start, end       int // of the value
	keyStart, keyEnd int // with the quotes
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
		before := int(dec.InputOffset())
		key, err := dec.Token()
		if err != nil {
			return nil, invalid("body is not a JSON object")
		}
		keyEnd := int(dec.InputOffset())
		keyStart := before + bytes.IndexByte(b[before:keyEnd], '"')
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return nil, invalid("body is not a JSON object")
		}
		end := int(dec.InputOffset())
		members = append(members, member{key.(string), end - len(value), end, keyStart, keyEnd})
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
