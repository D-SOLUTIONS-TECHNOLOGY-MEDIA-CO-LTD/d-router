package translate

import (
	"strings"

	"drouter/internal/provider"
	"drouter/internal/sse"
)

// maxBuffered bounds the content held in memory: blocks that wait behind an open
// one, and the arguments of all tool calls, which are checked at the end.
const maxBuffered = 16 << 20

// blockCost is counted for every held block, however little it contains.
const blockCost = 512

// outBlock is a content block that is not finished yet.
type outBlock struct {
	kind     string          // "text", "thinking" or "tool_use"
	id, name string          // of a tool call
	index    int             // position in the response, set when opened
	item     string          // ID of the block itself, for the writer
	data     strings.Builder // text not emitted yet, or everything if it is needed again
	sent     int             // how much of data was emitted
	filled   bool            // data holds more than white space
	opened   bool
	complete bool // nothing more can arrive
	cut      bool // ended early by the token limit
}

// blockWriter encodes content blocks as events of the client's format.
type blockWriter interface {
	begin() []sse.Event // opens the response
	open(*outBlock) []sse.Event
	delta(b *outBlock, text string) []sse.Event
	close(*outBlock) []sse.Event
	finish(reason string, hasTools bool, usage *wireUsage) []sse.Event
	fail(cause error) sse.Event
	// whole reports a tool whose arguments go out in one piece and may be any text.
	whole(tool string) bool
}

// chatBlocks reads a Chat stream and emits its content as blocks, strictly one
// after another. Only the first block of the queue is open at the client; content
// of the later ones waits.
//
// Chat does not say when a tool call ends, so the first call streams live and the
// blocks behind it follow when the response ends.
type chatBlocks struct {
	out      blockWriter
	retain   bool // blocks keep their text, because the writer repeats it at the end
	queue    []*outBlock
	tools    map[int]*outBlock // by upstream index
	lastTool *outBlock
	index    int // of the first block in the queue
	held     int // size of the content in memory, limited by maxBuffered
	usage    *wireUsage
	finish   string // finish_reason
	started  bool   // the response was opened
	hasTools bool
	opened   bool // a block was opened, but its events may not be returned yet
	content  bool
	done     bool
	failed   error
}

func newChatBlocks(out blockWriter, retain bool) *chatBlocks {
	return &chatBlocks{out: out, retain: retain, tools: map[int]*outBlock{}}
}

func (s *chatBlocks) HasContent() bool { return s.content }
func (s *chatBlocks) Usage() Usage {
	if s.usage == nil {
		return Usage{}
	}
	return s.usage.total(provider.Chat)
}

func (s *chatBlocks) Push(e sse.Event) ([]sse.Event, error) {
	if s.done || s.failed != nil {
		return nil, s.failed
	}
	if len(e.Data) == 0 {
		return nil, nil
	}
	var out []sse.Event
	var err error
	if string(e.Data) == "[DONE]" {
		out, err = s.end()
	} else if err = s.read(e.Data); err == nil {
		out = s.flush(false)
		if s.held > maxBuffered {
			err = errBuffer
		}
	}
	if err != nil {
		s.failed = err
		return nil, err
	}
	s.content = s.opened
	return out, nil
}

func (s *chatBlocks) Finish(cause error) []sse.Event {
	if s.done {
		return nil
	}
	if cause == nil {
		cause = s.failed
	}
	if cause == nil && s.finish != "" {
		var out []sse.Event
		if out, cause = s.end(); cause == nil {
			s.content = s.opened
			return out
		}
	}
	s.done = true
	return []sse.Event{s.out.fail(cause)}
}

// read adds one chunk to the queue.
func (s *chatBlocks) read(data []byte) error {
	chunk, err := decodeChatReply(data)
	if err != nil {
		return err
	}
	if chunk.Usage != nil {
		s.usage = chunk.Usage
	}
	for _, choice := range chunk.Choices {
		if choice.Index != 0 {
			continue
		}
		if err := s.add(choice.Delta); err != nil {
			return err
		}
		if choice.FinishReason != "" {
			s.finish = choice.FinishReason
		}
	}
	return nil
}

func (s *chatBlocks) add(o chatOutput) error {
	thinking, text, err := o.read()
	if err != nil {
		return err
	}
	s.addText("thinking", thinking)
	s.addText("text", text)
	for _, call := range o.calls() {
		s.addCall(call)
	}
	return nil
}

func (s *chatBlocks) addText(kind, text string) {
	if text == "" {
		return
	}
	var last *outBlock
	if n := len(s.queue); n > 0 {
		last = s.queue[n-1]
	}
	if last == nil || last.kind != kind {
		last = s.addBlock(kind)
	}
	s.write(last, text)
}

func (s *chatBlocks) write(b *outBlock, data string) {
	b.data.WriteString(data)
	b.filled = b.filled || strings.TrimSpace(data) != ""
	s.held += len(data)
}

