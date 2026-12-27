package translate

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
)

type chatRequest struct {
	Model             string             `json:"model"`
	Messages          []chatMessage      `json:"messages"`
	MaxTokens         json.RawMessage    `json:"max_tokens,omitempty"`
	Temperature       json.RawMessage    `json:"temperature,omitempty"`
	TopP              json.RawMessage    `json:"top_p,omitempty"`
	Stop              json.RawMessage    `json:"stop,omitempty"`
	Stream            bool               `json:"stream,omitempty"`
	StreamOptions     *chatStreamOptions `json:"stream_options,omitempty"`
	Tools             []chatTool         `json:"tools,omitempty"`
	ToolChoice        any                `json:"tool_choice,omitempty"`
	ParallelToolCalls *bool              `json:"parallel_tool_calls,omitempty"`
	ReasoningEffort   string             `json:"reasoning_effort,omitempty"`
	ResponseFormat    any                `json:"response_format,omitempty"`
}

// noParameters is the schema of a tool declared without one.
const noParameters = `{"type":"object","properties":{}}`

type chatStreamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

type chatMessage struct {
	Role       string         `json:"role"`
	Content    any            `json:"content,omitempty"` // string or []chatPart
	ToolCalls  []chatToolCall `json:"tool_calls,omitempty"`
	ToolCallID string         `json:"tool_call_id,omitempty"`
}

type chatPart struct {
	Type     string        `json:"type"`
	Text     string        `json:"text,omitempty"`
	ImageURL *chatImageURL `json:"image_url,omitempty"`
}

type chatImageURL struct {
	URL string `json:"url"`
}

type chatToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type chatTool struct {
	Type     string       `json:"type"`
	Function chatFunction `json:"function"`
}

type chatFunction struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

func messagesToChat(body []byte, model string) (Result, error) {
	in, err := parseObject(body, "body")
	if err != nil {
		return Result{}, err
	}
	dropped := drops{}
	dropped.unknown(in, "model", "messages", "system", "max_tokens", "stop_sequences",
		"temperature", "top_p", "stream", "tools", "tool_choice")

	out := chatRequest{
		Model:       model,
		MaxTokens:   in["max_tokens"],
		Temperature: in["temperature"],
		TopP:        in["top_p"],
		Stop:        in["stop_sequences"],
	}
	if out.Stream, err = in.boolean("stream"); err != nil {
		return Result{}, err
	}
	if out.Stream {
		out.StreamOptions = &chatStreamOptions{IncludeUsage: true}
	}

	if system, ok := in["system"]; ok {
		if out.Messages, err = systemMessage(out.Messages, system, dropped); err != nil {
			return Result{}, err
		}
	}
	messages, err := parseArray(in["messages"], "messages")
	if err != nil || len(messages) == 0 {
		return Result{}, invalid("messages must be a non-empty array")
	}
	for _, raw := range messages {
		m, err := parseObject(raw, "message")
		if err != nil {
			return Result{}, err
		}
		dropped.unknown(m, "role", "content")
		role, err := m.str("role")
		if err != nil {
			return Result{}, err
		}
		switch role {
		case "system":
			out.Messages, err = systemMessage(out.Messages, m["content"], dropped)
		case "user":
			out.Messages, err = userMessages(out.Messages, m["content"], dropped)
		case "assistant":
			out.Messages, err = assistantMessage(out.Messages, m["content"], dropped)
		default:
			err = invalid("unsupported message role")
		}
		if err != nil {
			return Result{}, err
		}
	}

	if !hasConversation(out.Messages) {
		return Result{}, invalid("messages have no content that can be translated")
	}

	if err := chatTools(&out, in, dropped); err != nil {
		return Result{}, err
	}
	encoded, err := marshal(out)
	if err != nil {
		return Result{}, err
	}
	return Result{Body: encoded, Dropped: dropped.names()}, nil
}

// hasConversation reports whether there is more than a system prompt.
func hasConversation(messages []chatMessage) bool {
	return slices.ContainsFunc(messages, func(m chatMessage) bool { return m.Role != "system" })
}

type block struct {
	kind string
	object
}

// clip shortens a client-supplied name for use in an error message.
func clip(s string) string {
	if r := []rune(s); len(r) > 64 {
		return string(r[:64])
	}
	return s
}

// contentBlocks reads content given as a string or as an array of blocks.
func contentBlocks(raw json.RawMessage) ([]block, error) {
	if len(raw) > 0 && raw[0] == '"' {
		return []block{{"text", object{"text": raw}}}, nil
	}
	items, err := parseArray(raw, "content")
	if err != nil {
		return nil, invalid("content must be a string or an array")
	}
	blocks := make([]block, len(items))
	for i, item := range items {
		o, err := parseObject(item, "content block")
		if err != nil {
			return nil, err
		}
		kind, err := o.required("type", "content block")
		if err != nil {
			return nil, err
		}
		blocks[i] = block{kind, o}
	}
	return blocks, nil
}

