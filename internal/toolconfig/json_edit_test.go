package toolconfig

import "testing"

func TestJSONEdit(t *testing.T) {
	set := func(path []string, raw string) func(document) error {
		return func(d document) error { return d.Set(path, value{Raw: raw, Index: -1}) }
	}
	del := func(path ...string) func(document) error {
		return func(d document) error { return d.Delete(path) }
	}
	for _, c := range []struct {
		name, in string
		do       func(document) error
		want     string
	}{
		{"empty file", "", set([]string{"env", "A"}, `"1"`), "{\n  \"env\": {\n    \"A\": \"1\"\n  }\n}\n"},
		{"compact", `{"a":1}`, set([]string{"e", "A"}, `1`), `{"a":1,"e":{"A":1}}`},
		{"one line", `{"a": 1, "b": 2}`, set([]string{"c"}, `3`), `{"a": 1, "b": 2, "c": 3}`},
		{"padded", `{ "a": 1 }`, set([]string{"c"}, `3`), `{ "a": 1, "c": 3 }`},
		{"tabs", "{\n\t\"a\": {}\n}\n", set([]string{"a", "b"}, `3`), "{\n\t\"a\": {\n\t\t\"b\": 3\n\t}\n}\n"},
		{"four", "{\n    \"a\": 1\n}", set([]string{"b", "c"}, `3`), "{\n    \"a\": 1,\n    \"b\": {\n        \"c\": 3\n    }\n}"},
		{"line comment", "{\n  \"a\": 1 // x\n}", set([]string{"b"}, `2`), "{\n  \"a\": 1, // x\n  \"b\": 2\n}"},
		{"trailing comma", "{\n  \"a\": 1, // x\n}", set([]string{"b"}, `2`), "{\n  \"a\": 1, // x\n  \"b\": 2,\n}"},
		{"only a comment", "{\n  // x\n}", set([]string{"b"}, `2`), "{\n  // x\n  \"b\": 2\n}"},
		{"replace", `{"a": /* c */ [1, 2]}`, set([]string{"a"}, `3`), `{"a": /* c */ 3}`},
		{"delete last", "{\n  \"a\": 1,\n  \"b\": 2\n}", del("b"), "{\n  \"a\": 1\n}"},
		{"delete last comma", "{\n  \"a\": 1,\n  \"b\": 2,\n}", del("b"), "{\n  \"a\": 1,\n}"},
		{"delete first", `{"a": 1, "b": 2}`, del("a"), `{"b": 2}`},
		{"delete only", "{\n  \"a\": 1\n}", del("a"), "{}"},
		{"delete missing", `{"a": 1}`, del("x", "y"), `{"a": 1}`},
		{"delete keeps comments", "{\n  // x\n  \"a\": 1, // y\n  \"b\": 2\n}", del("a"), "{\n  // x\n  // y\n  \"b\": 2\n}"},
		{"delete, block comment", "{\"a\": 1, // x\n\"b\": 2, /* y\n*/ \"c\": 3}", del("b"), "{\"a\": 1, // x\n/* y\n*/ \"c\": 3}"},
	} {
		t.Run(c.name, func(t *testing.T) {
			d, err := parseJSON([]byte(c.in))
			if err != nil {
				t.Fatal(err)
			}
			if err := c.do(d); err != nil {
				t.Fatal(err)
			}
			if got := string(d.Bytes()); got != c.want {
				t.Errorf("got\n%s\nwant\n%s", got, c.want)
			}
			if _, err := parseJSON(d.Bytes()); err != nil {
				t.Error(err)
			}
		})
	}
}

// Taking a key out and putting it back gives the same bytes.
func TestJSONMoveOutAndBack(t *testing.T) {
	for _, text := range []string{
		`{"a":1,"k":2,"b":3}`, `{"k": 2, "b": 3}`, `{"a": 1, "k": 2}`,
		"{\n  \"a\": 1,\n  \"k\": 2,\n  \"b\": 3\n}\n",
		"{\n  \"a\": 1, // a\n  // about k\n  \"k\": {\"x\": [1, 2 /* z */]},\n\n  // about b\n  \"b\": 3,\n}\n",
		"{\n  // about k\n  \"k\": 2,\n  \"b\": 3\n}",
		"{\n  \"a\": 1,\n  // about k\n  \"k\": 2\n}",
		"{\r\n\t\"a\": 1,\r\n\t// about k\r\n\t\"k\": 2,\r\n}\r\n",
	} {
		d, err := parseJSON([]byte(text))
		if err != nil {
			t.Fatal(err)
		}
		v, err := d.Get([]string{"k"})
		if err != nil || v == nil {
			t.Fatal(v, err)
		}
		if err := d.Delete([]string{"k"}); err != nil {
			t.Fatal(err)
		}
		if err := d.Set([]string{"k"}, *v); err != nil {
			t.Fatal(err)
		}
		if got := string(d.Bytes()); got != text {
			t.Errorf("got\n%q\nwant\n%q", got, text)
		}
	}
}
