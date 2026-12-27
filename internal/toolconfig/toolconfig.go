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
	"os"
	"path/filepath"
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
	// ErrIgnoredByTool is a kind of ErrUnparsable: the tool itself does not read a
	// file like this, so connecting it would have no effect.
	ErrIgnoredByTool = fmt.Errorf("%w: the tool ignores a file with comments or trailing commas, remove them first", ErrUnparsable)
	// ErrOriginalsLost is returned when the saved originals are gone or cannot be
	// decrypted. From Disconnect it means that our values were removed from the
	// file, but the previous ones could not be put back. From Connect it means that
	// nothing was changed, and that Disconnect has to be called first, unless
	// ErrOldFileDisconnected comes with it.
	ErrOriginalsLost = errors.New("the original settings could not be restored")
	// ErrCredentialsWithheld is returned by Disconnect when everything is done, but
	// saved settings were not put back, because an address would have come together
	// with credentials or provider switches that do not belong to it.
	ErrCredentialsWithheld = errors.New("some previous settings were not restored, because the address or the credentials were changed")
	// ErrOldFileDisconnected is returned by Connect, together with the reason, if the
	// tool reads another file than before and only the first half was done: the old
	// file is disconnected, the new one is not connected. ErrOriginalsLost and
	// ErrCredentialsWithheld that come with it are about the old file.
	ErrOldFileDisconnected = errors.New("the previous file was disconnected, but the new one could not be connected")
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
	Connected      bool // it points to us
	UserModified   bool // we connected it and one of our keys was changed since
	Port           int  // of the address in its file, 0 if it is not connected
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
	// After is the path of the key or section in front of it, if there is one. TOML only.
	After []string `json:",omitempty"`
	// Source is everything that Delete takes out, if that is more than Raw. TOML only.
	Source string `json:",omitempty"`
	// NL is the line break of the file it is from. TOML only.
	NL string `json:",omitempty"`
	// Address is set for the original of a bound setting: the address it was next to.
	Address *string
}

// setting is one key that connecting changes.
type setting struct {
	path   []string
	raw    string                // the value we write, empty to take the key out
	secret bool                  // raw is the local key
	bound  bool                  // a credential for the address in baseURL, or goes before it
	when   func(raw string) bool // if set, only a present value it accepts is changed
	// whenIn is like when, for a value whose meaning depends on the rest of the file.
	whenIn func(doc document, raw string) bool
	// needed is set for a value without which the tool rejects its container. Ours
	// stays if the user has something else in there.
	needed bool
	// optional is set for a value we only write if there is none. What the user does
	// with it later is their choice, and says nothing about the connection.
	optional bool
}

// changes reports whether connecting changes the key, which has the value cur now.
func (s *setting) changes(doc document, cur *value) bool {
	switch {
	case s.optional:
		return cur == nil
	case s.when != nil:
		return cur != nil && s.when(cur.Raw)
	case s.whenIn != nil:
		return cur != nil && s.whenIn(doc, cur.Raw)
	}
	return true
}

type tool struct {
	id, name string
	binary   string
	binPaths []string // usual places of the binary, relative to home
	// file returns the file to edit.
	file     func(m *Manager) string
	parse    func([]byte) (document, error)
	accepts  func([]byte) bool // if set, whether the tool reads a file that we can parse
	decode   func(raw string) (any, error)
	settings func(Endpoint) []setting
	baseURL  []string // the key that makes the tool use us
	// selector is a second key that has to be ours for the tool to use us, if set.
	selector []string
	// keepAddress is set if the tool would send credentials without an address to some
	// default server. Then our address stays next to credentials the user added to it.
	keepAddress bool
	// reverse makes disconnecting undo the steps of connecting one by one, the last one
	// first. Each original is taken right before its step then, not from the whole file.
	reverse bool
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
		tools:  append(jsonTools(), codexTool()),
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
		h, exists := m.vault.readHeader(t.id)
		if h.File != "" {
			s.File = h.File
		}
		var changed bool
		s.Port, changed = t.inspect(s.File, h)
		s.Connected = s.Port != 0
		s.UserModified = exists && changed
		all = append(all, s)
	}
	return all
}

