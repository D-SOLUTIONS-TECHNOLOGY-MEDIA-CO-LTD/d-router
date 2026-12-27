package translate

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
)

// customParameters is the schema of the function that stands in for a custom tool.
const customParameters = `{"type":"object","properties":{"input":{"type":"string"}},"required":["input"],"additionalProperties":false}`

// serverItems lists input items about tools that the original provider ran itself,
// and reasoning, which only that provider can read.
var serverItems = map[string]bool{
	"reasoning": true, "web_search_call": true, "file_search_call": true,
	"code_interpreter_call": true, "image_generation_call": true,
}

// responsesInput collects the translated request.
type responsesInput struct {
	out     chatRequest
	dropped drops
	hints   Hints
	tools   map[string]NamespacedTool // declared tools by upstream name
}

func responsesToChat(body []byte, model string) (Result, error) {
	in, err := parseObject(body, "body")
	if err != nil {
		return Result{}, err
	}
	r := responsesInput{dropped: drops{}, tools: map[string]NamespacedTool{}}
	r.dropped.unknown(in, "model", "input", "instructions", "stream", "tools", "tool_choice", "parallel_tool_calls",
		"temperature", "top_p", "max_output_tokens", "text", "reasoning", "previous_response_id", "conversation")

	for _, key := range []string{"previous_response_id", "conversation"} {
		if raw, ok := in[key]; ok && string(raw) != `""` {
			return Result{}, invalid("%s is not supported: conversations are not stored, send the full input", key)
		}
	}
	r.out = chatRequest{
		Model:       model,
		MaxTokens:   in["max_output_tokens"],
		Temperature: in["temperature"],
		TopP:        in["top_p"],
	}
	if r.out.Stream, err = in.boolean("stream"); err != nil {
		return Result{}, err
	}
	if r.out.Stream {
		r.out.StreamOptions = &chatStreamOptions{IncludeUsage: true}
	}
	instructions, err := in.str("instructions")
	if err != nil {
		return Result{}, err
	}
	if instructions != "" {
		r.out.Messages = append(r.out.Messages, chatMessage{Role: "system", Content: instructions})
	}
	for _, step := range []func(object) error{r.options, r.declareTools, r.input, r.toolChoice} {
		if err := step(in); err != nil {
			return Result{}, err
		}
	}
	if !hasConversation(r.out.Messages) {
		return Result{}, invalid("input has no content that can be translated")
	}
	encoded, err := marshal(r.out)
	if err != nil {
		return Result{}, err
	}
	return Result{Body: encoded, Dropped: r.dropped.names(), Hints: r.hints}, nil
}

// options converts reasoning and text.
func (r *responsesInput) options(in object) error {
	if raw, ok := in["reasoning"]; ok {
		reasoning, err := parseObject(raw, "reasoning")
		if err != nil {
			return err
		}
		r.dropped.unknown(reasoning, "effort")
		if r.out.ReasoningEffort, err = reasoning.str("effort"); err != nil {
			return err
		}
	}
	raw, ok := in["text"]
	if !ok {
		return nil
	}
	text, err := parseObject(raw, "text")
	if err != nil {
		return err
	}
	r.dropped.unknown(text, "format")
	if raw, ok = text["format"]; !ok {
		return nil
	}
	format, err := parseObject(raw, "text.format")
	if err != nil {
		return err
	}
	kind, err := format.required("type", "text.format")
	if err != nil {
		return err
	}
	switch kind {
	case "text":
	case "json_object":
		r.out.ResponseFormat = map[string]string{"type": kind}
	case "json_schema":
		delete(format, "type")
		r.out.ResponseFormat = map[string]any{"type": kind, "json_schema": format}
	default:
		return invalid("unsupported text.format type %q", clip(kind))
	}
	return nil
}

func (r *responsesInput) input(in object) error {
	raw := in["input"]
	if len(raw) > 0 && raw[0] == '"' {
		return r.message("user", raw)
	}
	items, err := parseArray(raw, "input")
	if err != nil {
		return invalid("input must be a string or an array")
	}
	for _, raw := range items {
		item, err := parseObject(raw, "input item")
		if err != nil {
			return err
		}
		if err := r.item(item); err != nil {
			return err
		}
	}
	return nil
}

