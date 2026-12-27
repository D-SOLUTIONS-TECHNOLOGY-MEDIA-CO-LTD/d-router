package translate

import (
	"encoding/json"
	"slices"
	"strings"
)

// defaultMaxTokens is sent when the client sets no limit, which Messages requires.
// It leaves room for large edits: Codex never sets a limit and gives up when one is
// reached.
const defaultMaxTokens = "32000"

type messagesRequest struct {
	Model         string          `json:"model"`
	MaxTokens     json.RawMessage `json:"max_tokens"`
	System        string          `json:"system,omitempty"`
	Messages      []messagesTurn  `json:"messages"`
	Temperature   json.RawMessage `json:"temperature,omitempty"`
	TopP          json.RawMessage `json:"top_p,omitempty"`
	StopSequences []string        `json:"stop_sequences,omitempty"`
	Stream        bool            `json:"stream,omitempty"`
	Tools         []messagesTool  `json:"tools,omitempty"`
	ToolChoice    *messagesChoice `json:"tool_choice,omitempty"`
	CacheControl  cacheControl    `json:"cache_control"`
}

// cacheControl at the top level caches the prompt up to its last cacheable block.
type cacheControl struct {
	Type string `json:"type"`
}

type messagesTurn struct {
	Role    string `json:"role"`
	Content []any  `json:"content"`
	results int    // how many tool results Content starts with
}

type messagesTool struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	InputSchema object `json:"input_schema"`
}

type messagesChoice struct {
	Type                   string `json:"type"`
	Name                   string `json:"name,omitempty"`
	DisableParallelToolUse bool   `json:"disable_parallel_tool_use,omitempty"`
}

type imageBlock struct {
	Type   string            `json:"type"`
	Source map[string]string `json:"source"`
}

type toolResultBlock struct {
	Type      string `json:"type"`
	ToolUseID string `json:"tool_use_id"`
	Content   []any  `json:"content,omitempty"`
}

func chatToMessages(body []byte, model string) (Result, error) {
	in, err := parseObject(body, "body")
	if err != nil {
		return Result{}, err
	}
	dropped := drops{}
	// Usage is always part of a Messages stream, so stream_options has no loss.
	dropped.unknown(in, "model", "messages", "max_tokens", "max_completion_tokens", "temperature", "top_p", "stop",
		"stream", "stream_options", "tools", "tool_choice", "parallel_tool_calls")

	out := messagesRequest{Model: model, TopP: in["top_p"], CacheControl: cacheControl{"ephemeral"}}
	if raw, ok := in["n"]; ok {
		var n int
		if json.Unmarshal(raw, &n) != nil || n != 1 {
			return Result{}, invalid("n must be 1: this model returns one choice")
		}
	}
	for _, raw := range []json.RawMessage{in["max_completion_tokens"], in["max_tokens"], json.RawMessage(defaultMaxTokens)} {
		if out.MaxTokens == nil {
			out.MaxTokens = raw
		}
	}
	if out.Temperature, err = temperature(in); err != nil {
		return Result{}, err
	}
	if out.StopSequences, err = stopSequences(in, dropped); err != nil {
		return Result{}, err
	}
	if out.Stream, err = in.boolean("stream"); err != nil {
		return Result{}, err
	}
	messages, err := parseArray(in["messages"], "messages")
	if err != nil {
		return Result{}, err
	}
	var system []string
	for _, raw := range messages {
		m, err := parseObject(raw, "message")
		if err != nil {
			return Result{}, err
		}
		role, err := m.str("role")
		if err != nil {
			return Result{}, err
		}
		switch role {
		case "system", "developer":
			dropped.unknown(m, "role", "content")
			var text string
			if text, err = systemText(m["content"], dropped); text != "" {
				system = append(system, text)
			}
		case "user":
			dropped.unknown(m, "role", "content")
			var parts []any
			if parts, err = messagesParts(m["content"], dropped); err == nil {
				out.add("user", parts)
			}
		case "assistant":
			err = out.assistant(m, dropped)
		case "tool":
			err = out.toolResult(m, dropped)
		default:
			err = invalid("unsupported message role %q", clip(role))
		}
		if err != nil {
			return Result{}, err
		}
	}
	if len(out.Messages) == 0 {
		return Result{}, invalid("messages have no content that can be translated")
	}
	out.System = strings.Join(system, "\n")
	if err := out.tools(in, dropped); err != nil {
		return Result{}, err
	}
	encoded, err := marshal(out)
	if err != nil {
		return Result{}, err
	}
	return Result{Body: encoded, Dropped: dropped.names()}, nil
}

// temperature is limited to 1, the maximum of Messages.
func temperature(in object) (json.RawMessage, error) {
	raw, ok := in["temperature"]
	if !ok {
		return nil, nil
	}
	var v float64
	if json.Unmarshal(raw, &v) != nil {
		return nil, invalid("temperature must be a number")
	}
	if v > 1 {
		return json.RawMessage("1"), nil
	}
	return raw, nil
}