// providerOnly lists the blocks that mean nothing to another provider: reasoning
// and the calls and results of tools the original provider ran itself.
var providerOnly = map[string]bool{
	"thinking": true, "redacted_thinking": true,
	"server_tool_use": true, "mcp_tool_use": true, "mcp_tool_result": true,
	"web_search_tool_result": true, "web_fetch_tool_result": true, "tool_search_tool_result": true,
	"code_execution_tool_result": true, "bash_code_execution_tool_result": true,
	"text_editor_code_execution_tool_result": true,
}

// drop records a provider-only block. Any other block would silently change the
// history, so it is an error.
func (b block) drop(dropped drops) error {
	if !providerOnly[b.kind] {
		return invalid("unsupported content block %q", clip(b.kind))
	}
	dropped[b.kind] = true
	return nil
}

// text returns the text of a text block.
func (b block) text(dropped drops) (string, error) {
	dropped.unknown(b.object, "type", "text")
	return b.str("text")
}

// part converts a text or image block of user content. Empty text gives nil.
func (b block) part(dropped drops) (*chatPart, error) {
	switch b.kind {
	case "text":
		text, err := b.text(dropped)
		if err != nil || text == "" {
			return nil, err
		}
		return &chatPart{Type: "text", Text: text}, nil
	case "image":
		dropped.unknown(b.object, "type", "source")
		url, err := imageURL(b.object["source"])
		if err != nil {
			return nil, err
		}
		return &chatPart{Type: "image_url", ImageURL: &chatImageURL{url}}, nil
	}
	return nil, invalid("unsupported content block %q", clip(b.kind))
}

func imageURL(raw json.RawMessage) (string, error) {
	source, err := parseObject(raw, "image source")
	if err != nil {
		return "", err
	}
	kind, err := source.str("type")
	if err != nil {
		return "", err
	}
	switch kind {
	case "url":
		return source.required("url", "image source")
	case "base64":
		mediaType, err := source.required("media_type", "image source")
		if err != nil {
			return "", err
		}
		data, err := source.required("data", "image source")
		if err != nil {
			return "", err
		}
		return "data:" + mediaType + ";base64," + data, nil
	}
	return "", invalid("unsupported image source type %q", clip(kind))
}

func systemMessage(out []chatMessage, content json.RawMessage, dropped drops) ([]chatMessage, error) {
	blocks, err := contentBlocks(content)
	if err != nil {
		return nil, err
	}
	var texts []string
	for _, b := range blocks {
		if b.kind != "text" {
			if err := b.drop(dropped); err != nil {
				return nil, err
			}
			continue
		}
		text, err := b.text(dropped)
		if err != nil {
			return nil, err
		}
		if text != "" {
			texts = append(texts, text)
		}
	}
	if len(texts) > 0 {
		out = append(out, chatMessage{Role: "system", Content: strings.Join(texts, "\n")})
	}
	return out, nil
}

// userMessages emits the tool results first, so that they directly follow the
// assistant turn, then one user message with any result images and the rest.
// Results of one turn may be split across consecutive user messages.
func userMessages(out []chatMessage, content json.RawMessage, dropped drops) ([]chatMessage, error) {
	blocks, err := contentBlocks(content)
	if err != nil {
		return nil, err
	}
	var results []chatMessage
	var images, parts []chatPart
	for _, b := range blocks {
		if b.kind == "tool_result" {
			msg, resultImages, err := toolResult(b, dropped)
			if err != nil {
				return nil, err
			}
			results = append(results, msg)
			images = append(images, resultImages...)
			continue
		}
		part, err := b.part(dropped)
		if err != nil {
			return nil, err
		}
		if part != nil {
			parts = append(parts, *part)
		}
	}
	out = slices.Insert(out, resultPosition(out), results...)
	if parts = append(images, parts...); len(parts) > 0 {
		out = append(out, chatMessage{Role: "user", Content: userContent(parts)})
	}
	return out, nil
}

// resultPosition is the index in out for further tool results: before the user
// messages that trail the current tool turn, or the end outside such a turn.
func resultPosition(out []chatMessage) int {
	i := len(out)
	for i > 0 && out[i-1].Role == "user" {
		i--
	}
	if i > 0 && (out[i-1].Role == "tool" || out[i-1].ToolCalls != nil) {
		return i
	}
	return len(out)
}

// userContent uses a plain string for text only, which every provider accepts.
func userContent(parts []chatPart) any {
	texts := make([]string, len(parts))
	for i, p := range parts {
		if p.Type != "text" {
			return parts
		}
		texts[i] = p.Text
	}
	return strings.Join(texts, "\n")
}

