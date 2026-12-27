package toolconfig

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestTOMLEdit(t *testing.T) {
	set := func(raw string, path ...string) func(document) error {
		return func(d document) error { return d.Set(path, value{Raw: raw, Index: -1}) }
	}
	del := func(path ...string) func(document) error {
		return func(d document) error { return d.Delete(path) }
	}
	for _, c := range []struct {
		name, in string
		do       func(document) error
		want     string // empty if the edit is refused
	}{
		{"empty file", "", set("1", "a"), "a = 1\n"},
		{"section in an empty file", "", set("1", "a", "b"), "[a]\nb = 1\n"},
		{"root key before the first table", "[t]\nx = 1\n", set("1", "a"), "a = 1\n\n[t]\nx = 1\n"},
		{"behind the root keys", "b = 1\n# c\n\n[t]\nx = 1\n", set("1", "a"), "b = 1\na = 1\n# c\n\n[t]\nx = 1\n"},
		{"comment of the table", "# file\n\n# t\n[t]\n", set("1", "a"), "# file\n\na = 1\n\n# t\n[t]\n"},
		{"byte order mark", "\ufeff[t]\r\n", set("1", "a"), "\ufeffa = 1\r\n\r\n[t]\r\n"},
		{"no line break at the end", "b = 1", set("1", "t", "a"), "b = 1\n\n[t]\na = 1"},
		{"end of a section", "[t]\n  x = 1 # x\n\n# u\n[u]\n", set("2", "t", "a"), "[t]\n  x = 1 # x\n  a = 2\n\n# u\n[u]\n"},
		{"empty section", "[t] # t\n[u]\n", set("2", "t", "a"), "[t] # t\na = 2\n[u]\n"},
		{"dotted table", "t.x = 1\nb = 2\n", set("2", "t", "a"), "t.x = 1\nt.a = 2\nb = 2\n"},
		{"dotted in a section", "[s]\nt.u.x = 1\n", set("2", "s", "t", "u", "a"), "[s]\nt.u.x = 1\nt.u.a = 2\n"},
		{"dotted and a section below", "t.x = 1\n[t.u]\ny = 1\n", set("2", "t", "a"), "t.x = 1\nt.a = 2\n[t.u]\ny = 1\n"},
		{"only a section below", "[t.u]\ny = 1\n", set("2", "t", "a"), "[t.u]\ny = 1\n\n[t]\na = 2\n"},
		{"tables out of order", "[t.u]\n[x]\n[t]\ny = 1\n[t.v]\n", set("2", "t", "a"), "[t.u]\n[x]\n[t]\ny = 1\na = 2\n[t.v]\n"},
		{"quoted keys", "[ \"t\" . 'u' ]\n\"a\\u0062\" = 1\n", set("2", "t", "u", "ab"), "[ \"t\" . 'u' ]\n\"a\\u0062\" = 2\n"},
		{"key to be quoted", "", set("2", "t u", "a.\"b"), "[\"t u\"]\n\"a.\\\"b\" = 2\n"},
		{"replace keeps the comment", "a   = [ # x\n  \"]\", # ]\n] # y\nb = 1\n", set(`"z"`, "a"), "a   = \"z\" # y\nb = 1\n"},
		{"replace a wrong type", "a = 1979-05-27 07:32:00 # d\n", set(`"z"`, "a"), "a = \"z\" # d\n"},
		{"text in long strings", "x = \"\"\"\na = 1\n[t]\n\\\"\"\" \"\"\"\"\"\ny = '''\na = 1\n''''\na = 1\n", set("2", "a"),
			"x = \"\"\"\na = 1\n[t]\n\\\"\"\" \"\"\"\"\"\ny = '''\na = 1\n''''\na = 2\n"},
		{"same key in an array of tables", "[[l]]\na = 1\n[l.t]\na = 1\n[t]\na = 1\n", set("2", "t", "a"), "[[l]]\na = 1\n[l.t]\na = 1\n[t]\na = 2\n"},
		{"inline table", "t = { x = 1 }\n", set("2", "t", "a"), ""},
		{"inside an inline table", "t = { x = 1 }\n", set("2", "t", "x"), ""},
		{"inline table further up", "[s]\nt = { u = { } }\n", set("2", "s", "t", "u", "x"), ""},
		{"value where a table belongs", "t = 1\n", set("2", "t", "a"), ""},
		{"array of tables", "[[t]]\nx = 1\n", set("2", "t", "a"), ""},
		{"table where a value belongs", "[a]\nx = 1\n", set("2", "a"), ""},
		{"not a value", "", set("2\nb = 3", "a"), ""},

		{"delete", "a = 1 # x\n# b\nb = 1\n", del("a"), "# b\nb = 1\n"},
		{"delete keeps comments above", "# a\na = 1\nb = 1\n", del("a"), "# a\nb = 1\n"},
		{"delete the last root key", "a = 1\n\n[t]\n", del("a"), "[t]\n"},
		{"delete a long value", "b = 1\na = '''\n[x]\n'''\nc = 1\n", del("a"), "b = 1\nc = 1\n"},
		{"delete a section", "a = 1\n\n[t]\nx = 1\n\n# u\n[u]\n", del("t"), "a = 1\n\n# u\n[u]\n"},
		{"delete a section above a comment", "[t]\nx = 1\n# u\n[u]\n", del("t"), "# u\n[u]\n"},
		{"delete a section in parts", "[t]\nx = 1\n[u]\n\n[t.v]\ny = 1\n[[t.w]]\nz = 1\n", del("t"), "[u]\n"},
		{"delete a dotted table", "t.x = 1\nb = 1\nt.y = 1\n", del("t"), "b = 1\n"},
		{"delete a missing key", "a = 1", del("x", "y"), "a = 1"},
		{"delete in an inline table", "t = { x = 1, y = 2 }\n", del("t", "x"), ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			d, err := parseTOML([]byte(c.in))
			if err != nil {
				t.Fatal(err)
			}
			err = c.do(d)
			if c.want == "" {
				if !errors.Is(err, ErrUnparsable) || string(d.Bytes()) != c.in {
					t.Errorf("%v, got\n%s", err, d.Bytes())
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := string(d.Bytes()); got != c.want {
				t.Errorf("got\n%s\nwant\n%s", got, c.want)
			}
		})
	}
}

// An edit that changes anything else is refused.
func TestTOMLAccept(t *testing.T) {
	parsed, err := parseTOML([]byte("a = 1\nb = [1, nan]\n"))
	if err != nil {
		t.Fatal(err)
	}
	d := parsed.(*tomlDoc)
	for text, want := range map[string]bool{
		"a = 1\nb = [1, nan]\n": true, "a = 2\nb = [1, nan]\n": false, "a = 1.0\nb = [1, nan]\n": false, "a = 1\n": false,
		"a = 1\nb = [1, nan]\nc = 1\n": false, "a = 1\nb = [nan, 1]\n": false, "a = ": false,
	} {
		if got := d.accept(text, cloneTree(d.tree), []string{"a"}); got != want {
			t.Errorf("%q: %v", text, got)
		}
	}
}

func TestTOMLEscaping(t *testing.T) {
	for _, s := range []string{"", `a"b\c`, "line\nbreak\r\t\x00\x1f\x7f", "'''\"\"\"", "é\u2028😀", "# no comment", "]}"} {
		if got, err := decodeTOML(tomlRaw(s)); err != nil || got != s {
			t.Errorf("%q: %v, %v", s, got, err)
		}
		if strings.ContainsAny(tomlRaw(s), "\n\r") {
			t.Errorf("%q takes several lines", s)
		}
	}
}

func TestTOMLEmpty(t *testing.T) {
	for text, want := range map[string]bool{
		"[t]\n": true, "[t]\n\n# u\n[u]\n": true, "[t] # c\n": false, "[t]\n# c\n": false, "[t]\nx = 1\n": false, "[t.u]\n": false, "t = {}\n": false, "": false,
	} {
		d, err := parseTOML([]byte(text))
		if err != nil {
			t.Fatal(err)
		}
		if got, err := d.Empty([]string{"t"}); err != nil || got != want {
			t.Errorf("%q: %v, %v", text, got, err)
		}
	}
	for text, want := range map[string]bool{"": true, "\n \n": true, "# c\n": false, "a = 1": false} {
		d, _ := parseTOML([]byte(text))
		if got, err := d.Empty(nil); err != nil || got != want {
			t.Errorf("%q: %v, %v", text, got, err)
		}
	}
}

// Adding our keys and deleting them again gives the same bytes, and so does taking out
// any key and putting it back.
func FuzzTOMLEdit(f *testing.F) {
	for _, text := range slices.Concat(codexTexts, []string{
		toolCases[2].existing, ownProvider, "a.b = 1\na.c = [1, [2, # x\n 3]]\n[a.d]\ne = {f = 1}\n", "a = '''x''''\nb = \"\\\\\"\n[[c]]\n[c.d]\nx = nan\n",
	}) {
		f.Add(text)
	}
	f.Fuzz(func(t *testing.T, text string) {
		parsed, err := parseTOML([]byte(text))
		if err != nil {
			return
		}
		d := parsed.(*tomlDoc)
		if strings.Contains(strings.ReplaceAll(text, "\r\n", ""), "\n") && strings.Contains(text, "\r\n") {
			return // mixed line breaks: the last one may be added in another style
		}
		if d.tree["q"] == nil && d.tree["model_providers"] == nil {
			ours := [][]string{{"q"}, codexProvider("name"), codexProvider("base_url")}
			for _, p := range ours {
				if err := d.Set(p, value{Raw: "1", Index: -1}); err != nil {
					t.Fatalf("%q: %v", text, err)
				}
			}
			for i := range ours {
				if err := d.Delete(ours[len(ours)-1-i]); err != nil {
					t.Fatalf("%q: %v", text, err)
				}
				if err := pruneEmpty(d, [][]string{{"model_providers"}, {"model_providers", "d-router"}}); err != nil {
					t.Fatal(err)
				}
			}
			if got := string(d.Bytes()); got != text {
				t.Fatalf("got %q, want %q", got, text)
			}
		}
		for _, l := range d.lines {
			if l.kind != keyLine || l.array > 0 {
				continue
			}
			v, err := d.Get(l.path)
			if err != nil || v == nil {
				t.Fatalf("%q: %v is %v, %v", text, l.path, v, err)
			}
			before := d.tree
			if err := d.Delete(l.path); err != nil {
				t.Fatalf("%q: delete %v: %v", text, l.path, err)
			}
			if err := d.Set(l.path, *v); err != nil {
				t.Fatalf("%q: set %v: %v", text, l.path, err)
			}
			if !sameTree(d.tree, before) {
				t.Fatalf("%q: values differ", text)
			}
			if got := string(d.Bytes()); got != text {
				t.Fatalf("%v: got %q, want %q", l.path, got, text)
			}
		}
	})
}
