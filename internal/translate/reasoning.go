package translate

import (
	"container/list"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"drouter/internal/sse"
)

// Some providers require data of their own back together with tool results:
// message-level reasoning text, or an extra_content object on each tool call.
// Clients of other formats cannot carry it, so it is kept here. The content is
// private: it is never logged or put in errors.

// entryCost is counted for every entry and watched call besides its data.
const entryCost = 256

// reasoningKey identifies a tool call of one provider instance.
type reasoningKey struct{ provider, callID string }

// reasoningText is the reasoning of one message, shared by its calls.
type reasoningText struct {
	field string // "reasoning_content" or "reasoning"
	value []byte // JSON string
	refs  int    // entries that use it
}

type reasoningEntry struct {
	key     reasoningKey
	text    *reasoningText // nil without reasoning
	extra   []byte         // extra_content as received
	expires time.Time
}

func (e *reasoningEntry) cost() int {
	return entryCost + len(e.key.provider) + len(e.key.callID) + len(e.extra)
}

// capturedCall is what is kept of one tool call.
type capturedCall struct {
	id    string
	extra []byte
}

// ReasoningCache keeps the data by tool call until it expires or newer data needs
// the space. It is safe for concurrent use.
type ReasoningCache struct {
	ttl      time.Duration
	maxBytes int
	now      func() time.Time

	mu      sync.Mutex
	entries map[reasoningKey]*list.Element
	order   *list.List // of *reasoningEntry, oldest first
	size    int
}

// NewReasoningCache returns a cache of at most maxBytes whose entries live for
// ttl.
func NewReasoningCache(ttl time.Duration, maxBytes int, now func() time.Time) *ReasoningCache {
	return &ReasoningCache{
		ttl: ttl, maxBytes: maxBytes, now: now,
		entries: map[reasoningKey]*list.Element{}, order: list.New(),
	}
}

// Capture stores the data of an assistant Chat message with tool calls, as the
// provider sent it. Anything else is ignored.
func (c *ReasoningCache) Capture(provider string, chatMessage []byte) {
	var m struct {
		ReasoningContent json.RawMessage `json:"reasoning_content"`
		Reasoning        json.RawMessage `json:"reasoning"`
		ToolCalls        []struct {
			ID           string          `json:"id"`
			ExtraContent json.RawMessage `json:"extra_content"`
		} `json:"tool_calls"`
	}
	if json.Unmarshal(chatMessage, &m) != nil {
		return
	}
	var text *reasoningText
	if isText(m.ReasoningContent) {
		text = &reasoningText{field: "reasoning_content", value: m.ReasoningContent}
	} else if isText(m.Reasoning) {
		text = &reasoningText{field: "reasoning", value: m.Reasoning}
	}
	calls := make([]capturedCall, len(m.ToolCalls))
	for i, call := range m.ToolCalls {
		calls[i] = capturedCall{call.ID, call.ExtraContent}
	}
	c.store(provider, text, calls)
}

// isText reports whether raw is a non-empty JSON string.
func isText(raw []byte) bool { return len(raw) > 2 && raw[0] == '"' }

// blankValue reports a value that holds nothing.
func blankValue(raw []byte) bool {
	switch string(raw) {
	case "", "null", `""`, "{}", "[]":
		return true
	}
	return false
}

// store replaces the entries of the calls. Calls without an ID are skipped, and
// so are entries too large for the cache.
func (c *ReasoningCache) store(provider string, text *reasoningText, calls []capturedCall) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	// All entries live equally long, so the oldest expire first.
	for front := c.order.Front(); front != nil && !now.Before(front.Value.(*reasoningEntry).expires); front = c.order.Front() {
		c.remove(front)
	}
	for _, call := range calls {
		if call.id == "" {
			continue
		}
		e := &reasoningEntry{key: reasoningKey{provider, call.id}, text: text, expires: now.Add(c.ttl)}
		if !blankValue(call.extra) {
			e.extra = call.extra
		}
		if old := c.entries[e.key]; old != nil {
			c.remove(old)
		}
		need := e.cost()
		if text != nil {
			need += len(text.value)
		}
		if text == nil && e.extra == nil || need > c.maxBytes {
			continue
		}
		c.size += e.cost()
		if text != nil {
			if text.refs == 0 {
				c.size += len(text.value)
			}
			text.refs++
		}
		c.entries[e.key] = c.order.PushBack(e)
		for c.size > c.maxBytes {
			c.remove(c.order.Front())
		}
	}
}

