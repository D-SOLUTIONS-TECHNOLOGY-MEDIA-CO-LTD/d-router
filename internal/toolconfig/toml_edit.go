package toolconfig

import (
	"bytes"
	"fmt"
	"maps"
	"math"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// ErrNotEditable is a kind of ErrUnparsable: the file is fine, but a setting is
// written in a way that we do not change, for example inside an inline table.
var ErrNotEditable = fmt.Errorf("%w: a setting is in a form that cannot be changed safely", ErrUnparsable)

var errInlineTable = fmt.Errorf("%w, write inline tables as [sections] first", ErrNotEditable)

// tomlDoc edits TOML line by line. go-toml checks every edit: if the file then has
// not exactly the expected values, the edit is refused and the document stays as it is.
//
// Blank lines: a new section gets one in front of it, and new root keys get one behind
// them if there were none. Delete takes the same line out again. A file that ends
// without a line break keeps doing so.
//
// What was deleted comes back as it was spelled, with some exceptions if the file was
// changed meanwhile. Its line breaks follow the file as it is then, and a file with any
// CRLF counts as CRLF. A section comes back as an inline table if the file cannot take
// it as a section any more. A comment added behind one of our values goes away with it.
type tomlDoc struct {
	bom   bool
	nl    string
	open  bool   // the last line has no line break in the file; text always has one
	text  string // without byte order mark
	tree  map[string]any
	lines []tomlLine
}

type lineKind int

const (
	blankLine lineKind = iota
	commentLine
	keyLine
	headerLine
)

// tomlLine is a blank line, a comment line, a header, or a key with its value, which can
// take several real lines.
type tomlLine struct {
	kind       lineKind
	start, end int      // in text, with the line break
	path       []string // from the root
	section    int      // index of the header above, -1 for none
	array      int      // length of the shortest path to an array of tables above, or 0
	key        []string // as it is in the line, from the header above
	val, stop  int      // the value, or for a header the end of "]"
}

func parseTOML(b []byte) (document, error) {
	d := &tomlDoc{nl: "\n"}
	if bytes.Contains(b, []byte("\r\n")) {
		d.nl = "\r\n"
	}
	b, d.bom = bytes.CutPrefix(b, []byte(utf8BOM))
	text := string(b)
	if strings.HasSuffix(text, "\r") {
		return nil, ErrUnparsable
	}
	if text != "" && !strings.HasSuffix(text, "\n") {
		d.open = true
		text += d.nl
	}
	if err := d.load(text); err != nil {
		return nil, err
	}
	return d, nil
}

func decodeTree(text string) (map[string]any, error) {
	tree := map[string]any{}
	// The parser's error can quote file content, so it is not passed on.
	if toml.Unmarshal([]byte(text), &tree) != nil {
		return nil, ErrUnparsable
	}
	return tree, nil
}

// decodeTOML returns the value of raw, which is what stands behind the equals sign.
func decodeTOML(raw string) (any, error) {
	tree, err := decodeTree("v = " + raw + "\n")
	if err != nil || len(tree) != 1 {
		return nil, ErrUnparsable
	}
	return tree["v"], nil
}

// tomlRaw writes a string as a basic string.
func tomlRaw(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range strings.ToValidUTF8(s, "\ufffd") {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\u%04X`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

func (d *tomlDoc) load(text string) error {
	tree, err := decodeTree(text)
	if err != nil {
		return err
	}
	lines, err := scanTOML(text)
	if err != nil {
		return err
	}
	d.text, d.tree, d.lines = text, tree, lines
	return nil
}

func (d *tomlDoc) Bytes() []byte {
	text := d.text
	if d.open {
		text = strings.TrimSuffix(text, d.nl)
	}
	if d.bom {
		text = utf8BOM + text
	}
	return []byte(text)
}

// lookup returns the decoded value at path, or nil.
func lookup(tree map[string]any, path []string) (any, error) {
	var v any = tree
	for _, name := range path {
		m, ok := v.(map[string]any)
		if !ok {
			return nil, ErrUnparsable
		}
		if v, ok = m[name]; !ok {
			return nil, nil
		}
	}
	return v, nil
}

func (d *tomlDoc) Get(path []string) (*value, error) {
	x, err := lookup(d.tree, path)
	if err != nil || x == nil {
		return nil, err
	}
	if i := d.find(path); i >= 0 {
		l := d.lines[i]
		v := &value{NL: d.nl, Raw: d.text[l.val:l.stop], Source: d.text[l.start:d.keyLineEnd(i)]}
		d.position(v, i)
		return v, nil
	}
	// A table that is spread over the file, or something in an inline table.
	var b bytes.Buffer
	enc := toml.NewEncoder(&b)
	enc.SetTablesInline(true)
	if enc.Encode(map[string]any{"v": x}) != nil {
		return nil, ErrNotEditable
	}
	_, raw, ok := strings.Cut(strings.TrimSpace(b.String()), "=")
	if !ok {
		return nil, ErrNotEditable
	}
	v := &value{NL: d.nl, Raw: strings.TrimSpace(raw), Index: -1}
	regions := d.regions(path)
	for _, r := range regions {
		v.Source += d.text[r[0]:r[1]]
	}
	if len(regions) == 0 {
		return v, nil
	}
	start := regions[0][0]
	i := slices.IndexFunc(d.lines, func(l tomlLine) bool { return l.start == start })
	above := i - 1
	for above >= 0 && !isHeader(d.lines[above]) {
		above--
	}
	if d.lines[i].kind == keyLine {
		d.position(v, i)
	} else if above >= 0 && d.lines[above].array == 0 {
		v.After = d.lines[above].path
		v.Lead = d.text[d.keysEnd(above):start]
	} else if at := d.behind(path); at <= start {
		v.Lead = d.text[at:start]
	}
	return v, nil
}

// position sets where in its section a key line is.
func (d *tomlDoc) position(v *value, line int) {
	l := d.lines[line]
	before := d.sectionStart(l.section)
	v.Index = 0
	for _, k := range d.keys(l.section) {
		if k >= line {
			break
		}
		v.Index++
		v.After = d.lines[k].path
		before = d.lines[k].end
	}
	v.Lead = d.text[before:l.start]
}

func (d *tomlDoc) Empty(path []string) (bool, error) {
	if len(path) == 0 {
		return !slices.ContainsFunc(d.lines, func(l tomlLine) bool { return l.kind != blankLine }), nil
	}
	x, err := lookup(d.tree, path)
	if err != nil || x == nil {
		return false, err
	}
	m, ok := x.(map[string]any)
	if !ok {
		return false, ErrUnparsable
	}
	if len(m) > 0 {
		return false, nil
	}
	for i, l := range d.lines {
		if l.kind == headerLine && slices.Equal(l.path, path) {
			own := d.text[l.stop:d.sectionEnd(i)]
			return strings.Trim(own, blanks) == "", nil
		}
	}
	return false, nil
}

// Delete removes the lines of a value, with the comment behind it. Comment lines above
// a key stay.
func (d *tomlDoc) Delete(path []string) error {
	x, err := lookup(d.tree, path)
	if err != nil || x == nil {
		return err
	}
	want := cloneTree(d.tree)
	parent, _ := lookup(want, path[:len(path)-1])
	delete(parent.(map[string]any), path[len(path)-1])
	regions := d.regions(path)
	text, last := "", 0
	for _, r := range regions {
		text += d.text[last:r[0]]
		last = r[1]
	}
	text += d.text[last:]
	if len(regions) == 0 || !d.accept(text, want, path) {
		return d.refusal(path)
	}
	return nil
}

func (d *tomlDoc) Set(path []string, v value) error {
	v = d.converted(v)
	x, err := decodeTOML(v.Raw)
	if err != nil {
		return err
	}
	old, err := lookup(d.tree, path)
	if err != nil {
		return err
	}
	want := cloneTree(d.tree)
	m := want
	for _, name := range path[:len(path)-1] {
		if m[name] == nil {
			m[name] = map[string]any{}
		}
		m = m[name].(map[string]any) // lookup has checked this
	}
	m[path[len(path)-1]] = x

	var texts []string
	if old != nil {
		texts = d.replaced(path, v)
	} else {
		texts = d.added(path, v)
	}
	for _, text := range texts {
		if d.accept(text, want, path) {
			return nil
		}
	}
	return d.refusal(path)
}

// refusal returns the reason why the value at path cannot be changed.
func (d *tomlDoc) refusal(path []string) error {
	for _, l := range d.lines {
		if l.kind == keyLine && len(l.path) < len(path) && hasPrefix(path, l.path) && d.text[l.val] == '{' {
			return errInlineTable
		}
	}
	return ErrNotEditable
}

// converted returns v with the line breaks of this file, if the user changed them.
func (d *tomlDoc) converted(v value) value {
	if v.NL == "" || v.NL == d.nl {
		return v
	}
	for _, s := range []*string{&v.Raw, &v.Source, &v.Lead} {
		*s = strings.ReplaceAll(strings.ReplaceAll(*s, "\r\n", "\n"), "\n", d.nl)
	}
	return v
}

// accept takes text over if the file it makes has the values of want.
func (d *tomlDoc) accept(text string, want map[string]any, path []string) bool {
	next := *d
	if next.load(text) != nil {
		return false
	}
	got, err := decodeTree(strings.TrimPrefix(string(next.Bytes()), utf8BOM))
	if err != nil {
		return false
	}
	// A table without keys may or may not be there after an edit in it.
	dropEmpty(got, path)
	dropEmpty(want, path)
	if !sameTree(got, want) {
		return false
	}
	*d = next
	return true
}

// replaced returns the ways to replace the value at path, the best one first.
func (d *tomlDoc) replaced(path []string, v value) (texts []string) {
	i := d.find(path)
	if i < 0 {
		return nil
	}
	l := d.lines[i]
	if key := sourceKey(v.Source); key != nil && slices.Equal(key, l.key) {
		texts = append(texts, d.text[:l.start]+d.oneLine(v.Source)+d.text[l.end:])
	}
	return append(texts, d.text[:l.val]+v.Raw+d.text[l.stop:])
}

// added returns the ways to add a value at path, the best one first.
func (d *tomlDoc) added(path []string, v value) (texts []string) {
	insert := func(at int, s string) { texts = append(texts, d.text[:at]+s+d.text[at:]) }
	table, name := path[:len(path)-1], tomlKey(path[len(path)-1])

	if strings.HasPrefix(strings.TrimLeft(v.Source, blanks), "[") {
		if s, ok := d.section(v.After); ok && s >= 0 {
			at := d.keysEnd(s)
			if strings.HasPrefix(d.text[at:d.trivia(at)], v.Lead) {
				insert(at+len(v.Lead), v.Source)
			} else {
				insert(d.sectionEnd(s), v.Source)
			}
		}
		at := d.behind(path)
		if strings.HasPrefix(d.text[at:d.trivia(at)], v.Lead) {
			at += len(v.Lead)
		}
		insert(at, v.Source)
	} else if key := sourceKey(v.Source); key != nil {
		for n := range path {
			s, ok := d.section(path[:n])
			if !ok || !hasPrefix(key, path[n:]) {
				continue
			}
			at, source := d.place(s, v), v.Source
			if len(d.keys(s)) > 0 {
				source = d.oneLine(source)
			}
			insert(at, source)
		}
	}

	line := func(key string) string { return key + " = " + v.Raw + d.nl }
	if s, ok := d.section(table); ok {
		if keys := d.keys(s); len(keys) > 0 {
			last := d.lines[keys[len(keys)-1]]
			insert(last.end, d.indent(last)+line(name))
		} else if s >= 0 {
			insert(d.lines[s].end, line(name))
		} else if at := d.rootEnd(); slices.ContainsFunc(d.lines, isHeader) {
			insert(at, line(name)+d.nl)
		} else {
			insert(at, line(name))
		}
	}
	// The table may be written with dotted keys, then it cannot have a section.
	for i := len(d.lines) - 1; i >= 0 && len(table) > 0; i-- {
		l := d.lines[i]
		if l.kind == keyLine && l.array == 0 && len(l.path) > len(table) && hasPrefix(l.path, table) {
			from := len(l.path) - len(l.key)
			if from >= len(table) {
				continue
			}
			insert(l.end, d.indent(l)+line(tomlPath(path[from:])))
			break
		}
	}
	if len(table) > 0 {
		sep := ""
		if slices.ContainsFunc(d.lines, func(l tomlLine) bool { return l.kind >= keyLine }) {
			sep = d.nl
		}
		insert(len(d.text), sep+"["+tomlPath(table)+"]"+d.nl+line(name))
	}
	return texts
}

// keysEnd returns the end of the last key of a section, or of its header.
func (d *tomlDoc) keysEnd(header int) int {
	if keys := d.keys(header); len(keys) > 0 {
		return d.lines[keys[len(keys)-1]].end
	}
	return d.sectionStart(header)
}

// behind returns where the sections of a table at path go: behind the table around it.
func (d *tomlDoc) behind(path []string) int {
	at := len(d.text)
	for i, l := range d.lines {
		if l.kind == headerLine && hasPrefix(l.path, path[:len(path)-1]) && !hasPrefix(l.path, path) {
			at = d.sectionEnd(i)
		}
	}
	return at
}

// place returns where in section s a key goes that comes back.
func (d *tomlDoc) place(s int, v value) int {
	keys := d.keys(s)
	starts := []int{d.sectionStart(s)} // of the gaps in front of the keys and behind the last
	for _, k := range keys {
		starts = append(starts, d.lines[k].end)
	}
	i := min(max(v.Index, 0), len(keys))
	if n := slices.IndexFunc(keys, func(k int) bool { return slices.Equal(d.lines[k].path, v.After) }); n >= 0 {
		i = n + 1
	}
	order := []int{starts[i]}
	if strings.Contains(v.Lead, "#") {
		order = append(order, starts...) // the user may have moved the comment
	}
	for _, start := range order {
		gap := d.text[start:d.trivia(start)]
		if strings.HasPrefix(gap, v.Lead) {
			return start + len(v.Lead)
		}
		if n := strings.LastIndex("\n"+gap, "\n"+v.Lead); n >= 0 {
			return start + n + len(v.Lead) // the user added something above
		}
	}
	switch {
	case i < len(keys):
		return d.lines[keys[i]].start
	case i > 0 || s >= 0:
		return starts[i]
	}
	return d.rootEnd()
}

// trivia returns the end of the blank lines and comments that begin at start.
func (d *tomlDoc) trivia(start int) int {
	for _, l := range d.lines {
		if l.start >= start && l.kind >= keyLine {
			return l.start
		}
	}
	return len(d.text)
}

// regions returns the parts of the text to take out for deleting path.
func (d *tomlDoc) regions(path []string) (parts [][2]int) {
	for i, l := range d.lines {
		if l.kind < keyLine || !hasPrefix(l.path, path) || l.array > 0 && l.array < len(path) {
			continue
		}
		if l.kind == headerLine {
			start := l.start
			if i > 0 && d.lines[i-1].kind == blankLine && d.text[d.lines[i-1].start:start] == d.nl &&
				slices.ContainsFunc(d.lines[:i], func(l tomlLine) bool { return l.kind >= keyLine }) {
				start = d.lines[i-1].start
			}
			parts = append(parts, [2]int{start, d.sectionEnd(i)})
		} else if n := len(parts); n == 0 || l.start >= parts[n-1][1] {
			parts = append(parts, [2]int{l.start, d.keyLineEnd(i)})
		}
	}
	return parts
}

// keyLineEnd returns the end of a key line. For the only root key it includes the blank
// line between the root keys and the first section.
func (d *tomlDoc) keyLineEnd(i int) int {
	l := d.lines[i]
	if l.section < 0 && len(d.keys(-1)) == 1 && i+1 < len(d.lines) {
		next := d.lines[i+1]
		if next.kind == blankLine && d.text[next.start:next.end] == d.nl && slices.ContainsFunc(d.lines, isHeader) {
			return next.end
		}
	}
	return l.end
}

// oneLine removes the blank line that keyLineEnd may have added.
func (d *tomlDoc) oneLine(source string) string {
	if strings.HasSuffix(source, d.nl+d.nl) {
		return strings.TrimSuffix(source, d.nl)
	}
	return source
}

func isHeader(l tomlLine) bool { return l.kind == headerLine }

// find returns the line that holds exactly path, or -1.
func (d *tomlDoc) find(path []string) int {
	return slices.IndexFunc(d.lines, func(l tomlLine) bool {
		return l.kind == keyLine && l.array == 0 && slices.Equal(l.path, path)
	})
}

// section returns the header line of a table. The root is -1.
func (d *tomlDoc) section(path []string) (int, bool) {
	if len(path) == 0 {
		return -1, true
	}
	i := slices.IndexFunc(d.lines, func(l tomlLine) bool {
		return l.kind == headerLine && l.array == 0 && slices.Equal(l.path, path)
	})
	return i, i >= 0
}

// keys returns the key lines of a section.
func (d *tomlDoc) keys(section int) (keys []int) {
	for i, l := range d.lines {
		if l.kind == keyLine && l.section == section {
			keys = append(keys, i)
		}
	}
	return keys
}

func (d *tomlDoc) sectionStart(section int) int {
	if section < 0 {
		return 0
	}
	return d.lines[section].end
}

// sectionEnd returns the end of what belongs to a section: its keys and the comments
// up to the next blank line. Comments right above the next header belong to that one.
func (d *tomlDoc) sectionEnd(header int) int {
	end := d.lines[header].end
	comments := end
	for _, l := range d.lines[header+1:] {
		switch l.kind {
		case keyLine:
			end, comments = l.end, l.end
		case commentLine:
			if comments == l.start {
				comments = l.end
			}
		case headerLine:
			if comments == l.start {
				return end
			}
			return comments
		}
	}
	return comments
}

// rootEnd returns where a first root key goes: in front of the first header and the
// comments right above it.
func (d *tomlDoc) rootEnd() int {
	i := slices.IndexFunc(d.lines, isHeader)
	if i < 0 {
		return len(d.text)
	}
	for i > 0 && d.lines[i-1].kind == commentLine {
		i--
	}
	return d.lines[i].start
}

func (d *tomlDoc) indent(l tomlLine) string {
	s := d.text[l.start:l.end]
	return s[:len(s)-len(strings.TrimLeft(s, " \t"))]
}

// sourceKey returns the key at the start of a source line, or nil.
func sourceKey(source string) []string {
	lines, err := scanTOML(source)
	if err != nil || len(lines) == 0 || lines[0].kind != keyLine {
		return nil
	}
	return lines[0].key
}

var bareKey = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

func tomlKey(name string) string {
	if bareKey.MatchString(name) {
		return name
	}
	return tomlRaw(name)
}

func tomlPath(path []string) string {
	var names []string
	for _, name := range path {
		names = append(names, tomlKey(name))
	}
	return strings.Join(names, ".")
}

func hasPrefix(path, prefix []string) bool {
	return len(path) >= len(prefix) && slices.Equal(path[:len(prefix)], prefix)
}

// scanTOML splits text into lines. It relies on go-toml having accepted the text, and
// only has to find out where things begin and end.
func scanTOML(text string) ([]tomlLine, error) {
	var lines []tomlLine
	var arrays [][]string
	section := -1
	for i := 0; i < len(text); {
		l := tomlLine{start: i, section: section}
		i = skipBlanks(text, i)
		switch {
		case i == len(text) || text[i] == '\n' || text[i] == '\r':
			l.kind = blankLine
		case text[i] == '#':
			l.kind = commentLine
		case text[i] == '[':
			l.kind = headerLine
			isArray := strings.HasPrefix(text[i:], "[[")
			for i < len(text) && text[i] == '[' {
				i++
			}
			var ok bool
			if l.path, i, ok = scanKey(text, i); !ok || i == len(text) || text[i] != ']' {
				return nil, ErrUnparsable
			}
			for i < len(text) && text[i] == ']' {
				i++
			}
			l.stop = i
			if isArray && !containsPath(arrays, l.path) {
				arrays = append(arrays, l.path)
			}
			section = len(lines)
		default:
			l.kind = keyLine
			var ok bool
			if l.key, i, ok = scanKey(text, i); !ok || i == len(text) || text[i] != '=' {
				return nil, ErrUnparsable
			}
			l.val = skipBlanks(text, i+1)
			l.stop = scanValue(text, l.val)
			i = l.stop
			if section >= 0 {
				l.path = slices.Clone(lines[section].path)
			}
			l.path = append(l.path, l.key...)
		}
		for _, a := range arrays {
			if hasPrefix(l.path, a) && (l.array == 0 || len(a) < l.array) {
				l.array = len(a)
			}
		}
		if n := strings.IndexByte(text[i:], '\n'); n >= 0 {
			i += n + 1
		} else {
			i = len(text)
		}
		l.end = i
		lines = append(lines, l)
	}
	return lines, nil
}

func skipBlanks(text string, i int) int {
	for i < len(text) && (text[i] == ' ' || text[i] == '\t') {
		i++
	}
	return i
}

// scanKey reads a dotted key and the blanks behind it.
func scanKey(text string, i int) (key []string, next int, ok bool) {
	for {
		i = skipBlanks(text, i)
		start := i
		if i < len(text) && (text[i] == '"' || text[i] == '\'') {
			i = scanString(text, i)
			v, err := decodeTOML(text[start:i])
			s, isText := v.(string)
			if err != nil || !isText {
				return nil, i, false
			}
			key = append(key, s)
		} else {
			for i < len(text) && !strings.ContainsRune(" \t\r\n.=]#", rune(text[i])) {
				i++
			}
			if i == start {
				return nil, i, false
			}
			key = append(key, text[start:i])
		}
		if i = skipBlanks(text, i); i == len(text) || text[i] != '.' {
			return key, i, true
		}
		i++
	}
}

// scanString returns the end of the string that begins at i.
func scanString(text string, i int) int {
	quote := text[i : i+1]
	if long := strings.Repeat(quote, 3); strings.HasPrefix(text[i:], long) {
		quote = long
	}
	for i += len(quote); i < len(text); i++ {
		if text[i] == '\\' && quote[0] == '"' {
			i++
		} else if strings.HasPrefix(text[i:], quote) {
			i += len(quote)
			// Up to two quotes may stand right in front of the closing ones.
			for n := 0; len(quote) == 3 && n < 2 && i < len(text) && text[i] == quote[0]; n++ {
				i++
			}
			return i
		}
	}
	return len(text)
}

// scanValue returns the end of the value that begins at i.
func scanValue(text string, i int) int {
	depth, end := 0, i
	for i < len(text) {
		switch c := text[i]; c {
		case '"', '\'':
			i = scanString(text, i)
			end = i
			continue
		case '#':
			if depth == 0 {
				return end
			}
			for i < len(text) && text[i] != '\n' {
				i++
			}
			continue
		case '\n':
			if depth == 0 {
				return end
			}
		case '[', '{':
			depth++
		case ']', '}':
			depth--
			end = i + 1
		case ' ', '\t', '\r':
		default:
			end = i + 1
		}
		i++
	}
	return end
}

func cloneTree(m map[string]any) map[string]any {
	out := maps.Clone(m)
	for k, v := range out {
		if child, ok := v.(map[string]any); ok {
			out[k] = cloneTree(child)
		}
	}
	return out
}

// dropEmpty removes the tables above path that have no keys.
func dropEmpty(tree map[string]any, path []string) {
	if len(path) < 2 {
		return
	}
	if child, ok := tree[path[0]].(map[string]any); ok {
		dropEmpty(child, path[1:])
		if len(child) == 0 {
			delete(tree, path[0])
		}
	}
}

func sameTree(a, b any) bool {
	switch a := a.(type) {
	case map[string]any:
		b, ok := b.(map[string]any)
		return ok && maps.EqualFunc(a, b, func(x, y any) bool { return sameTree(x, y) })
	case []any:
		b, ok := b.([]any)
		return ok && slices.EqualFunc(a, b, sameTree)
	case float64:
		b, ok := b.(float64)
		return ok && (a == b || math.IsNaN(a) && math.IsNaN(b))
	}
	return reflect.DeepEqual(a, b)
}
