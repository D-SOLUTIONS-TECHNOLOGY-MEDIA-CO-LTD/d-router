package toolconfig

import (
	"slices"
	"strings"
)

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