// remove drops an entry. The caller holds mu.
func (c *ReasoningCache) remove(element *list.Element) {
	e := c.order.Remove(element).(*reasoningEntry)
	delete(c.entries, e.key)
	c.size -= e.cost()
	if e.text != nil {
		if e.text.refs--; e.text.refs == 0 {
			c.size -= len(e.text.value)
		}
	}
}

// lookup returns the live entry of a call, or nil. An entry is not changed after
// it is stored, apart from the reference count of its text.
func (c *ReasoningCache) lookup(provider, callID string) *reasoningEntry {
	c.mu.Lock()
	defer c.mu.Unlock()
	element := c.entries[reasoningKey{provider, callID}]
	if element == nil {
		return nil
	}
	e := element.Value.(*reasoningEntry)
	if !c.now().Before(e.expires) {
		c.remove(element)
		return nil
	}
	return e
}

// Restore puts the stored data back into the assistant messages of a Chat request
// that have tool calls. It never replaces a value the request has. When there is
// nothing to add, chatRequest itself is returned; otherwise all other values keep
// their bytes and order.
func (c *ReasoningCache) Restore(provider string, chatRequest []byte) []byte {
	return editMessages(chatRequest, func(message []byte) []byte { return c.restoreMessage(provider, message) })
}

// editMessages replaces the messages of a Chat request for which edit does not
// return nil. All other bytes are kept.
func editMessages(chatRequest []byte, edit func(message []byte) []byte) []byte {
	members, err := scanObject(chatRequest)
	if err != nil {
		return chatRequest
	}
	var messages []json.RawMessage
	if json.Unmarshal(lastValues(chatRequest, members)["messages"], &messages) != nil {
		return chatRequest
	}
	changed := false
	for i, message := range messages {
		if edited := edit(message); edited != nil {
			messages[i], changed = edited, true
		}
	}
	if !changed {
		return chatRequest
	}
	return splice(chatRequest, members, map[string][]byte{"messages": joinArray(messages)})
}

// BlankReasoning gives every assistant message with tool calls an empty
// reasoning_content if it has none. DeepSeek refuses a running tool loop without the
// field, as after a failover from another provider.
func BlankReasoning(chatRequest []byte) []byte {
	return editMessages(chatRequest, blankReasoning)
}

func blankReasoning(message []byte) []byte {
	members, err := scanObject(message)
	if err != nil {
		return nil
	}
	values := lastValues(message, members)
	var role string
	var calls []json.RawMessage
	if json.Unmarshal(values["role"], &role) != nil || role != "assistant" ||
		json.Unmarshal(values["tool_calls"], &calls) != nil || len(calls) == 0 {
		return nil
	}
	if have := string(values["reasoning_content"]); have != "" && have != "null" {
		return nil
	}
	return splice(message, members, map[string][]byte{"reasoning_content": []byte(`""`)})
}

// lastValues returns the raw value of every key; the last duplicate counts.
func lastValues(obj []byte, members []member) map[string][]byte {
	values := make(map[string][]byte, len(members))
	for _, m := range members {
		values[m.key] = obj[m.start:m.end]
	}
	return values
}

// restoreMessage returns the message with data added, or nil if there is none to
// add.
func (c *ReasoningCache) restoreMessage(provider string, message []byte) []byte {
	members, err := scanObject(message)
	if err != nil {
		return nil
	}
	values := lastValues(message, members)
	var role string
	var calls []json.RawMessage
	if json.Unmarshal(values["role"], &role) != nil || role != "assistant" ||
		json.Unmarshal(values["tool_calls"], &calls) != nil {
		return nil
	}
	var first *reasoningEntry
	changed := false
	for i, call := range calls {
		callMembers, err := scanObject(call)
		if err != nil {
			continue
		}
		fields := lastValues(call, callMembers)
		var id string
		if json.Unmarshal(fields["id"], &id) != nil || id == "" {
			continue
		}
		e := c.lookup(provider, id)
		if e == nil {
			continue
		}
		if first == nil {
			first = e
		}
		if e.extra != nil && blankValue(fields["extra_content"]) {
			calls[i] = splice(call, callMembers, map[string][]byte{"extra_content": e.extra})
			changed = true
		}
	}
	set := map[string][]byte{}
	if changed {
		set["tool_calls"] = joinArray(calls)
	}
	if first != nil && first.text != nil && blankValue(values[first.text.field]) {
		set[first.text.field] = first.text.value
	}
	if len(set) == 0 {
		return nil
	}
	return splice(message, members, set)
}

