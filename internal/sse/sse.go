// Package sse reads and writes server-sent event streams.
package sse

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"strings"
)

// maxLine bounds one line, and the total data of one event.
const maxLine = 16 << 20

// ErrTooLong reports a line or an event larger than 16 MiB.
var ErrTooLong = errors.New("sse: line or event exceeds 16 MiB")

// Event is one server-sent event. Name is empty for unnamed events.
type Event struct {
	Name string
	Data []byte
}

// Reader decodes events from a stream.
type Reader struct {
	br      *bufio.Reader
	started bool
	err     error // sticky
}

// NewReader returns a Reader on r.
func NewReader(r io.Reader) *Reader { return &Reader{br: bufio.NewReader(r)} }

// Next returns the next event that carries data, or io.EOF at the end of the
// stream. Data accumulated when the stream ends is returned even without the
// closing blank line.
func (r *Reader) Next() (Event, error) {
	var e Event
	hasData := false
	for r.err == nil {
		line, err := r.line()
		if err != nil {
			r.err = err
			if err != io.EOF || len(line) == 0 {
				break
			}
		}
		if len(line) == 0 {
			if hasData {
				return e, nil
			}
			e.Name = ""
			continue
		}
		// A comment line starts with ':' and so has an empty field name.
		field, value, _ := bytes.Cut(line, []byte(":"))
		value = bytes.TrimPrefix(value, []byte(" "))
		switch string(field) {
		case "event":
			e.Name = string(value)
		case "data":
			if hasData {
				e.Data = append(e.Data, '\n')
			}
			if len(e.Data)+len(value) > maxLine {
				r.err = ErrTooLong
				return Event{}, r.err
			}
			// Non-nil even when empty; copies out of the line buffer.
			if e.Data == nil {
				e.Data = []byte{}
			}
			e.Data = append(e.Data, value...)
			hasData = true
		}
	}
	if r.err == io.EOF && hasData {
		return e, nil
	}
	return Event{}, r.err
}

// line returns the next line without its terminator. At the end of the stream
// it returns the unterminated remainder together with io.EOF.
func (r *Reader) line() ([]byte, error) {
	var line []byte
	for {
		frag, err := r.br.ReadSlice('\n')
		line = append(line, frag...)
		if err == bufio.ErrBufferFull {
			if len(line) > maxLine+1 { // +1: a pending '\r'
				return nil, ErrTooLong
			}
			continue
		}
		line = bytes.TrimSuffix(bytes.TrimSuffix(line, []byte("\n")), []byte("\r"))
		if len(line) > maxLine {
			return nil, ErrTooLong
		}
		if !r.started {
			r.started = true
			line = bytes.TrimPrefix(line, []byte("\ufeff"))
		}
		return line, err
	}
}

// Write encodes e to w in a single call. Line breaks in Data become separate
// data lines.
func Write(w io.Writer, e Event) error {
	if strings.ContainsAny(e.Name, "\r\n") {
		return errors.New("sse: line break in event name")
	}
	var b bytes.Buffer
	if e.Name != "" {
		b.WriteString("event: " + e.Name + "\n")
	}
	data := bytes.ReplaceAll(e.Data, []byte("\r\n"), []byte("\n"))
	data = bytes.ReplaceAll(data, []byte("\r"), []byte("\n"))
	for _, line := range bytes.Split(data, []byte("\n")) {
		b.WriteString("data: ")
		b.Write(line)
		b.WriteByte('\n')
	}
	b.WriteByte('\n')
	_, err := w.Write(b.Bytes())
	return err
}
