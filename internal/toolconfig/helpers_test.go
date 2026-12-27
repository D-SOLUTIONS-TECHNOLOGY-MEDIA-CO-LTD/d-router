package toolconfig

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"drouter/internal/secrets"
)

const (
	testKey  = "dr-0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	userKey  = "sk-user-secret-ABCD"
	testPort = 20777
)

// fullTests makes the longest tests try everything. Without it they try enough to notice
// a mistake soon: go test -race takes four times as long.
var fullTests = os.Getenv("DROUTER_TEST_FULL") != ""

var endpoint = Endpoint{Port: testPort, Key: testKey}

// env is a manager whose home, environment and data directory are temporary.
type env struct {
	*testing.T
	m       *Manager
	home    string
	data    string
	secrets secrets.Store
	vars    map[string]string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	root := t.TempDir()
	e := &env{T: t, home: filepath.Join(root, "home"), data: filepath.Join(root, "data"), secrets: secrets.NewMemory(), vars: map[string]string{}}
	if err := os.Mkdir(e.home, 0o755); err != nil {
		t.Fatal(err)
	}
	e.m = e.newManager()
	return e
}

func (e *env) newManager() *Manager {
	m := New(e.home, e.secrets, e.data)
	m.getenv = func(name string) string { return e.vars[name] }
	m.binDirs = nil
	return m
}

func (e *env) path(rel string) string { return filepath.Join(e.home, filepath.FromSlash(rel)) }

func (e *env) write(rel, text string) string {
	e.Helper()
	p := e.path(rel)
	e.ok(os.MkdirAll(filepath.Dir(p), 0o755))
	e.ok(os.WriteFile(p, []byte(text), 0o644))
	return p
}

func (e *env) read(rel string) string {
	e.Helper()
	b, err := os.ReadFile(e.path(rel))
	e.ok(err)
	return string(b)
}

func (e *env) edit(rel, old, new string) {
	e.Helper()
	text := e.read(rel)
	if !strings.Contains(text, old) {
		e.Fatalf("%q is not in:\n%s", old, text)
	}
	e.write(rel, strings.Replace(text, old, new, 1))
}

func (e *env) missing(rel string) {
	e.Helper()
	if _, err := os.Lstat(e.path(rel)); !errors.Is(err, fs.ErrNotExist) {
		e.Errorf("%s exists (%v)", rel, err)
	}
}

func (e *env) ok(err error) {
	e.Helper()
	if err != nil {
		e.Fatal(err)
	}
}

func (e *env) connect(id string) {
	e.Helper()
	e.ok(e.m.Connect(id, endpoint))
}

func (e *env) disconnect(id string) {
	e.Helper()
	e.ok(e.m.Disconnect(id))
}

func (e *env) status(id string) ToolStatus {
	e.Helper()
	for _, s := range e.m.Status() {
		if s.ID == id {
			return s
		}
	}
	e.Fatalf("no status for %s", id)
	return ToolStatus{}
}

func (e *env) equal(rel, want string) {
	e.Helper()
	if got := e.read(rel); got != want {
		e.Errorf("%s is\n%q\nwant\n%q", rel, got, want)
	}
}

// get returns the decoded value at a dotted path; "/" separates segments.
func get(t *testing.T, text, path string) any {
	t.Helper()
	return at(decoded(t, text), path)
}

func at(v any, path string) any {
	for _, name := range strings.Split(path, "/") {
		obj, _ := v.(map[string]any)
		v = obj[name]
	}
	return v
}

func decoded(t *testing.T, text string) any {
	t.Helper()
	return decodedAs(t, "x.json", text)
}

// decodedAs reads text in the format of the file name.
func decodedAs(t *testing.T, name, text string) any {
	t.Helper()
	var v any
	var err error
	if text = strings.TrimPrefix(text, "\ufeff"); strings.HasSuffix(name, ".toml") {
		v, err = decodeTree(text)
	} else {
		v, err = decodeJSON(text)
	}
	if err != nil {
		t.Fatalf("%v in:\n%s", err, text)
	}
	return v
}

func (e *env) has(rel string, want map[string]any) {
	e.Helper()
	v := decodedAs(e.T, rel, e.read(rel))
	for path, w := range want {
		if got := at(v, path); !reflect.DeepEqual(got, w) {
			e.Errorf("%s: %s = %v, want %v", rel, path, got, w)
		}
	}
}

// strict fails if the text is not standard JSON.
func strict(t *testing.T, text string) {
	t.Helper()
	if !json.Valid([]byte(text)) {
		t.Errorf("not strict JSON:\n%s", text)
	}
}

// files returns the content of every file below dir.
func files(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		out[p] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}