// addBlock appends a block. That completes a text or thinking block before it, while a
// tool call may still grow.
func (s *chatBlocks) addBlock(kind string) *outBlock {
	if n := len(s.queue); n > 0 && s.queue[n-1].kind != "tool_use" {
		s.queue[n-1].complete = true
	}
	b := &outBlock{kind: kind}
	s.queue = append(s.queue, b)
	s.held += blockCost
	return b
}

func (s *chatBlocks) addCall(call chatCallPart) {
	if call.blank() {
		return
	}
	b := s.lastTool
	if call.Index != nil {
		b = s.tools[*call.Index]
	}
	if b == nil || startsNewCall(b, call) {
		b = s.addBlock("tool_use")
		if call.Index != nil {
			s.tools[*call.Index] = b
		}
	}
	s.lastTool = b
	if b.id == "" {
		b.id = call.ID
		s.held += len(b.id)
	}
	if b.name == "" {
		b.name = call.Function.Name
		s.held += len(b.name)
	}
	s.write(b, call.Function.Arguments)
}

// startsNewCall recognizes a further call from providers that send calls without
// an index, or all with the same one. Without IDs to compare, a different name
// starts a call, and so do more arguments after a complete object. A provider may
// also repeat the name on every fragment of one call.
func startsNewCall(b *outBlock, call chatCallPart) bool {
	name := call.Function.Name
	switch {
	case name == "" || b.name == "":
		return name != "" && b.id != "" && call.ID != "" && b.id != call.ID
	case b.id != "" && call.ID != "":
		return b.id != call.ID
	case name != b.name:
		return true
	}
	return strings.TrimSpace(call.Function.Arguments) != "" && isObject(b.data.String())
}

// isObject reports whether s is one complete JSON object. The check of the last
// byte avoids a full scan for most fragments.
func isObject(s string) bool {
	return strings.HasSuffix(strings.TrimSpace(s), "}") && checkObject([]byte(s)) == nil
}

// flush emits what the order of the blocks allows; final closes all of them. A
// tool call waits for its name, for its ID until none can come any more, and for
// all its arguments if the writer wants them whole.
func (s *chatBlocks) flush(final bool) []sse.Event {
	var out []sse.Event
	for len(s.queue) > 0 {
		b := s.queue[0]
		b.complete = b.complete || final
		if b.kind == "tool_use" && !b.complete && (b.name == "" || b.id == "" || s.out.whole(b.name)) {
			break
		}
		out = s.emit(out, b)
		if !b.complete {
			break
		}
		out = append(out, s.out.close(b)...)
		s.index++
		s.queue = s.queue[1:]
		if !s.retain {
			s.held -= blockCost + len(b.id) + len(b.name) + b.data.Len()
		}
	}
	return out
}

// emit opens the block if needed and sends its pending content.
func (s *chatBlocks) emit(out []sse.Event, b *outBlock) []sse.Event {
	if !b.opened {
		if !s.started {
			// Held back until now so that the router can still switch providers.
			s.started = true
			out = append(out, s.out.begin()...)
		}
		b.opened, s.opened = true, true
		b.index = s.index
		s.hasTools = s.hasTools || b.kind == "tool_use"
		out = append(out, s.out.open(b)...)
	}
	if b.kind == "tool_use" && !b.filled {
		if !b.complete || b.cut || s.out.whole(b.name) {
			return out // white space is held until it is known what follows
		}
		s.held -= b.data.Len()
		b.data.Reset()
		s.write(b, "{}") // a call without arguments
	}
	text := b.data.String()[b.sent:]
	if text == "" {
		return out
	}
	if s.retain || b.kind == "tool_use" {
		b.sent = b.data.Len()
	} else {
		s.held -= b.data.Len()
		b.data.Reset()
	}
	return append(out, s.out.delta(b, text)...)
}

// end closes all blocks and the response. Tool calls stay in the queue until here,
// so every one of them is checked, also those that were already streamed. When the
// token limit cuts calls, their partial arguments go out with the matching stop
// reason, as the native APIs do.
func (s *chatBlocks) end() ([]sse.Event, error) {
	limited := s.finish == "length"
	var kept []*outBlock
	for i, b := range s.queue {
		if b.kind != "tool_use" {
			b.cut = limited && i == len(s.queue)-1
			kept = append(kept, b)
			continue
		}
		b.cut = limited && !isObject(b.data.String())
		if b.cut && b.name == "" {
			continue // cut before anything the client could use
		}
		if b.name == "" || b.filled && !b.cut && !s.out.whole(b.name) && !isObject(b.data.String()) {
			return nil, errToolCall
		}
		kept = append(kept, b)
	}
	s.queue = kept
	out := s.flush(true)
	if !s.started {
		s.started = true
		out = s.out.begin()
	}
	s.done = true
	return append(out, s.out.finish(s.finish, s.hasTools, s.usage)...), nil
}