// stopSequences leaves out blank sequences, which Messages rejects.
func stopSequences(in object, dropped drops) ([]string, error) {
	raw, ok := in["stop"]
	if !ok {
		return nil, nil
	}
	var one string
	var all []string
	if json.Unmarshal(raw, &one) == nil {
		all = []string{one}
	} else if json.Unmarshal(raw, &all) != nil {
		return nil, invalid("stop must be a string or an array of strings")
	}
	return slices.DeleteFunc(all, func(s string) bool {
		blank := strings.TrimSpace(s) == ""
		if blank {
			dropped["stop"] = true
		}
		return blank
	}), nil
}

// add appends content to the turn of role. Consecutive messages of one role become
// one turn.
func (r *messagesRequest) add(role string, content []any) *messagesTurn {
	n := len(r.Messages)
	if n == 0 || r.Messages[n-1].Role != role {
		if len(content) == 0 {
			return nil
		}
		r.Messages = append(r.Messages, messagesTurn{Role: role})
		n++
	}
	turn := &r.Messages[n-1]
	turn.Content = append(turn.Content, content...)
	return turn
}

// toolResult adds a result to the user turn after the calls. Results come before
// any other content of that turn, as Messages requires.
func (r *messagesRequest) toolResult(m object, dropped drops) error {
	dropped.unknown(m, "role", "content", "tool_call_id")
	id, err := m.required("tool_call_id", "tool message")
	if err != nil {
		return err
	}
	result := toolResultBlock{Type: "tool_result", ToolUseID: messagesCallID(id)}
	if result.Content, err = messagesParts(m["content"], dropped); err != nil {
		return err
	}
	if n := len(r.Messages); n == 0 || r.Messages[n-1].Role != "user" {
		r.Messages = append(r.Messages, messagesTurn{Role: "user"})
	}
	turn := &r.Messages[len(r.Messages)-1]
	turn.Content = slices.Insert(turn.Content, turn.results, any(result))
	turn.results++
	return nil
}

func (r *messagesRequest) assistant(m object, dropped drops) error {
	dropped.unknown(m, "role", "content", "refusal", "tool_calls")
	if m["function_call"] != nil {
		return invalid("function_call is not supported, use tool_calls")
	}
	var content []any
	var err error
	if m["content"] != nil {
		if content, err = messagesParts(m["content"], dropped); err != nil {
			return err
		}
	}
	refusal, err := m.str("refusal")
	if err != nil {
		return err
	}
	if strings.TrimSpace(refusal) != "" {
		content = append(content, textBlock{"text", refusal})
	}
	if raw, ok := m["tool_calls"]; ok {
		calls, err := parseArray(raw, "tool_calls")
		if err != nil {
			return err
		}
		for _, raw := range calls {
			block, err := toolUse(raw)
			if err != nil {
				return err
			}
			content = append(content, block)
		}
	}
	r.add("assistant", content)
	return nil
}

func toolUse(raw json.RawMessage) (toolUseBlock, error) {
	var block toolUseBlock
	call, err := parseObject(raw, "tool call")
	if err != nil {
		return block, err
	}
	id, err := call.required("id", "tool call")
	if err != nil {
		return block, err
	}
	fn, err := parseObject(call["function"], "tool call function")
	if err != nil {
		return block, err
	}
	name, err := fn.required("name", "tool call")
	if err != nil {
		return block, err
	}
	arguments, err := fn.str("arguments")
	if err != nil {
		return block, err
	}
	if strings.TrimSpace(arguments) == "" {
		arguments = "{}"
	}
	if !isObject(arguments) {
		// A bad call in the history must not make every later request fail.
		wrapped, err := marshal(map[string]string{"arguments": arguments})
		if err != nil {
			return block, err
		}
		arguments = string(wrapped)
	}
	return newToolUseBlock(messagesCallID(id), name, []byte(arguments)), nil
}

// messagesCallID returns an ID that Messages accepts. A call and its result get the
// same one.
func messagesCallID(id string) string {
	if clean := cleanName(id); clean != id || len(id) > maxNameLength {
		return hashedName(clean, id)
	}
	return id
}

// systemText joins the text of a system message.
func systemText(content json.RawMessage, dropped drops) (string, error) {
	parts, err := messagesParts(content, dropped)
	if err != nil {
		return "", err
	}
	var texts []string
	for _, p := range parts {
		text, ok := p.(textBlock)
		if !ok {
			return "", invalid("system messages support text only")
		}
		texts = append(texts, text.Text)
	}
	return strings.Join(texts, "\n"), nil
}