func (r *responsesInput) item(item object) error {
	kind, err := item.str("type")
	if err != nil {
		return err
	}
	switch kind {
	case "", "message":
		r.dropped.unknown(item, "type", "id", "status", "role", "content")
		role, err := item.str("role")
		if err != nil {
			return err
		}
		return r.message(role, item["content"])
	case "function_call", "custom_tool_call":
		return r.call(kind, item)
	case "function_call_output", "custom_tool_call_output":
		return r.result(kind, item)
	case "additional_tools": // how Codex declares tools to some models
		return r.declareTools(item)
	}
	if serverItems[kind] {
		r.dropped[kind] = true
		return nil
	}
	if kind == "item_reference" {
		return invalid("input item %q is not supported: conversations are not stored, send the full input", kind)
	}
	return invalid("unsupported input item %q", clip(kind))
}

// last returns the last message if it has the given role.
func (r *responsesInput) last(role string) *chatMessage {
	if n := len(r.out.Messages); n > 0 && r.out.Messages[n-1].Role == role {
		return &r.out.Messages[n-1]
	}
	return nil
}

func (r *responsesInput) add(m chatMessage) { r.out.Messages = append(r.out.Messages, m) }

func (r *responsesInput) message(role string, content json.RawMessage) error {
	switch role {
	case "user", "assistant", "system", "developer":
	default:
		return invalid("unsupported message role %q", clip(role))
	}
	parts, err := r.parts(content)
	if err != nil {
		return err
	}
	if len(parts) == 0 {
		return nil
	}
	if role == "user" {
		r.add(chatMessage{Role: role, Content: userContent(parts)})
		return nil
	}
	text, ok := userContent(parts).(string)
	if !ok {
		return invalid("images are supported in user messages and tool results only")
	}
	if role != "assistant" {
		r.add(chatMessage{Role: "system", Content: text})
		return nil
	}
	// Text after a call belongs to the same turn: the results must directly follow.
	if m := r.last("assistant"); m != nil && m.ToolCalls != nil {
		if before, ok := m.Content.(string); ok {
			text = before + "\n" + text
		}
		m.Content = text
		return nil
	}
	r.add(chatMessage{Role: role, Content: text})
	return nil
}

// parts reads the content of a message or a tool result, without empty text.
func (r *responsesInput) parts(content json.RawMessage) ([]chatPart, error) {
	blocks, err := contentBlocks(content)
	if err != nil {
		return nil, err
	}
	var parts []chatPart
	for _, b := range blocks {
		var part chatPart
		switch b.kind {
		case "text", "input_text", "output_text":
			r.dropped.unknown(b.object, "type", "text", "annotations", "logprobs")
			part.Type = "text"
			part.Text, err = b.str("text")
		case "refusal":
			r.dropped.unknown(b.object, "type", "refusal")
			part.Type = "text"
			part.Text, err = b.str("refusal")
		case "input_image":
			r.dropped.unknown(b.object, "type", "image_url")
			var url string
			url, err = b.required("image_url", "input_image")
			part = chatPart{Type: "image_url", ImageURL: &chatImageURL{url}}
		default:
			err = invalid("unsupported content block %q", clip(b.kind))
		}
		if err != nil {
			return nil, err
		}
		if part.Type != "text" || part.Text != "" {
			parts = append(parts, part)
		}
	}
	return parts, nil
}

// call adds a tool call to the assistant message of its turn.
func (r *responsesInput) call(kind string, item object) error {
	r.dropped.unknown(item, "type", "id", "status", "call_id", "name", "namespace", "arguments", "input")
	call := chatToolCall{Type: "function"}
	var err error
	if call.ID, err = item.required("call_id", kind); err != nil {
		return err
	}
	name, err := item.required("name", kind)
	if err != nil {
		return err
	}
	namespace, err := item.str("namespace")
	if err != nil {
		return err
	}
	call.Function.Name = upstreamToolName(namespace, name)
	if kind == "custom_tool_call" {
		input, err := item.str("input")
		if err != nil {
			return err
		}
		wrapped, err := marshal(map[string]string{"input": input})
		if err != nil {
			return err
		}
		call.Function.Arguments = string(wrapped)
	} else {
		if call.Function.Arguments, err = item.str("arguments"); err != nil {
			return err
		}
		if strings.TrimSpace(call.Function.Arguments) == "" {
			call.Function.Arguments = "{}"
		}
	}
	m := r.last("assistant")
	if m == nil {
		r.add(chatMessage{Role: "assistant"})
		m = r.last("assistant")
	}
	m.ToolCalls = append(m.ToolCalls, call)
	return nil
}

