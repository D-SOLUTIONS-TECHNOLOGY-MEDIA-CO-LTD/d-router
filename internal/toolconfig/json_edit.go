package toolconfig

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/tailscale/hujson"
)

const (
	utf8BOM = "\ufeff"
	blanks  = " \t\r\n"
)

// jsonDoc edits JSON with comments and trailing commas. It works on the syntax tree
// instead of using hujson's Patch, which does not lay out what it adds and deletes
// comments together with a key.
type jsonDoc struct {
	bom  bool
	nl   string
	unit string // one level of indentation
	root hujson.Value
}

func parseJSON(b []byte) (document, error) {
	d := &jsonDoc{nl: "\n", unit: "  "}
	if bytes.Contains(b, []byte("\r\n")) {
		d.nl = "\r\n"
	}
	b, d.bom = bytes.CutPrefix(b, []byte(utf8BOM))
	if len(bytes.Trim(b, blanks)) == 0 {
		b = []byte("{" + d.nl + "}" + d.nl)
	}
	var err error
	// The parser's error can quote file content, so it is not passed on.
	if d.root, err = hujson.Parse(bytes.Clone(b)); err != nil {
		return nil, ErrUnparsable
	}
	root, err := members(d.root.Value)
	if err != nil {
		return nil, err
	}
	if len(root.Members) > 0 {
		if indent, ok := lineIndent(root.Members[0].Name.BeforeExtra); ok && indent != "" {
			d.unit = indent
		}
	}
	return d, nil
}

// decodeJSON returns the value of raw as encoding/json does, with exact numbers.
func decodeJSON(raw string) (any, error) {
	std, err := hujson.Standardize([]byte(raw))
	if err != nil {
		return nil, ErrUnparsable
	}
	dec := json.NewDecoder(bytes.NewReader(std))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) != nil {
		return nil, ErrUnparsable
	}
	return v, nil
}

// members returns v as an object without duplicate keys.
func members(v hujson.ValueTrimmed) (*hujson.Object, error) {
	obj, ok := v.(*hujson.Object)
	if !ok {
		return nil, ErrUnparsable
	}
	seen := map[string]bool{}
	for _, m := range obj.Members {
		name := memberName(m)
		if seen[name] {
			return nil, ErrUnparsable
		}
		seen[name] = true
	}
	return obj, nil
}

func memberName(m hujson.ObjectMember) string {
	lit, _ := m.Name.Value.(hujson.Literal)
	return lit.String()
}

func indexOf(obj *hujson.Object, name string) int {
	for i, m := range obj.Members {
		if memberName(m) == name {
			return i
		}
	}
	return -1
}

// container returns the object at path, or nil if there is none.
func (d *jsonDoc) container(path []string) (*hujson.Object, error) {
	obj, err := members(d.root.Value)
	for _, name := range path {
		if err != nil {
			return nil, err
		}
		i := indexOf(obj, name)
		if i < 0 {
			return nil, nil
		}
		obj, err = members(obj.Members[i].Value.Value)
	}
	return obj, err
}

func (d *jsonDoc) Get(path []string) (*value, error) {
	last := len(path) - 1
	obj, err := d.container(path[:last])
	if err != nil || obj == nil {
		return nil, err
	}
	i := indexOf(obj, path[last])
	if i < 0 {
		return nil, nil
	}
	m := obj.Members[i]
	return &value{
		Raw:   string(hujson.Value{Value: m.Value.Value}.Pack()),
		Index: i,
		Lead:  comments(m.Name.BeforeExtra),
	}, nil
}

func (d *jsonDoc) Empty(path []string) (bool, error) {
	obj, err := d.container(path)
	if err != nil || obj == nil {
		return false, err
	}
	empty := len(obj.Members) == 0 && comments(obj.AfterExtra) == ""
	if len(path) == 0 {
		empty = empty && comments(d.root.BeforeExtra) == "" && comments(d.root.AfterExtra) == ""
	}
	return empty, nil
}

