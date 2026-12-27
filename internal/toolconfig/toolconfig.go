// Package toolconfig connects coding tools to D-Router by editing their
// configuration files, and puts the files back when they are disconnected.
//
// Before a file is changed, a record is saved: the original of every key we touch,
// and hashes of what we write. A key counts as ours only while it holds one of
// those values; anything else was changed by the user and is left alone.
package toolconfig

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"drouter/internal/secrets"
)

var (
	// ErrUnparsable is returned when a configuration file cannot be read safely:
	// bad syntax, duplicate keys, or another type where an object belongs. The
	// file is left alone.
	ErrUnparsable = errors.New("configuration file cannot be parsed")
	// ErrUnknownTool is returned for a tool ID that is not supported.
	ErrUnknownTool = errors.New("unknown tool")
	// ErrOriginalsLost is returned when the saved originals cannot be decrypted.
	// From Disconnect it means that our values were removed from the file, but the
	// previous ones could not be put back. From Connect it means that nothing was
	// changed, and that Disconnect has to be called first.
	ErrOriginalsLost = errors.New("the original settings could not be restored")
)

// Endpoint is where tools reach D-Router.
type Endpoint struct {
	Port int
	Key  string
}

// Change is one key that Connect changes. An empty Before or After means that the
// key is not set. Secrets are masked.
type Change struct{ Path, Before, After string }

// ToolStatus describes a tool. File is the file that is or would be edited.
type ToolStatus struct {
	ID, Name, File string
	Installed      bool // the program or its configuration directory was found
	Connected      bool // we connected it and it still points to us
	UserModified   bool // we connected it and one of our keys was changed since
}

// document is a parsed configuration file. Its methods fail with ErrUnparsable if
// something on the path is not a container or has duplicate keys.
type document interface {
	// Get returns the value at path, or nil.
	Get(path []string) (*value, error)
	// Set replaces the value at path, or adds it together with missing containers.
	Set(path []string, v value) error
	// Delete removes the value at path, if there is one.
	Delete(path []string) error
	// Empty reports whether path is a container that holds nothing, not even a
	// comment. The empty path is the whole file.
	Empty(path []string) (bool, error)
	// Bytes returns the file. Whatever was not edited is as it was read.
	Bytes() []byte
}

// value is a value as the file spells it. The other fields say where it was, for
// putting it back there; Set only uses them for a value that is not in the file.
type value struct {
	Raw   string
	Index int    // position in its container, negative for the end
	Lead  string // comments in front of it, which stay when it is deleted
}

// setting is one key that connecting changes.
type setting struct {
	path   []string
	raw    string                // the value we write, empty to take the key out
	secret bool                  // raw is the local key
	when   func(raw string) bool // if set, only a present value it accepts is changed
}

type tool struct {
	id, name string
	binary   string
	binPaths []string // usual places of the binary, relative to home
	// file returns the file to edit.
	file     func(m *Manager) string
	parse    func([]byte) (document, error)
	decode   func(raw string) (any, error)
	settings func(Endpoint) []setting
	baseURL  []string // the key that makes the tool use us
}

// Manager connects and disconnects tools. It is safe for concurrent use, but does
// not expect a second process to use the same data directory.
type Manager struct {
	mu          sync.Mutex
	home        string
	vault       *vault
	tools       []tool
	getenv      func(string) string
	binDirs     []string     // places to look for programs besides PATH
	beforeWrite func(string) // test hook, right before a tool's file is replaced
}

// New returns a manager for the tools of the user with the given home directory.
// The key that encrypts saved originals is kept in s, everything else in dataDir.
func New(home string, s secrets.Store, dataDir string) *Manager {
	m := &Manager{
		home:   home,
		vault:  &vault{dir: filepath.Join(dataDir, "toolconfig"), secrets: s},
		tools:  jsonTools(),
		getenv: os.Getenv,
	}
	if runtime.GOOS != "windows" {
		// An app started from the desktop has a short PATH.
		m.binDirs = []string{"/usr/local/bin", "/opt/homebrew/bin", "/home/linuxbrew/.linuxbrew/bin", "/usr/bin"}
	}
	return m
}

func (m *Manager) tool(id string) (*tool, error) {
	for i := range m.tools {
		if m.tools[i].id == id {
			return &m.tools[i], nil
		}
	}
	return nil, fmt.Errorf("%w: %q", ErrUnknownTool, id)
}

