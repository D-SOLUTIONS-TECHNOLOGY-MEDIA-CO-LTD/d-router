// Package e2e tests the whole engine over HTTP: with fake providers, and with real
// ones under the build tag live.
package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"drouter/internal/provider"
	"drouter/internal/sse"
)

type object = map[string]any

// call is one tool call. args is JSON text.
type call struct{ id, name, args string }

// answer is one reply of the assistant.
type answer struct {
	text  string
	calls []call
}

// conversation is a tool that speaks one of the three formats. It keeps the history
// in that format, as the real tools do.
type conversation struct {
	format provider.Format
	stream bool
	url    string // of the engine
	header http.Header
	extra  object // more fields for each request

	history []any
	stop    string // why the last answer ended, as the format spells it
}

const (
	system    = "You edit files with the given tools."
	maxTokens = 4000
)

var toolDefs = []struct {
	name, description string
	params            []string
}{
	{"read_file", "Read a text file.", []string{"path"}},
	{"edit_file", "Replace the text old by new in a file.", []string{"path", "old", "new"}},
}

func schema(names []string) object {
	properties := object{}
	for _, n := range names {
		properties[n] = object{"type": "string"}
	}
	return object{"type": "object", "properties": properties, "required": names}
}

func (c *conversation) user(text string) {
	switch c.format {
	case provider.Responses:
		c.history = append(c.history, object{"type": "message", "role": "user",
			"content": []any{object{"type": "input_text", "text": text}}})
	default:
		c.history = append(c.history, object{"role": "user", "content": text})
	}
}

// results adds the outputs of all calls of the last answer.
func (c *conversation) results(calls []call, outputs []string) {
	var blocks []any
	for i, call := range calls {
		switch c.format {
		case provider.Chat:
			c.history = append(c.history, object{"role": "tool", "tool_call_id": call.id, "content": outputs[i]})
		case provider.Responses:
			c.history = append(c.history, object{"type": "function_call_output", "call_id": call.id, "output": outputs[i]})
		case provider.Messages:
			blocks = append(blocks, object{"type": "tool_result", "tool_use_id": call.id, "content": outputs[i]})
		}
	}
	if blocks != nil {
		c.history = append(c.history, object{"role": "user", "content": blocks})
	}
}