// watchedCall is one tool call of a stream. Of the block only the ID and the name
// are filled, to tell calls apart.
type watchedCall struct {
	outBlock
	extra []byte
}

// Watcher collects the data of one Chat stream. Unlike the cache it is for one
// goroutine only.
type Watcher struct {
	cache    *ReasoningCache
	provider string

	reasoningContent, reasoning strings.Builder
	calls                       []*watchedCall
	byIndex                     map[int]*watchedCall
	last                        *watchedCall
	held                        int // size of the collected data
	done                        bool
}

// Watch returns a Watcher for one streamed response of the provider.
func (c *ReasoningCache) Watch(provider string) *Watcher {
	return &Watcher{cache: c, provider: provider, byIndex: map[int]*watchedCall{}}
}

// Push reads one upstream event. Events that are not Chat chunks are ignored.
func (w *Watcher) Push(e sse.Event) {
	if w.done {
		return
	}
	chunk, err := decodeChatReply(e.Data) // fails on [DONE] too
	if err != nil {
		return
	}
	for _, choice := range chunk.Choices {
		if choice.Index != 0 {
			continue
		}
		d := choice.Delta
		w.write(&w.reasoningContent, d.ReasoningContent)
		var reasoning string
		if json.Unmarshal(d.Reasoning, &reasoning) == nil {
			w.write(&w.reasoning, reasoning)
		}
		for _, part := range d.ToolCalls {
			w.addCall(part)
		}
	}
	if w.held > w.cache.maxBytes {
		// Too large to be stored: release it and stay silent.
		*w = Watcher{done: true}
	}
}

func (w *Watcher) write(b *strings.Builder, text string) {
	b.WriteString(text)
	w.held += len(text)
}

func (w *Watcher) addCall(part chatCallPart) {
	extra := part.ExtraContent
	if blankValue(extra) {
		extra = nil
	}
	if part.blank() && extra == nil {
		return
	}
	call := w.find(part)
	if call == nil {
		call = &watchedCall{}
		w.calls = append(w.calls, call)
		w.held += entryCost
		if part.Index != nil {
			w.byIndex[*part.Index] = call
		}
	}
	w.last = call
	if call.id == "" {
		call.id = part.ID
		w.held += len(call.id)
	}
	if call.name == "" {
		call.name = part.Function.Name
		w.held += len(call.name)
	}
	// Without an index and an ID, a repeated name may belong to another call.
	ambiguous := part.Index == nil && part.ID == "" && part.Function.Name != ""
	if extra != nil && !(ambiguous && call.extra != nil) {
		w.held += len(extra) - len(call.extra)
		call.extra = extra
	}
}

// find returns the call a fragment belongs to, or nil if it starts one. It goes
// by the index, as the stream translators do, and without one by the ID.
func (w *Watcher) find(part chatCallPart) *watchedCall {
	call := w.last
	if part.Index != nil {
		call = w.byIndex[*part.Index]
	} else if part.ID != "" {
		for _, known := range w.calls {
			if known.id == part.ID {
				return known
			}
		}
	}
	if call == nil || startsNewCall(&call.outBlock, part) {
		return nil
	}
	return call
}

// Finish stores what was collected, once. Without a tool call that has an ID
// nothing is stored.
func (w *Watcher) Finish() {
	if w.done {
		return
	}
	w.done = true
	var text *reasoningText
	for _, f := range []struct{ name, value string }{
		{"reasoning_content", w.reasoningContent.String()}, {"reasoning", w.reasoning.String()},
	} {
		if f.value != "" {
			value, _ := marshal(f.value) // a string, cannot fail
			text = &reasoningText{field: f.name, value: value}
			break
		}
	}
	calls := make([]capturedCall, len(w.calls))
	for i, call := range w.calls {
		calls[i] = capturedCall{call.id, call.extra}
	}
	w.cache.store(w.provider, text, calls)
}