// Status describes all tools. It never needs the keychain.
func (m *Manager) Status() []ToolStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	var all []ToolStatus
	for i := range m.tools {
		t := &m.tools[i]
		s := ToolStatus{ID: t.id, Name: t.name, File: t.file(m), Installed: m.installed(t)}
		if h, exists := m.vault.readHeader(t.id); exists {
			if h.File != "" {
				s.File = h.File
			}
			s.Connected, s.UserModified = t.inspect(s.File, h)
		}
		all = append(all, s)
	}
	return all
}

func (t *tool) inspect(path string, h header) (connected, modified bool) {
	_, cur, err := open(path)
	if err != nil {
		return false, true
	}
	doc, err := t.parseFile(path, cur)
	if err != nil {
		return false, true
	}
	for _, k := range h.Keys {
		v, err := doc.Get(k.Path)
		ours := err == nil && k.holds(t, h.Salt, v)
		modified = modified || !ours
		if ours && slices.Equal(k.Path, t.baseURL) {
			connected = true
		}
	}
	return connected, modified || len(h.Keys) == 0
}

func (m *Manager) installed(t *tool) bool {
	if isDir(filepath.Dir(t.file(m))) {
		return true
	}
	dirs := append(filepath.SplitList(m.getenv("PATH")), m.binDirs...)
	for _, p := range t.binPaths {
		dirs = append(dirs, filepath.Join(m.home, filepath.FromSlash(p)))
	}
	names := []string{t.binary}
	if runtime.GOOS == "windows" {
		names = []string{t.binary + ".exe", t.binary + ".cmd"}
	}
	for _, dir := range dirs {
		if !filepath.IsAbs(dir) {
			continue
		}
		for _, name := range names {
			fi, err := os.Stat(filepath.Join(dir, name))
			if err == nil && fi.Mode().IsRegular() && (runtime.GOOS == "windows" || fi.Mode()&0o111 != 0) {
				return true
			}
		}
	}
	return false
}

// step is what connecting does to one key.
type step struct {
	setting
	cur    *value // in the file now
	apply  bool   // false if the key stays as it is
	target string // the value after connecting, empty for none
}

func (t *tool) parseFile(path string, c content) (document, error) {
	doc, err := t.parse(c.data)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrUnparsable, path)
	}
	return doc, nil
}

func (t *tool) plan(path string, doc document, e Endpoint) ([]step, error) {
	var steps []step
	for _, s := range t.settings(e) {
		cur, err := doc.Get(s.path)
		if err != nil {
			return nil, fmt.Errorf("%w: %s", ErrUnparsable, path)
		}
		st := step{setting: s, cur: cur, apply: s.when == nil || cur != nil && s.when(cur.Raw)}
		if st.apply {
			st.target = s.raw
		} else if cur != nil {
			st.target = cur.Raw
		}
		steps = append(steps, st)
	}
	return steps, nil
}

// Preview returns what Connect would change now. It writes nothing.
func (m *Manager) Preview(id string, e Endpoint) ([]Change, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, err := m.checked(id, e)
	if err != nil {
		return nil, err
	}
	path := t.file(m)
	_, cur, err := open(path)
	if err != nil {
		return nil, err
	}
	doc, err := t.parseFile(path, cur)
	if err != nil {
		return nil, err
	}
	steps, err := t.plan(path, doc, e)
	if err != nil {
		return nil, err
	}
	var changes []Change
	for _, s := range steps {
		if t.same(s.cur, s.target) {
			continue
		}
		name, before := s.path[len(s.path)-1], ""
		if s.cur != nil {
			before = display(name, s.cur.Raw, t.decode)
		}
		changes = append(changes, Change{strings.Join(s.path, "."), before, display(name, s.target, t.decode)})
	}
	return changes, nil
}

func (m *Manager) checked(id string, e Endpoint) (*tool, error) {
	t, err := m.tool(id)
	if err != nil {
		return nil, err
	}
	if e.Port < 1 || e.Port > 65535 || e.Key == "" {
		return nil, errors.New("a port and the local key are needed")
	}
	return t, nil
}

// Connect points a tool to D-Router. For a connected tool it writes the current
// values again; the saved originals stay.
func (m *Manager) Connect(id string, e Endpoint) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, err := m.checked(id, e)
	if err != nil {
		return err
	}
	return retry(func() error { return m.connect(t, e) })
}

// Disconnect puts back what Connect changed. Keys the user changed since then stay
// as they are. A tool that is not connected is left alone.
func (m *Manager) Disconnect(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, err := m.tool(id)
	if err != nil {
		return err
	}
	return retry(func() error { return m.disconnect(t) })
}