func (c *conversation) request(ctx context.Context) (*http.Request, error) {
	body := object{"model": "main", "stream": c.stream}
	var tools []any
	path := ""
	switch c.format {
	case provider.Chat:
		path = "/v1/chat/completions"
		body["messages"] = append([]any{object{"role": "system", "content": system}}, c.history...)
		for _, t := range toolDefs {
			tools = append(tools, object{"type": "function", "function": object{"name": t.name, "description": t.description, "parameters": schema(t.params)}})
		}
	case provider.Responses:
		path = "/v1/responses"
		body["instructions"], body["input"], body["store"] = system, c.history, false
		body["include"] = []string{"reasoning.encrypted_content"}
		for _, t := range toolDefs {
			tools = append(tools, object{"type": "function", "name": t.name, "description": t.description, "strict": false, "parameters": schema(t.params)})
		}
	case provider.Messages:
		path = "/v1/messages"
		body["system"], body["messages"], body["max_tokens"] = system, c.history, maxTokens
		for _, t := range toolDefs {
			tools = append(tools, object{"name": t.name, "description": t.description, "input_schema": schema(t.params)})
		}
	}
	body["tools"] = tools
	for name, value := range c.extra {
		body[name] = value
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url+path, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	r.Header = c.header.Clone()
	r.Header.Set("Content-Type", "application/json")
	return r, nil
}

// statusError is an answer other than 200.
type statusError struct {
	status int
	body   string
}

func (e *statusError) Error() string { return fmt.Sprintf("HTTP %d", e.status) }

// send asks for the next answer and adds it to the history.
func (c *conversation) send(ctx context.Context) (answer, error) {
	r, err := c.request(ctx)
	if err != nil {
		return answer{}, err
	}
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		return answer{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		return answer{}, &statusError{resp.StatusCode, string(b)}
	}
	var items []any // for the history
	if c.stream {
		items, err = c.assemble(resp.Body)
	} else {
		items, err = c.whole(resp.Body)
	}
	if err != nil {
		return answer{}, err
	}
	c.history = append(c.history, items...)
	return c.interpret(items), nil
}

func (c *conversation) whole(r io.Reader) ([]any, error) {
	var body object
	if err := json.NewDecoder(r).Decode(&body); err != nil {
		return nil, err
	}
	switch c.format {
	case provider.Chat:
		c.stop = str(at(body, "choices", 0, "finish_reason"))
		return []any{at(body, "choices", 0, "message")}, nil
	case provider.Responses:
		c.stop = str(body["status"])
		if body["status"] != "completed" {
			return nil, fmt.Errorf("status %v", body["status"])
		}
		return list(body["output"]), nil
	}
	c.stop = str(body["stop_reason"])
	return []any{object{"role": "assistant", "content": body["content"]}}, nil
}

// assemble puts a stream together the way the tools do, and insists on a proper end.
func (c *conversation) assemble(r io.Reader) ([]any, error) {
	events := sse.NewReader(r)
	var (
		items    []any
		message  = object{"role": "assistant"}
		calls    []any
		text     strings.Builder
		partial  = map[int]*strings.Builder{} // arguments by index
		finished bool
	)
	for {
		e, err := events.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if string(e.Data) == "[DONE]" && c.format == provider.Chat {
			if !finished {
				return nil, errors.New("[DONE] without finish_reason")
			}
			if message["content"] = nil; text.Len() > 0 {
				message["content"] = text.String()
			}
			for i, one := range calls {
				one.(object)["function"].(object)["arguments"] = partial[i].String()
			}
			if calls != nil {
				message["tool_calls"] = calls
			}
			return []any{message}, nil
		}
		var data object
		if err := json.Unmarshal(e.Data, &data); err != nil {
			return nil, err
		}
		if data["type"] == "error" || data["error"] != nil {
			return nil, errors.New("error event in the stream")
		}
		switch c.format {
		case provider.Chat:
			if reason := at(data, "choices", 0, "finish_reason"); reason != nil {
				finished, c.stop = true, str(reason)
			}
			delta, _ := at(data, "choices", 0, "delta").(object)
			if s, ok := delta["content"].(string); ok {
				text.WriteString(s)
			}
			for _, field := range []string{"reasoning_content", "reasoning"} {
				if s, ok := delta[field].(string); ok {
					old, _ := message[field].(string)
					message[field] = old + s
				}
			}
			for _, d := range list(delta["tool_calls"]) {
				d := d.(object)
				i := int(d["index"].(float64))
				if i == len(calls) {
					one := object{"id": d["id"], "type": "function", "function": object{"name": at(d, "function", "name")}}
					calls = append(calls, one)
					partial[i] = &strings.Builder{}
				}
				if x := d["extra_content"]; x != nil {
					calls[i].(object)["extra_content"] = x
				}
				if s, ok := at(d, "function", "arguments").(string); ok {
					partial[i].WriteString(s)
				}
			}
		case provider.Responses:
			switch data["type"] {
			case "response.output_item.done":
				items = append(items, data["item"])
			case "response.completed":
				c.stop = str(at(data, "response", "status"))
				if n := len(list(at(data, "response", "output"))); n != 0 && n != len(items) {
					return nil, fmt.Errorf("%d items, but %d at the end", len(items), n)
				}
				return items, nil
			}
		case provider.Messages:
			i := 0
			if n, ok := data["index"].(float64); ok {
				i = int(n)
			}
			switch data["type"] {
			case "content_block_start":
				if i != len(items) {
					return nil, fmt.Errorf("block %d after %d blocks", i, len(items))
				}
				items = append(items, data["content_block"])
				partial[i] = &strings.Builder{}
			case "content_block_delta":
				block, delta := items[i].(object), data["delta"].(object)
				for field, target := range map[string]string{"text": "text", "thinking": "thinking", "signature": "signature"} {
					if s, ok := delta[field].(string); ok {
						old, _ := block[target].(string)
						block[target] = old + s
					}
				}
				if s, ok := delta["partial_json"].(string); ok {
					partial[i].WriteString(s)
				}
			case "content_block_stop":
				if s := partial[i].String(); s != "" {
					items[i].(object)["input"] = json.RawMessage(s)
				}
			case "message_delta":
				c.stop = str(at(data, "delta", "stop_reason"))
				finished = c.stop != ""
			case "message_stop":
				if !finished {
					return nil, errors.New("message_stop without stop_reason")
				}
				return []any{object{"role": "assistant", "content": items}}, nil
			}
		}
	}
	return nil, errors.New("the stream has no end event")
}

// interpret reads the text and the calls out of history items.
func (c *conversation) interpret(items []any) (a answer) {
	for _, item := range items {
		item, _ := item.(object)
		switch c.format {
		case provider.Chat:
			s, _ := item["content"].(string)
			a.text += s
			for _, one := range list(item["tool_calls"]) {
				a.calls = append(a.calls, call{str(at(one, "id")), str(at(one, "function", "name")), str(at(one, "function", "arguments"))})
			}
		case provider.Responses:
			switch item["type"] {
			case "message":
				for _, part := range list(item["content"]) {
					a.text += str(at(part, "text"))
				}
			case "function_call":
				a.calls = append(a.calls, call{str(item["call_id"]), str(item["name"]), str(item["arguments"])})
			}
		case provider.Messages:
			for _, block := range list(item["content"]) {
				switch at(block, "type") {
				case "text":
					a.text += str(at(block, "text"))
				case "tool_use":
					input, _ := json.Marshal(at(block, "input"))
					a.calls = append(a.calls, call{str(at(block, "id")), str(at(block, "name")), string(input)})
				}
			}
		}
	}
	return a
}

func str(v any) string { s, _ := v.(string); return s }

func list(v any) []any { l, _ := v.([]any); return l }

// at follows names and indexes into decoded JSON. What is not there is nil.
func at(v any, path ...any) any {
	for _, p := range path {
		switch p := p.(type) {
		case string:
			o, _ := v.(object)
			v = o[p]
		case int:
			l := list(v)
			if p >= len(l) {
				return nil
			}
			v = l[p]
		}
	}
	return v
}