// inspect returns the port of ours that the tool points to, or 0.
func (t *tool) inspect(path string, h header) (port int, modified bool) {
	_, cur, err := open(path)
	if err != nil {
		return 0, true
	}
	doc, err := t.parseUsable(path, cur)
	if err != nil {
		return 0, true
	}
	rec := &record{header: h}
	marks, err := t.leftovers(doc, rec)
	if err != nil {
		return 0, true
	}
	address := containsPath(marks, t.baseURL)
	selected := t.selector == nil || containsPath(marks, t.selector)
	for i, k := range h.Keys {
		v, err := doc.Get(k.Path)
		ours := err == nil && rec.holds(t, i, v)
		modified = modified || !ours && !t.isOptional(k.Path)
		address = address || ours && slices.Equal(k.Path, t.baseURL)
		selected = selected || ours && slices.Equal(k.Path, t.selector)
	}
	if address && selected {
		v, _ := doc.Get(t.baseURL)
		port = localPort(t.text(v))
	}
	return port, modified || len(h.Keys) == 0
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

// parseUsable also makes sure that the tool will read the file.
func (t *tool) parseUsable(path string, c content) (document, error) {
	doc, err := t.parseFile(path, c)
	if err == nil && t.accepts != nil && !t.accepts(c.data) {
		return nil, fmt.Errorf("%w: %s", ErrIgnoredByTool, path)
	}
	return doc, err
}

func (t *tool) plan(path string, doc document, e Endpoint) ([]step, error) {
	var steps []step
	for _, s := range t.settings(e) {
		cur, err := doc.Get(s.path)
		if err != nil {
			return nil, fmt.Errorf("%w: %s", err, path)
		}
		st := step{setting: s, cur: cur, apply: s.changes(doc, cur)}
		if st.apply {
			st.target = s.raw
		} else if cur != nil {
			st.target = cur.Raw
		}
		steps = append(steps, st)
	}
	return steps, nil
}

// skipDeclined drops the steps for optional values that the user has deleted from a
// connection, described by h, that is still in the file.
func (t *tool) skipDeclined(path string, doc document, h header, steps []step) error {
	if h.File != path {
		return nil
	}
	rec, connected := &record{header: h}, false
	for i, k := range h.Keys {
		v, err := doc.Get(k.Path)
		if err != nil {
			return fmt.Errorf("%w: %s", err, path)
		}
		connected = connected || v != nil && rec.holds(t, i, v) && !t.isOptional(k.Path)
	}
	for i, s := range steps {
		if connected && s.optional && s.cur == nil && rec.find(s.path) >= 0 {
			steps[i].apply, steps[i].target = false, ""
		}
	}
	return nil
}

// apply does the steps in doc.
func (t *tool) apply(path string, doc document, steps []step) error {
	for i, s := range steps {
		if t.same(s.cur, s.target) {
			continue
		}
		var err error
		if t.reverse {
			if steps[i].cur, err = doc.Get(s.path); err != nil {
				return fmt.Errorf("%w: %s", err, path)
			}
		}
		if s.target == "" {
			err = doc.Delete(s.path)
		} else {
			err = doc.Set(s.path, value{Raw: s.target, Index: -1})
		}
		if err != nil {
			return fmt.Errorf("%w: %s", err, path)
		}
	}
	return nil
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
	doc, err := t.parseUsable(path, cur)
	if err != nil {
		return nil, err
	}
	steps, err := t.plan(path, doc, e)
	if err != nil {
		return nil, err
	}
	h, _ := m.vault.readHeader(t.id)
	if err := t.skipDeclined(path, doc, h, steps); err != nil {
		return nil, err
	}
	if err := t.apply(path, doc, steps); err != nil {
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
//
// An error always means that the tool was not connected. If the tool reads another
// file than before, the old one is disconnected first. What Disconnect would report
// about that is saved and returned by the next Disconnect.
func (m *Manager) Connect(id string, e Endpoint) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, err := m.checked(id, e)
	if err != nil {
		return err
	}
	var old left
	err = retry(func() error { return m.connect(t, e, &old) })
	if err != nil && old.done {
		return errors.Join(ErrOldFileDisconnected, err, old.err())
	}
	return err
}

// Disconnect puts back what Connect changed. Keys the user changed since then stay
// as they are. A tool that does not point to us is left alone.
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

// left is what there is to say about a file the tool does not read any more.
type left struct {
	done bool // it was disconnected
	notices
}

func (m *Manager) connect(t *tool, e Endpoint, old *left) error {
	prior, err := m.vault.load(t.id)
	if err != nil {
		return err
	}
	path := t.file(m)
	if prior != nil && prior.File != path {
		// The tool reads another file now, for example a new opencode.jsonc.
		n, err := m.undo(t, prior)
		if err != nil {
			return err
		}
		old.done = true
		old.add(n)
		prior = nil
	}
	target, cur, err := open(path)
	if err != nil {
		return err
	}
	m.sweep(target)
	doc, err := t.parseUsable(path, cur)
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
		old.add(prior.notices)
		dirs, prior = prior.Dirs, nil
	}
	if prior != nil {
		if err := t.skipDeclined(path, doc, prior.header, steps); err != nil {
			return err
		}
	}
	edited, err := t.parseFile(path, cur)
	if err != nil {
		return err
	}
	if err := t.apply(path, edited, steps); err != nil {
		return err
	}
	out := edited.Bytes()
	rec, err := t.newRecord(prior, path, doc, steps, cur)
	if err != nil {
		return err
	}
	rec.notices.add(old.notices)
	rec.addDirs(dirs)
	rec.addDirs(missingDirs(filepath.Dir(target)))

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
	if errors.Is(err, ErrOriginalsLost) || err == nil && rec == nil {
		return m.disconnectWithoutOriginals(t)
	}
	if err != nil {
		return err
	}
	n, err := m.undo(t, rec)
	if err != nil {
		return err
	}
	return n.err()
}

// undo puts the file of a record back and removes the record.
func (m *Manager) undo(t *tool, rec *record) (notices, error) {
	n := rec.notices
	target, cur, err := open(rec.File)
	if err != nil {
		return n, err
	}
	m.sweep(target)
	switch {
	case !cur.exists:
		removeDirs(rec.Dirs)
	case rec.isSnapshot(cur):
	case rec.Snapshot != nil && rec.wrote(cur) && rec.MadeFile:
		err = m.remove(target, cur, rec.Dirs)
	case rec.Snapshot != nil && rec.wrote(cur):
		err = m.write(target, *rec.Snapshot, cur)
	default:
		var more notices
		more, err = m.undoKeys(t, rec, target, cur)
		n.add(more)
	}
	if err != nil {
		return n, err
	}
	return n, m.vault.remove(t.id)
}

// undoKeys puts back single keys of a file that is not as we wrote it.
func (m *Manager) undoKeys(t *tool, rec *record, target string, cur content) (notices, error) {
	doc, err := t.parseFile(rec.File, cur)
	if err != nil {
		return notices{}, err
	}
	n, err := t.restore(doc, rec)
	if err != nil {
		return n, fmt.Errorf("%w: %s", err, rec.File)
	}
	if err := m.vault.saveBackup(t.id, cur.data); err != nil {
		return n, err
	}
	if empty, err := doc.Empty(nil); err == nil && empty && rec.MadeFile {
		return n, m.remove(target, cur, rec.Dirs)
	}
	return n, m.writeEdited(t, target, doc, cur)
}

// text returns a string value, or "" for anything else.
func (t *tool) text(v *value) string {
	if v == nil {
		return ""
	}
	x, _ := t.decode(v.Raw)
	s, _ := x.(string)
	return s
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

// sweep removes what a crash left behind, next to a tool's file and in our data.
func (m *Manager) sweep(target string) {
	removeStale(filepath.Dir(target))
	removeStale(m.vault.dir)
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