func toolResult(b block, dropped drops) (chatMessage, []chatPart, error) {
	dropped.unknown(b.object, "type", "tool_use_id", "content", "is_error")
	msg := chatMessage{Role: "tool"}
	var err error
	if msg.ToolCallID, err = b.required("tool_use_id", "tool_result"); err != nil {
		return msg, nil, err
	}
	isError, err := b.boolean("is_error")
	if err != nil {
		return msg, nil, err
	}
	var texts []string
	var images []chatPart
	if content, ok := b.object["content"]; ok {
		blocks, err := contentBlocks(content)
		if err != nil {
			return msg, nil, err
		}
		for _, inner := range blocks {
			if inner.kind == "tool_reference" {
				// The result of the tool search of Claude Code. The definition of the
				// tool is in the list of tools from then on.
				name, err := inner.required("tool_name", inner.kind)
				if err != nil {
					return msg, nil, err
				}
				texts = append(texts, "The tool "+name+" can be used now.")
				continue
			}
			part, err := inner.part(dropped)
			if err != nil {
				return msg, nil, err
			}
			switch {
			case part == nil:
			case part.Type == "text":
				texts = append(texts, part.Text)
			default:
				images = append(images, *part)
			}
		}
	}
	text := strings.Join(texts, "\n")
	if isError {
		text = "Error: " + text
	}
	msg.Content = text
	return msg, images, nil
}

// assistantMessage keeps text and tool calls. Thinking and server tool blocks
// cannot move to another provider.
func assistantMessage(out []chatMessage, content json.RawMessage, dropped drops) ([]chatMessage, error) {
	blocks, err := contentBlocks(content)
	if err != nil {
		return nil, err
	}
	msg := chatMessage{Role: "assistant"}
	var texts []string
	for _, b := range blocks {
		switch b.kind {
		case "text":
			text, err := b.text(dropped)
			if err != nil {
				return nil, err
			}
			if text != "" {
				texts = append(texts, text)
			}
		case "tool_use":
			call, err := toolCall(b, dropped)
			if err != nil {
				return nil, err
			}
			msg.ToolCalls = append(msg.ToolCalls, call)
		default:
			if err := b.drop(dropped); err != nil {
				return nil, err
			}
		}
	}
	if len(texts) > 0 {
		msg.Content = strings.Join(texts, "\n")
	}
	if msg.Content != nil || msg.ToolCalls != nil {
		out = append(out, msg)
	}
	return out, nil
}

func toolCall(b block, dropped drops) (chatToolCall, error) {
	dropped.unknown(b.object, "type", "id", "name", "input")
	call := chatToolCall{Type: "function"}
	var err error
	if call.ID, err = b.required("id", "tool_use"); err != nil {
		return call, err
	}
	if call.Function.Name, err = b.required("name", "tool_use"); err != nil {
		return call, err
	}
	call.Function.Arguments = "{}"
	if input, ok := b.object["input"]; ok {
		// Compact the original bytes so that large integers stay exact.
		var args bytes.Buffer
		if input[0] != '{' || json.Compact(&args, input) != nil {
			return call, invalid("tool_use input must be an object")
		}
		call.Function.Arguments = args.String()
	}
	return call, nil
}

// chatTools converts tools and tool_choice. Tools with a provider-defined type
// are left out: server tools run at the original provider only, and client tools
// such as bash_*, text_editor_* and computer_* have a schema only its models know.
func chatTools(out *chatRequest, in object, dropped drops) error {
	if raw, ok := in["tools"]; ok {
		tools, err := parseArray(raw, "tools")
		if err != nil {
			return err
		}
		for _, item := range tools {
			t, err := parseObject(item, "tool")
			if err != nil {
				return err
			}
			kind, err := t.str("type")
			if err != nil {
				return err
			}
			if kind != "" && kind != "custom" {
				dropped["tool:"+kind] = true
				continue
			}
			dropped.unknown(t, "type", "name", "description", "input_schema")
			fn := chatFunction{Parameters: t["input_schema"]}
			if fn.Name, err = t.required("name", "tool"); err != nil {
				return err
			}
			if fn.Description, err = t.str("description"); err != nil {
				return err
			}
			if fn.Parameters == nil {
				fn.Parameters = json.RawMessage(noParameters)
			}
			out.Tools = append(out.Tools, chatTool{Type: "function", Function: fn})
		}
	}

	raw, ok := in["tool_choice"]
	if !ok {
		return nil
	}
	choice, err := parseObject(raw, "tool_choice")
	if err != nil {
		return err
	}
	dropped.unknown(choice, "type", "name", "disable_parallel_tool_use")
	kind, err := choice.str("type")
	if err != nil {
		return err
	}
	var converted any
	var name string
	switch kind {
	case "auto", "none":
		converted = kind
	case "any":
		converted = "required"
	case "tool":
		if name, err = choice.required("name", "tool_choice"); err != nil {
			return err
		}
		converted = map[string]any{"type": "function", "function": map[string]string{"name": name}}
	default:
		return invalid("unsupported tool_choice type %q", clip(kind))
	}
	serial, err := choice.boolean("disable_parallel_tool_use")
	if err != nil {
		return err
	}
	// Providers reject a choice without tools, or one naming a missing tool.
	usable := len(out.Tools) > 0
	if usable && (name == "" || hasTool(out.Tools, name)) {
		out.ToolChoice = converted
	} else {
		dropped["tool_choice"] = true
	}
	if serial {
		if usable {
			out.ParallelToolCalls = new(bool)
		} else {
			dropped["parallel_tool_calls"] = true
		}
	}
	return nil
}

func hasTool(tools []chatTool, name string) bool {
	for _, t := range tools {
		if t.Function.Name == name {
			return true
		}
	}
	return false
}