// result adds a tool message. Images follow in a user message, as in
// messagesToChat.
func (r *responsesInput) result(kind string, item object) error {
	r.dropped.unknown(item, "type", "id", "status", "call_id", "output")
	msg := chatMessage{Role: "tool"}
	var err error
	if msg.ToolCallID, err = item.required("call_id", kind); err != nil {
		return err
	}
	parts, err := r.parts(item["output"])
	if err != nil {
		return err
	}
	var texts []string
	var images []chatPart
	for _, p := range parts {
		if p.Type == "text" {
			texts = append(texts, p.Text)
		} else {
			images = append(images, p)
		}
	}
	msg.Content = strings.Join(texts, "\n")
	r.out.Messages = slices.Insert(r.out.Messages, r.resultIndex(msg.ToolCallID), msg)
	if images != nil {
		r.add(chatMessage{Role: "user", Content: images})
	}
	return nil
}

// resultIndex is the position for the result of a call: behind the assistant
// message with the call and the results that are already there, even if other
// messages came in between.
func (r *responsesInput) resultIndex(id string) int {
	messages := r.out.Messages
	for i := len(messages) - 1; i >= 0; i-- {
		if slices.ContainsFunc(messages[i].ToolCalls, func(c chatToolCall) bool { return c.ID == id }) {
			for i++; i < len(messages) && messages[i].Role == "tool"; i++ {
			}
			return i
		}
	}
	return len(messages)
}

// defaultNamespace holds the tools that Codex calls without a namespace.
const defaultNamespace = "functions"

// maxNameLength is the longest tool name or call ID that all providers accept.
const maxNameLength = 64

// upstreamToolName joins a namespace and a tool name to a function name that all
// providers accept. It depends on these two only, so that calls in the history match
// the declaration. The last "__" of a plain join separates the parts; names that
// would blur this get a hash.
func upstreamToolName(namespace, name string) string {
	if namespace == "" || namespace == defaultNamespace {
		return name
	}
	joined := namespace + "__" + name
	clean := cleanName(joined)
	if clean == joined && len(joined) <= maxNameLength && !strings.HasPrefix(name, "_") && !strings.Contains(name, "__") {
		return joined
	}
	return hashedName(clean, namespace+"\x00"+name)
}

// hashedName shortens clean and appends a hash of what it stands for.
func hashedName(clean, original string) string {
	sum := sha256.Sum256([]byte(original))
	hash := "_" + hex.EncodeToString(sum[:4])
	return clean[:min(len(clean), maxNameLength-len(hash))] + hash
}

// cleanName replaces every byte that is not allowed in tool names and tool call IDs.
func cleanName(s string) string {
	b := []byte(s)
	for i, c := range b {
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '_' && c != '-' {
			b[i] = '_'
		}
	}
	return string(b)
}

func (r *responsesInput) declareTools(in object) error {
	raw, ok := in["tools"]
	if !ok {
		return nil
	}
	return r.addTools(raw, "")
}

// addTools converts function and custom tools, also those in a namespace. Tools of
// any other type run at the original provider or need its models.
func (r *responsesInput) addTools(raw json.RawMessage, namespace string) error {
	tools, err := parseArray(raw, "tools")
	if err != nil {
		return err
	}
	for _, item := range tools {
		t, err := parseObject(item, "tool")
		if err != nil {
			return err
		}
		kind, err := t.required("type", "tool")
		if err != nil {
			return err
		}
		if kind != "function" && kind != "custom" && (kind != "namespace" || namespace != "") {
			r.dropped["tool:"+kind] = true
			continue
		}
		name, err := t.required("name", "tool")
		if err != nil {
			return err
		}
		if kind == "namespace" {
			if description, err := t.str("description"); err != nil {
				return err
			} else if description != "" {
				r.dropped["namespace.description"] = true
			}
			if name == defaultNamespace {
				name = ""
			}
			if err := r.addTools(t["tools"], name); err != nil {
				return err
			}
			continue
		}
		if err := r.addTool(t, kind, NamespacedTool{namespace, name}); err != nil {
			return err
		}
	}
	return nil
}