func (d *jsonDoc) Set(path []string, v value) error {
	val, err := hujson.Parse([]byte(v.Raw))
	if err != nil {
		return ErrUnparsable
	}
	obj, err := members(d.root.Value)
	if err != nil {
		return err
	}
	indent, multiline := "", true
	for n, name := range path {
		last := n == len(path)-1
		i := indexOf(obj, name)
		if i < 0 {
			at := place{index: -1, indent: indent, multiline: multiline}
			member := hujson.ValueTrimmed(&hujson.Object{})
			if last {
				member, at.index, at.lead = val.Value, v.Index, v.Lead
			}
			i = d.insert(obj, name, member, at)
		} else if last {
			obj.Members[i].Value.Value = val.Value
		}
		if last {
			return nil
		}
		indent, multiline = lineIndent(obj.Members[i].Name.BeforeExtra)
		if obj, err = members(obj.Members[i].Value.Value); err != nil {
			return err
		}
	}
	return nil
}

// place says where to insert a member. indent is the indentation of the object and
// multiline whether an empty one is opened over several lines.
type place struct {
	index     int
	lead      string
	indent    string
	multiline bool
}

// insert adds a member in the style of the others and returns its index. The
// comments and blanks between two members are the BeforeExtra of the second one, or
// AfterExtra of the object behind the last one. A trailing comma exists if the
// AfterExtra of the last value is not nil.
func (d *jsonDoc) insert(obj *hujson.Object, name string, v hujson.ValueTrimmed, at place) int {
	n := len(obj.Members)
	if at.index < 0 || at.index > n {
		at.index = n
	}
	i, end := at.index, at.index == n
	sep, colon := d.nl+at.indent+d.unit, " "
	switch {
	case n > 0:
		ref := obj.Members[n-1]
		colon = strings.Trim(string(ref.Value.BeforeExtra), "/*")
		if strings.Trim(colon, blanks) != "" {
			colon = " "
		}
		if indent, ok := lineIndent(ref.Name.BeforeExtra); ok {
			sep = d.nl + indent
		} else if len(ref.Name.BeforeExtra) > 0 || colon != "" {
			sep = " "
		} else {
			sep = ""
		}
	case !at.multiline:
		sep = ""
		if root := d.root.Value.(*hujson.Object); len(root.Members) > 0 && len(root.Members[0].Value.BeforeExtra) == 0 {
			colon = ""
		}
	}

	gap := &obj.AfterExtra
	if !end {
		gap = &obj.Members[i].Name.BeforeExtra
	}
	text := string(*gap)
	// What belongs to the member in front stays there, the rest comes behind us.
	cut := sameLine(text)
	if at.lead != "" && strings.HasPrefix(text, at.lead) {
		cut = len(at.lead)
	} else if end {
		cut = len(comments(*gap))
	}
	head, tail := text[:cut], text[cut:]
	if endsInLineComment(head) && !strings.Contains(sep, "\n") {
		sep = d.nl + at.indent + d.unit
	}
	switch {
	case end && n == 0 && at.multiline && !strings.Contains(tail, "\n"):
		tail = d.nl + at.indent
	case !end && tail == "":
		tail = sep
	}
	before := head + sep
	if i == 0 && !end && comments(*gap) == "" && !strings.Contains(text, "\n") {
		before, tail = text, sep // `{"k": 1` begins without a blank
	}
	*gap = hujson.Extra(tail)

	m := hujson.ObjectMember{
		Name:  hujson.Value{BeforeExtra: hujson.Extra(before), Value: hujson.String(name)},
		Value: hujson.Value{BeforeExtra: hujson.Extra(colon), Value: v},
	}
	if end && n > 0 && obj.Members[n-1].Value.AfterExtra != nil {
		m.Value.AfterExtra = hujson.Extra{}
	}
	obj.Members = append(obj.Members, hujson.ObjectMember{})
	copy(obj.Members[i+1:], obj.Members[i:])
	obj.Members[i] = m
	return i
}