// retry runs f again if the file was changed by someone else meanwhile.
func retry(f func() error) error {
	for i := 1; ; i++ {
		err := f()
		if !errors.Is(err, errChanged) || i == 5 {
			return err
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (m *Manager) connect(t *tool, e Endpoint) error {
	prior, err := m.vault.load(t.id)
	if err != nil {
		return err
	}
	path := t.file(m)
	if prior != nil && prior.File != path {
		// The tool reads another file now, for example a new opencode.jsonc.
		if err := m.disconnect(t); err != nil {
			return err
		}
		prior = nil
	}
	target, cur, err := open(path)
	if err != nil {
		return err
	}
	doc, err := t.parseFile(path, cur)
	if err != nil {
		return err
	}
	steps, err := t.plan(path, doc, e)
	if err != nil {
		return err
	}
	var dirs []string
	if prior != nil && !cur.exists {
		// The user deleted the file, and the originals with it: start again.
		dirs, prior = prior.Dirs, nil
	}
	rec, err := t.newRecord(prior, path, doc, steps, cur)
	if err != nil {
		return err
	}
	rec.addDirs(dirs)
	rec.addDirs(missingDirs(filepath.Dir(target)))

	for _, s := range steps {
		if t.same(s.cur, s.target) {
			continue
		}
		if s.target == "" {
			err = doc.Delete(s.path)
		} else {
			err = doc.Set(s.path, value{Raw: s.target, Index: -1})
		}
		if err != nil {
			return err
		}
	}
	out := doc.Bytes()
	if err := t.verify(out, steps); err != nil {
		return err
	}
	rec.Sums = append(rec.Sums, sum(out))

	if cur.exists && !prior.wrote(cur) {
		if err := m.vault.saveBackup(t.id, cur.data); err != nil {
			return err
		}
	}
	undo, err := m.vault.save(t.id, rec)
	if err != nil {
		return err
	}
	if cur.exists && bytes.Equal(out, cur.data) {
		return nil
	}
	if err := m.write(target, out, cur); err != nil {
		removeDirs(rec.Dirs)
		return errors.Join(err, undo())
	}
	return nil
}

// newRecord describes the file as it is, before the steps are done.
func (t *tool) newRecord(prior *record, path string, doc document, steps []step, cur content) (*record, error) {
	rec := &record{header: header{File: path, Salt: newSalt()}, MadeFile: !cur.exists}
	var leftovers [][]string
	if prior == nil {
		// Values we wrote may be there without a record, if the data directory was
		// deleted. They must not become the originals.
		var err error
		if leftovers, err = t.leftovers(doc, false); err != nil {
			return nil, err
		}
	}
	oursPresent := len(leftovers) > 0
	done := map[string]bool{}
	for _, s := range steps {
		done[pathID(s.path)] = true
		i := prior.find(s.path)
		ours := i >= 0 && prior.Keys[i].holds(t, prior.Salt, s.cur)
		if !s.apply && !ours {
			continue
		}
		k, orig := keyState{Path: s.path}, s.cur
		if ours {
			// Should we stop before the file is written, this is still in it.
			k.Written = append(k.Written, k.hash(t, rec.Salt, s.cur))
			orig = prior.Originals[i]
			oursPresent = oursPresent || s.cur != nil
		} else if containsPath(leftovers, s.path) {
			k.Written = append(k.Written, k.hash(t, rec.Salt, s.cur))
			orig = nil
			for n := 1; n < len(s.path); n++ {
				rec.addMade(s.path[:n])
			}
		}
		var target *value
		if s.target != "" {
			target = &value{Raw: s.target}
		}
		k.Written = append(k.Written, k.hash(t, rec.Salt, target))
		rec.add(k, orig)
		if s.target != "" {
			for n := 1; n < len(s.path); n++ {
				v, err := doc.Get(s.path[:n])
				if err != nil {
					return nil, err
				}
				if v == nil {
					rec.addMade(s.path[:n])
				}
			}
		}
	}
	if prior == nil {
		if !oursPresent {
			rec.Snapshot = &cur.data
		}
		return rec, nil
	}
	// Keys an older version changed and this one does not.
	for i, k := range prior.Keys {
		if done[pathID(k.Path)] {
			continue
		}
		v, err := doc.Get(k.Path)
		if err != nil {
			return nil, err
		}
		if k.holds(t, prior.Salt, v) {
			rec.add(keyState{Path: k.Path, Written: []string{k.hash(t, rec.Salt, v)}}, prior.Originals[i])
			oursPresent = oursPresent || v != nil
		}
	}
	for _, p := range prior.Made {
		rec.addMade(p)
	}
	rec.addDirs(prior.Dirs)
	switch {
	case prior.wrote(cur):
		rec.Snapshot, rec.MadeFile = prior.Snapshot, prior.MadeFile
		rec.Sums = []string{sum(cur.data)}
	case prior.isSnapshot(cur):
		rec.Snapshot, rec.MadeFile = prior.Snapshot, prior.MadeFile
	default:
		// The user edited the file: only single keys can be put back.
		rec.MadeFile = prior.MadeFile && oursPresent
	}
	return rec, nil
}

// verify reads the edited file again before it is written.
func (t *tool) verify(out []byte, steps []step) error {
	doc, err := t.parse(out)
	if err != nil {
		return errors.New("internal error: the edited configuration cannot be parsed")
	}
	for _, s := range steps {
		if v, err := doc.Get(s.path); err != nil || !t.same(v, s.target) {
			return fmt.Errorf("internal error: %s was not edited correctly", strings.Join(s.path, "."))
		}
	}
	return nil
}

func (m *Manager) disconnect(t *tool) error {
	rec, err := m.vault.load(t.id)
	if errors.Is(err, ErrOriginalsLost) {
		return m.disconnectWithoutRecord(t, err)
	}
	if err != nil || rec == nil {
		return err
	}
	target, cur, err := open(rec.File)
	if err != nil {
		return err
	}
	if !cur.exists || rec.isSnapshot(cur) {
		if !cur.exists {
			removeDirs(rec.Dirs)
		}
		return m.vault.remove(t.id)
	}
	if rec.Snapshot != nil && rec.wrote(cur) {
		if rec.MadeFile {
			err = m.remove(target, cur, rec.Dirs)
		} else {
			err = m.write(target, *rec.Snapshot, cur)
		}
		if err != nil {
			return err
		}
		return m.vault.remove(t.id)
	}

	doc, err := t.parseFile(rec.File, cur)
	if err != nil {
		return err
	}
	if err := t.restore(doc, rec); err != nil {
		return fmt.Errorf("%w: %s", err, rec.File)
	}
	if err := m.vault.saveBackup(t.id, cur.data); err != nil {
		return err
	}
	if empty, err := doc.Empty(nil); err == nil && empty && rec.MadeFile {
		if err := m.remove(target, cur, rec.Dirs); err != nil {
			return err
		}
		return m.vault.remove(t.id)
	}
	if err := m.writeEdited(t, target, doc, cur); err != nil {
		return err
	}
	return m.vault.remove(t.id)
}

// restore puts back the original of every key that still holds our value.
func (t *tool) restore(doc document, rec *record) error {
	type back struct {
		path []string
		v    value
	}
	var moved []back
	for i, k := range rec.Keys {
		cur, err := doc.Get(k.Path)
		if err != nil {
			return err
		}
		orig := rec.Originals[i]
		switch {
		case !k.holds(t, rec.Salt, cur):
			continue
		case orig == nil:
			err = doc.Delete(k.Path)
		case cur != nil:
			err = doc.Set(k.Path, *orig)
		default:
			moved = append(moved, back{k.Path, *orig})
		}
		if err != nil {
			return err
		}
	}
	// With our additions gone, the positions of the originals are right again if
	// they are filled from the front.
	slices.SortStableFunc(moved, func(a, b back) int { return a.v.Index - b.v.Index })
	for _, b := range moved {
		if err := doc.Set(b.path, b.v); err != nil {
			return err
		}
	}
	return pruneEmpty(doc, rec.Made)
}

// pruneEmpty deletes the containers at paths that hold nothing, the inner ones first.
func pruneEmpty(doc document, paths [][]string) error {
	paths = slices.Clone(paths)
	slices.SortStableFunc(paths, func(a, b []string) int { return len(b) - len(a) })
	for _, p := range paths {
		empty, err := doc.Empty(p)
		if err == nil && empty {
			err = doc.Delete(p)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// disconnectWithoutRecord takes out what is recognisably ours. lost is the reason
// and the result.
func (m *Manager) disconnectWithoutRecord(t *tool, lost error) error {
	path := t.file(m)
	if h, _ := m.vault.readHeader(t.id); h.File != "" {
		path = h.File
	}
	target, cur, err := open(path)
	if err != nil {
		return err
	}
	if cur.exists {
		doc, err := t.parseFile(path, cur)
		if err != nil {
			return err
		}
		ours, err := t.leftovers(doc, true)
		if err != nil {
			return fmt.Errorf("%w: %s", err, path)
		}
		var containers [][]string
		for _, p := range ours {
			if err := doc.Delete(p); err != nil {
				return err
			}
			for n := 1; n < len(p); n++ {
				if !containsPath(containers, p[:n]) {
					containers = append(containers, p[:n])
				}
			}
		}
		if err := pruneEmpty(doc, containers); err != nil {
			return err
		}
		if err := m.writeEdited(t, target, doc, cur); err != nil {
			return err
		}
	}
	return errors.Join(lost, m.vault.remove(t.id))
}

var (
	localURL = regexp.MustCompile(`^http://127\.0\.0\.1:\d{1,5}(/v1)?$`)
	localKey = regexp.MustCompile(`^dr-[0-9a-f]{64}$`) // see secrets.EnsureLocalKey
)

// leftovers returns the keys that look like we wrote them. connected says that a
// record exists, so that a local address must be ours. Without one, only the form
// of the local key tells us from another local gateway.
func (t *tool) leftovers(doc document, connected bool) ([][]string, error) {
	var ours [][]string
	urlIsOurs, keyIsOurs := false, false
	settings := t.settings(Endpoint{Port: 1, Key: "x"})
	text := func(path []string) (string, error) {
		v, err := doc.Get(path)
		if err != nil || v == nil {
			return "", err
		}
		x, _ := t.decode(v.Raw)
		s, _ := x.(string)
		return s, nil
	}
	for _, s := range settings {
		v, err := text(s.path)
		if err != nil {
			return nil, err
		}
		if slices.Equal(s.path, t.baseURL) {
			urlIsOurs = localURL.MatchString(v)
		} else if s.secret {
			keyIsOurs = localKey.MatchString(v)
		}
	}
	if !connected && !keyIsOurs {
		return nil, nil
	}
	for _, s := range settings {
		cur, err := doc.Get(s.path)
		if err != nil {
			return nil, err
		}
		is := s.raw != "" && t.same(cur, s.raw)
		if slices.Equal(s.path, t.baseURL) {
			is = urlIsOurs
		} else if s.secret {
			is = cur != nil && (keyIsOurs || urlIsOurs)
		}
		if is {
			ours = append(ours, s.path)
		}
	}
	return ours, nil
}

// writeEdited writes doc unless nothing changed.
func (m *Manager) writeEdited(t *tool, target string, doc document, cur content) error {
	out := doc.Bytes()
	if bytes.Equal(out, cur.data) {
		return nil
	}
	if err := t.verify(out, nil); err != nil {
		return err
	}
	return m.write(target, out, cur)
}

func (m *Manager) write(target string, data []byte, was content) error {
	return replaceFile(target, data, &was, m.beforeWrite)
}

// remove deletes a file we made and the directories we made for it.
func (m *Manager) remove(target string, was content, dirs []string) error {
	if m.beforeWrite != nil {
		m.beforeWrite(target)
	}
	if err := unchanged(target, was); err != nil {
		return err
	}
	if err := os.Remove(target); err != nil {
		return err
	}
	syncDir(filepath.Dir(target))
	removeDirs(dirs)
	return nil
}

// canon is a spelling of raw that does not depend on layout or key order.
func (t *tool) canon(raw string) string {
	v, err := t.decode(raw)
	if err != nil {
		return raw
	}
	b, err := json.Marshal(v)
	if err != nil {
		return raw
	}
	return string(b)
}

// same reports whether v is the value raw; empty means none.
func (t *tool) same(v *value, raw string) bool {
	if v == nil || raw == "" {
		return v == nil && raw == ""
	}
	return t.canon(v.Raw) == t.canon(raw)
}

var secretName = regexp.MustCompile(`(?i)token|key|secret|password|helper|authorization|credential|cookie`)

// display returns a value for people. Strings come without quotes.
func display(name, raw string, decode func(string) (any, error)) string {
	if raw == "" {
		return ""
	}
	v, err := decode(raw)
	if err != nil {
		return "****"
	}
	v = mask(name, v)
	if s, ok := v.(string); ok {
		return s
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if enc.Encode(v) != nil {
		return "****"
	}
	return strings.TrimSpace(b.String())
}

func mask(name string, v any) any {
	if secretName.MatchString(name) {
		if s, ok := v.(string); ok && len(s) >= 12 {
			return "****" + s[len(s)-4:]
		}
		return "****"
	}
	switch v := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, child := range v {
			out[k] = mask(k, child)
		}
		return out
	case []any:
		out := []any{}
		for _, child := range v {
			out = append(out, mask("", child))
		}
		return out
	case string:
		if u, err := url.Parse(v); err == nil && u.User != nil {
			return u.Redacted()
		}
	}
	return v
}
