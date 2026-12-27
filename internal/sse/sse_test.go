package sse

import (
	"bytes"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
	"testing/iotest"
)

func readAll(t *testing.T, r io.Reader) []Event {
	t.Helper()
	rd := NewReader(r)
	var out []Event
	for {
		e, err := rd.Next()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatalf("Next: %v", err)
		}
		out = append(out, e)
	}
}

func ev(name, data string) Event { return Event{Name: name, Data: []byte(data)} }

func TestReader(t *testing.T) {
	cases := []struct {
		name, in string
		want     []Event
	}{
		{"crlf", "event: a\r\ndata: 1\r\n\r\ndata: 2\r\n\r\n", []Event{ev("a", "1"), ev("", "2")}},
		{"multiline data", "data: x\ndata: y\ndata:\ndata:  z\n\n", []Event{ev("", "x\ny\n\n z")}},
		{"comments and unknown fields", ": ping\nid: 7\nretry: 1\ndata: 1\n: mid\n\n: end\n\n", []Event{ev("", "1")}},
		{"name without data is discarded", "event: a\n\ndata: 1\n\n", []Event{ev("", "1")}},
		{"done is data", "data: [DONE]\n\n", []Event{ev("", "[DONE]")}},
		{"no trailing blank line", "event: a\ndata: 1", []Event{ev("a", "1")}},
		{"no data at eof", "data: 1\n\nevent: a\n", []Event{ev("", "1")}},
		{"leading bom", "\ufeffdata: 1\n\n", []Event{ev("", "1")}},
		{"empty", "", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := readAll(t, strings.NewReader(c.in)); !reflect.DeepEqual(got, c.want) {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

// One byte per read splits every multi-byte rune across reads.
func TestReaderSplitRunes(t *testing.T) {
	const text = "Tiếng Việt: đường phố"
	got := readAll(t, iotest.OneByteReader(strings.NewReader("data: "+text+"\n\n")))
	if want := []Event{ev("", text)}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestReaderLongLines(t *testing.T) {
	long := strings.Repeat("a", 1<<20)
	got := readAll(t, strings.NewReader("data: "+long+"\n\n"))
	if len(got) != 1 || string(got[0].Data) != long {
		t.Fatal("1 MiB line not returned intact")
	}

	max := "data:" + strings.Repeat("a", maxLine-len("data:"))
	got = readAll(t, strings.NewReader(max+"\r\n\r\n"))
	if len(got) != 1 || len(got[0].Data) != maxLine-len("data:") {
		t.Fatal("line of exactly the limit rejected")
	}

	for name, in := range map[string]string{
		"one line":     max + "a\n\n",
		"unterminated": max + strings.Repeat("a", 1<<17),
		"many lines":   strings.Repeat("data: "+long+"\n", 17),
	} {
		r := NewReader(strings.NewReader(in))
		_, err := r.Next()
		if !errors.Is(err, ErrTooLong) {
			t.Errorf("%s: err = %v, want ErrTooLong", name, err)
		}
		if _, again := r.Next(); again != err {
			t.Errorf("%s: error not sticky: %v", name, again)
		}
	}
}

func TestReaderPropagatesReadError(t *testing.T) {
	r := NewReader(io.MultiReader(strings.NewReader("data: 1\n"), iotest.ErrReader(io.ErrUnexpectedEOF)))
	if _, err := r.Next(); err != io.ErrUnexpectedEOF {
		t.Errorf("err = %v, want ErrUnexpectedEOF", err)
	}
}

func TestWrite(t *testing.T) {
	var b bytes.Buffer
	if err := Write(&b, ev("a", "1\r\n2\r3")); err != nil {
		t.Fatal(err)
	}
	if err := Write(&b, ev("", "[DONE]")); err != nil {
		t.Fatal(err)
	}
	const want = "event: a\ndata: 1\ndata: 2\ndata: 3\n\ndata: [DONE]\n\n"
	if b.String() != want {
		t.Errorf("got %q, want %q", b.String(), want)
	}
	if err := Write(&b, ev("a\ndata: x", "1")); err == nil {
		t.Error("newline in event name accepted")
	}
}