// Delete keeps the comments around the member.
func (d *jsonDoc) Delete(path []string) error {
	last := len(path) - 1
	obj, err := d.container(path[:last])
	if err != nil || obj == nil {
		return err
	}
	i := indexOf(obj, path[last])
	if i < 0 {
		return nil
	}
	n := len(obj.Members)
	end, trailingComma := i == n-1, obj.Members[n-1].Value.AfterExtra != nil
	before := string(obj.Members[i].Name.BeforeExtra)
	lead := comments(obj.Members[i].Name.BeforeExtra) + comments(obj.Members[i].Value.AfterExtra)
	gap := &obj.AfterExtra
	if !end {
		gap = &obj.Members[i+1].Name.BeforeExtra
	}
	text := string(*gap)
	sep := before[len(comments(obj.Members[i].Name.BeforeExtra)):]
	switch {
	case lead == "" && comments(*gap) == "":
		if !end {
			text = before
		}
	case sameLine(text) > 0 || lead != "" && !strings.HasPrefix(strings.TrimLeft(text, " \t\r"), "\n"):
		text = lead + sep + strings.TrimLeft(text, " \t")
	default:
		text = lead + text
	}
	obj.Members = append(obj.Members[:i], obj.Members[i+1:]...)
	if end && i > 0 {
		prev := &obj.Members[i-1].Value
		if trailingComma && prev.AfterExtra == nil {
			prev.AfterExtra = hujson.Extra{}
		} else if !trailingComma && prev.AfterExtra != nil {
			text = string(prev.AfterExtra) + text
			prev.AfterExtra = nil
		}
	}
	if len(obj.Members) == 0 && strings.Trim(text, blanks) == "" {
		text = ""
	}
	*gapAfterDelete(obj, i) = hujson.Extra(text)
	return nil
}

func gapAfterDelete(obj *hujson.Object, i int) *hujson.Extra {
	if i < len(obj.Members) {
		return &obj.Members[i].Name.BeforeExtra
	}
	return &obj.AfterExtra
}

func (d *jsonDoc) Bytes() []byte {
	b := d.root.Pack()
	if d.bom {
		b = append([]byte(utf8BOM), b...)
	}
	return b
}

// comments returns extra up to the end of its last comment, or "".
func comments(extra hujson.Extra) string { return strings.TrimRight(string(extra), blanks) }

// lineIndent returns the indentation of what follows extra, if that is on a line of
// its own.
func lineIndent(extra hujson.Extra) (indent string, ok bool) {
	i := bytes.LastIndexByte(extra, '\n')
	if i < 0 {
		return "", false
	}
	line := string(extra[i+1:])
	return line[:len(line)-len(strings.TrimLeft(line, " \t"))], true
}

// scan walks over the comments of text. It returns the end of the last one that
// begins on the first line, and whether the last one of all is a line comment.
func scan(text string) (firstLine int, lineComment bool) {
	first := true
	for i := 0; i < len(text); {
		switch {
		case strings.HasPrefix(text[i:], "//"):
			end := strings.IndexByte(text[i:], '\n')
			if end < 0 {
				end = len(text) - i
			}
			i += len(strings.TrimRight(text[i:i+end], "\r"))
			lineComment = true
		case strings.HasPrefix(text[i:], "/*"):
			end := strings.Index(text[i+2:], "*/")
			if end < 0 {
				return firstLine, lineComment
			}
			i += end + 4
			lineComment = false
		default:
			first = first && text[i] != '\n'
			i++
			continue
		}
		if first {
			firstLine = i
		}
	}
	return firstLine, lineComment
}

func sameLine(text string) int {
	n, _ := scan(text)
	return n
}

func endsInLineComment(text string) bool {
	_, is := scan(text)
	return is
}