// messagesParts converts Chat content. Blank text is left out: Messages rejects it,
// and models often write some before a tool call.
func messagesParts(content json.RawMessage, dropped drops) ([]any, error) {
	blocks, err := contentBlocks(content)
	if err != nil {
		return nil, err
	}
	var out []any
	for _, b := range blocks {
		switch b.kind {
		case "text", "refusal":
			dropped.unknown(b.object, "type", b.kind)
			text, err := b.str(b.kind)
			if err != nil {
				return nil, err
			}
			if strings.TrimSpace(text) != "" {
				out = append(out, textBlock{"text", text})
			}
		case "image_url":
			dropped.unknown(b.object, "type", "image_url")
			image, err := parseObject(b.object["image_url"], "image_url")
			if err != nil {
				return nil, err
			}
			dropped.unknown(image, "url")
			url, err := image.required("url", "image_url")
			if err != nil {
				return nil, err
			}
			source, err := imageSource(url)
			if err != nil {
				return nil, err
			}
			out = append(out, imageBlock{"image", source})
		default:
			return nil, invalid("unsupported content block %q", clip(b.kind))
		}
	}
	return out, nil
}

func imageSource(url string) (map[string]string, error) {
	if strings.HasPrefix(url, "https://") || strings.HasPrefix(url, "http://") {
		return map[string]string{"type": "url", "url": url}, nil
	}
	header, data, ok := strings.Cut(strings.TrimPrefix(url, "data:"), ",")
	mediaType, encoded := strings.CutSuffix(header, ";base64")
	if !ok || !encoded || !strings.HasPrefix(url, "data:") || data == "" {
		return nil, invalid("image_url must be an http(s) URL or a base64 data URL")
	}
	mediaType, _, _ = strings.Cut(mediaType, ";")
	return map[string]string{"type": "base64", "media_type": mediaType, "data": data}, nil
}

// tools converts tools, tool_choice and parallel_tool_calls.
func (r *messagesRequest) tools(in object, dropped drops) error {
	if raw, ok := in["tools"]; ok {
		tools, err := parseArray(raw, "tools")
		if err != nil {
			return err
		}
		for _, raw := range tools {
			if err := r.addTool(raw, dropped); err != nil {
				return err
			}
		}
	}
	choice, err := r.choice(in["tool_choice"], dropped)
	if err != nil {
		return err
	}
	parallel, err := in.boolean("parallel_tool_calls")
	if err != nil {
		return err
	}
	serial := !parallel && in["parallel_tool_calls"] != nil
	if len(r.Tools) == 0 {
		if in["tool_choice"] != nil {
			dropped["tool_choice"] = true
		}
		if serial {
			dropped["parallel_tool_calls"] = true
		}
		return nil
	}
	if serial && (choice == nil || choice.Type != "none") {
		if choice == nil {
			choice = &messagesChoice{Type: "auto"}
		}
		choice.DisableParallelToolUse = true
	}
	r.ToolChoice = choice
	return nil
}

func (r *messagesRequest) addTool(raw json.RawMessage, dropped drops) error {
	t, err := parseObject(raw, "tool")
	if err != nil {
		return err
	}
	kind, err := t.required("type", "tool")
	if err != nil {
		return err
	}
	if kind != "function" {
		dropped["tool:"+kind] = true
		return nil
	}
	fn, err := parseObject(t["function"], "tool function")
	if err != nil {
		return err
	}
	dropped.unknown(fn, "name", "description", "parameters")
	var tool messagesTool
	if tool.Name, err = fn.required("name", "tool"); err != nil {
		return err
	}
	if tool.Description, err = fn.str("description"); err != nil {
		return err
	}
	parameters := fn["parameters"]
	if parameters == nil {
		parameters = json.RawMessage(noParameters)
	}
	if tool.InputSchema, err = parseObject(parameters, "tool parameters"); err != nil {
		return err
	}
	if tool.InputSchema["type"] == nil {
		tool.InputSchema["type"] = json.RawMessage(`"object"`) // required by Messages
	}
	r.Tools = append(r.Tools, tool)
	return nil
}

// choice returns nil when there is no choice, or one naming a missing tool.
func (r *messagesRequest) choice(raw json.RawMessage, dropped drops) (*messagesChoice, error) {
	if raw == nil {
		return nil, nil
	}
	var mode string
	if json.Unmarshal(raw, &mode) == nil {
		kind := map[string]string{"auto": "auto", "none": "none", "required": "any"}[mode]
		if kind == "" {
			return nil, invalid("unsupported tool_choice %q", clip(mode))
		}
		return &messagesChoice{Type: kind}, nil
	}
	choice, err := parseObject(raw, "tool_choice")
	if err != nil {
		return nil, err
	}
	kind, err := choice.str("type")
	if err != nil {
		return nil, err
	}
	if kind != "function" {
		if dropped["tool:"+kind] {
			dropped["tool_choice"] = true
			return nil, nil
		}
		return nil, invalid("unsupported tool_choice type %q", clip(kind))
	}
	fn, err := parseObject(choice["function"], "tool_choice function")
	if err != nil {
		return nil, err
	}
	name, err := fn.required("name", "tool_choice")
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(r.Tools, func(t messagesTool) bool { return t.Name == name }) {
		dropped["tool_choice"] = true
		return nil, nil
	}
	return &messagesChoice{Type: "tool", Name: name}, nil
}