func (r *responsesInput) addTool(t object, kind string, tool NamespacedTool) error {
	fn := chatFunction{Name: upstreamToolName(tool.Namespace, tool.Name)}
	var err error
	if fn.Description, err = t.str("description"); err != nil {
		return err
	}
	if kind == "function" {
		r.dropped.unknown(t, "type", "name", "description", "parameters")
		if fn.Parameters = t["parameters"]; fn.Parameters == nil {
			fn.Parameters = json.RawMessage(noParameters)
		}
	} else {
		r.dropped.unknown(t, "type", "name", "description", "format")
		fn.Parameters = json.RawMessage(customParameters)
		format, err := customFormat(t)
		if err != nil {
			return err
		}
		fn.Description = strings.TrimSpace(fn.Description + "\n\n" + format)
	}
	declared := chatTool{Type: "function", Function: fn}
	previous, repeated := r.tools[fn.Name]
	if repeated && previous != tool {
		return invalid("%s and %s get the same name", previous, tool)
	}
	if repeated { // the later declaration of a tool counts
		i := slices.IndexFunc(r.out.Tools, func(t chatTool) bool { return t.Function.Name == fn.Name })
		r.out.Tools[i] = declared
	} else {
		r.out.Tools = append(r.out.Tools, declared)
		r.tools[fn.Name] = tool
	}
	delete(r.hints.CustomTools, fn.Name)
	if kind == "custom" {
		if r.hints.CustomTools == nil {
			r.hints.CustomTools = map[string]bool{}
		}
		r.hints.CustomTools[fn.Name] = true
	}
	if tool.Namespace != "" {
		if r.hints.Namespaced == nil {
			r.hints.Namespaced = map[string]NamespacedTool{}
		}
		r.hints.Namespaced[fn.Name] = tool
	}
	return nil
}

// customFormat describes the input format of a custom tool, which the provider
// would otherwise enforce.
func customFormat(t object) (string, error) {
	raw, ok := t["format"]
	if !ok {
		return "", nil
	}
	format, err := parseObject(raw, "tool format")
	if err != nil {
		return "", err
	}
	definition, err := format.str("definition")
	if err != nil || definition == "" {
		return "", err
	}
	syntax, err := format.str("syntax")
	if err != nil {
		return "", err
	}
	return "The input must match this " + strings.TrimSpace(syntax+" grammar") + ":\n" + definition, nil
}

// toolChoice converts tool_choice and parallel_tool_calls once all tools are known.
func (r *responsesInput) toolChoice(in object) error {
	usable := len(r.out.Tools) > 0
	if raw, ok := in["tool_choice"]; ok {
		choice, err := r.choice(raw)
		if err != nil {
			return err
		}
		if usable && choice != nil {
			r.out.ToolChoice = choice
		} else {
			r.dropped["tool_choice"] = true
		}
	}
	if _, ok := in["parallel_tool_calls"]; ok {
		parallel, err := in.boolean("parallel_tool_calls")
		if err != nil {
			return err
		}
		if usable {
			r.out.ParallelToolCalls = &parallel
		} else {
			r.dropped["parallel_tool_calls"] = true
		}
	}
	return nil
}

// choice returns nil for a tool that was left out.
func (r *responsesInput) choice(raw json.RawMessage) (any, error) {
	var mode string
	if json.Unmarshal(raw, &mode) == nil {
		switch mode {
		case "auto", "none", "required":
			return mode, nil
		}
		return nil, invalid("unsupported tool_choice %q", clip(mode))
	}
	choice, err := parseObject(raw, "tool_choice")
	if err != nil {
		return nil, err
	}
	kind, err := choice.str("type")
	if err != nil {
		return nil, err
	}
	if kind != "function" && kind != "custom" {
		if r.dropped["tool:"+kind] {
			return nil, nil
		}
		return nil, invalid("unsupported tool_choice type %q", clip(kind))
	}
	name, err := choice.required("name", "tool_choice")
	if err != nil {
		return nil, err
	}
	namespace, err := choice.str("namespace")
	if err != nil {
		return nil, err
	}
	name = upstreamToolName(namespace, name)
	if _, ok := r.tools[name]; !ok {
		return nil, nil
	}
	return map[string]any{"type": "function", "function": map[string]string{"name": name}}, nil
}
