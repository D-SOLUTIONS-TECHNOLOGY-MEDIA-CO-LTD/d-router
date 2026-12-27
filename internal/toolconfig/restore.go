package toolconfig

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// newRecord describes the file as it is, before the steps are done.
func (t *tool) newRecord(prior *record, path string, doc document, steps []step, cur content) (*record, error) {
	rec := &record{header: header{File: path, Salt: newSalt()}, MadeFile: !cur.exists}
	// Values we wrote may be there without being in the record: the file is an older
	// copy, or the data directory was deleted. They must not become the originals.
	marks, err := t.leftovers(doc, prior)
	if err != nil {
		return nil, err
	}
	st, err := t.compare(doc, prior, marks)
	if err != nil {
		return nil, err
	}
	gone := st.gone
	oursPresent := len(marks) > 0
	var taken []int // originals of bound settings that are saved for the first time
	done := map[string]bool{}
	for _, s := range steps {
		done[pathID(s.path)] = true
		i := prior.find(s.path)
		marked := containsPath(marks, s.path)
		ours := i >= 0 && (marked || prior.holds(t, i, s.cur) || gone && s.cur == nil)
		if s.optional && i >= 0 && !s.apply && (s.cur == nil || !ours) {
			// The user deleted or changed it. Remember that.
			k := keyState{Path: s.path}
			k.Written = []string{k.hash(t, rec.Salt, nil)}
			rec.add(k, nil)
			continue
		}
		if !s.apply && !ours && !marked {
			continue
		}
		k, orig := keyState{Path: s.path}, s.cur
		if ours {
			if marked || prior.holds(t, i, s.cur) {
				// Should we stop before the file is written, this is still in it.
				k.Written = append(k.Written, k.hash(t, rec.Salt, s.cur))
			}
			orig = prior.Originals[i]
			if st.foreign && slices.Equal(s.path, t.baseURL) {
				orig = nil
				if t.keepAddress {
					orig = s.cur // what the user added is next to this one
				}
			}
			oursPresent = oursPresent || s.cur != nil
		} else if marked {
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
		if s.bound && !ours && orig != nil {
			taken = append(taken, len(rec.Keys))
		}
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
	if i := rec.find(t.baseURL); i >= 0 {
		address := t.address(rec.Originals[i])
		for _, n := range taken {
			orig := *rec.Originals[n]
			orig.Address = &address
			rec.Originals[n] = &orig
		}
	}
	if prior == nil {
		if rec.Unknown = oursPresent; !oursPresent {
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
		if prior.holds(t, i, v) || gone && v == nil {
			rec.add(keyState{Path: k.Path, Written: []string{k.hash(t, rec.Salt, v)}}, prior.Originals[i])
			oursPresent = oursPresent || v != nil
		}
	}
	for _, p := range prior.Made {
		rec.addMade(p)
	}
	rec.addDirs(prior.Dirs)
	rec.notices = prior.notices
	if st.withheld {
		rec.notices.add(notices{Withheld: path})
	}
	rec.Unknown = prior.Unknown && oursPresent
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

// restore puts back the original of every key that still holds our value, or of all
// keys if someone else took the connection out. An address and bound settings that
// were not next to each other are never put together: what the user has now stays, and
// the originals are left out.
func (t *tool) restore(doc document, rec *record) (n notices, err error) {
	marks, err := t.leftovers(doc, rec)
	if err != nil {
		return n, err
	}
	st, err := t.compare(doc, rec, marks)
	if err != nil {
		return n, err
	}
	gone := st.gone
	if st.withheld {
		n.Withheld = rec.File
	}
	removed := len(marks) > 0
	ours := func(i int, cur *value) bool {
		return rec.holds(t, i, cur) || gone && cur == nil || containsPath(marks, rec.Keys[i].Path)
	}
	url, err := doc.Get(t.baseURL)
	if err != nil {
		return n, err
	}
	if i := rec.find(t.baseURL); i >= 0 && ours(i, url) {
		switch {
		case !st.foreign:
			url = rec.Originals[i]
		case !t.keepAddress:
			url = nil
		}
	}
	address := t.address(url)

	type back struct {
		path []string
		v    value
	}
	var moved, needed []back
	for i := range rec.Keys {
		if t.reverse {
			i = len(rec.Keys) - 1 - i
		}
		k := rec.Keys[i]
		cur, err := doc.Get(k.Path)
		if err != nil {
			return n, err
		}
		if !ours(i, cur) {
			continue
		}
		removed = removed || cur != nil
		orig := rec.Originals[i]
		if st.foreign && slices.Equal(k.Path, t.baseURL) {
			if t.keepAddress {
				continue
			}
			orig = nil
		}
		if orig != nil && orig.Address != nil && *orig.Address != address {
			n.Withheld, orig = rec.File, nil
		}
		switch {
		case orig == nil:
			if cur != nil && t.isNeeded(k.Path) {
				needed = append(needed, back{k.Path, *cur})
			}
			if err = doc.Delete(k.Path); err == nil && t.reverse {
				err = pruneEmpty(doc, parents(rec.Made, k.Path))
			}
		case cur != nil:
			err = doc.Set(k.Path, *orig)
		case t.reverse:
			err = doc.Set(k.Path, *orig)
		default:
			moved = append(moved, back{k.Path, *orig})
		}
		if err != nil {
			return n, err
		}
	}
	for _, p := range marks {
		if rec.find(p) < 0 {
			if err := doc.Delete(p); err != nil {
				return n, err
			}
		}
	}
	// With our additions gone, the positions of the originals are right again if
	// they are filled from the front.
	slices.SortStableFunc(moved, func(a, b back) int { return a.v.Index - b.v.Index })
	for _, b := range moved {
		if err := doc.Set(b.path, b.v); err != nil {
			return n, err
		}
	}
	for _, b := range needed {
		if err := t.keepNeeded(doc, b.path, b.v); err != nil {
			return n, err
		}
	}
	if rec.Unknown && (removed || gone) {
		n.Lost = rec.File
	}
	return n, pruneEmpty(doc, rec.Made)
}

// state is how a file relates to our record of it.
type state struct {
	// gone: none of the keys we wrote is there, someone took the whole connection out.
	gone bool
	// foreign: the user has a credential or provider switch that was not next to the
	// original address. That address must not come back, and gone is false.
	foreign bool
	// withheld: because of that, there is an original that does not come back.
	withheld bool
}

// isBound reports whether path is the address or a setting that is bound to it.
func (t *tool) isBound(path []string) bool {
	return slices.Equal(path, t.baseURL) || slices.ContainsFunc(t.settings(Endpoint{Port: 1, Key: "x"}), func(s setting) bool {
		return s.bound && slices.Equal(s.path, path)
	})
}

// compare returns the state of doc. marks are its leftovers.
func (t *tool) compare(doc document, rec *record, marks [][]string) (st state, err error) {
	if rec == nil {
		return st, nil
	}
	var url *value // the original address
	base := rec.find(t.baseURL)
	if base >= 0 {
		url = rec.Originals[base]
	}
	for _, s := range t.settings(Endpoint{Port: 1, Key: "x"}) {
		if !s.bound {
			continue
		}
		cur, err := doc.Get(s.path)
		if err != nil {
			return st, err
		}
		if cur == nil || !s.changes(doc, cur) || containsPath(marks, s.path) {
			continue
		}
		if i := rec.find(s.path); i >= 0 {
			orig := rec.Originals[i]
			if rec.holds(t, i, cur) || orig != nil && t.same(cur, orig.Raw) && orig.Address != nil && *orig.Address == t.address(url) {
				continue
			}
		}
		st.foreign = true
	}

	// Not counting the user's own address and credentials: are all our keys absent?
	absent, replaced, originals := true, st.foreign, false
	for i, k := range rec.Keys {
		if t.isOptional(k.Path) {
			continue
		}
		cur, err := doc.Get(k.Path)
		if err != nil {
			return st, err
		}
		if i == base && url != nil && (rec.holds(t, i, cur) || containsPath(marks, k.Path)) {
			st.withheld = st.foreign
		}
		switch {
		case rec.holds(t, i, nil): // a key we took out
		case cur == nil:
			originals = originals || rec.Originals[i] != nil
		case t.isBound(k.Path) && !rec.holds(t, i, cur) && !containsPath(marks, k.Path):
			replaced = true
		default:
			absent = false
		}
	}
	st.gone = absent && !replaced
	st.withheld = st.withheld || absent && replaced && originals
	return st, nil
}

// isOptional reports whether path is a setting that is not part of the connection.
func (t *tool) isOptional(path []string) bool {
	return slices.ContainsFunc(t.settings(Endpoint{Port: 1, Key: "x"}), func(s setting) bool {
		return s.optional && slices.Equal(s.path, path)
	})
}

func (t *tool) isNeeded(path []string) bool {
	return slices.ContainsFunc(t.settings(Endpoint{Port: 1, Key: "x"}), func(s setting) bool {
		return s.needed && slices.Equal(s.path, path)
	})
}

// keepNeeded puts our value back that was deleted at path, if its container stays.
func (t *tool) keepNeeded(doc document, path []string, v value) error {
	container := path[:len(path)-1]
	left, err := doc.Get(container)
	if err != nil || left == nil {
		return err
	}
	if empty, err := doc.Empty(container); err != nil || empty {
		return err
	}
	return doc.Set(path, v)
}

// parents returns those of paths that lead to path.
func parents(paths [][]string, path []string) (some [][]string) {
	for _, p := range paths {
		if len(p) < len(path) && slices.Equal(p, path[:len(p)]) {
			some = append(some, p)
		}
	}
	return some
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

// disconnectWithoutOriginals takes out what is ours when there is no record or it
// cannot be decrypted.
func (m *Manager) disconnectWithoutOriginals(t *tool) error {
	path := t.file(m)
	h, exists := m.vault.readHeader(t.id)
	if h.File != "" {
		path = h.File
	}
	target, cur, err := open(path)
	if err != nil {
		return err
	}
	m.sweep(target)
	if !exists && !cur.exists {
		return nil
	}
	if cur.exists {
		doc, err := t.parseFile(path, cur)
		if err != nil {
			if !exists && !localKeyInText.Match(cur.data) {
				return nil // a broken file that has nothing to do with us
			}
			return err
		}
		ours, err := t.oursByHeader(doc, h)
		if err != nil {
			return fmt.Errorf("%w: %s", err, path)
		}
		if !exists {
			if len(ours) == 0 {
				return nil
			}
			if err := m.vault.saveBackup(t.id, cur.data); err != nil {
				return err
			}
		}
		if err := t.takeOut(doc, ours); err != nil {
			return fmt.Errorf("%w: %s", err, path)
		}
		if err := m.writeEdited(t, target, doc, cur); err != nil {
			return err
		}
	}
	return errors.Join(ErrOriginalsLost, m.vault.remove(t.id))
}

// takeOut deletes the keys that are ours and the containers that are empty then.
func (t *tool) takeOut(doc document, ours [][]string) error {
	if t.keepAddress {
		st, err := t.compare(doc, &record{}, ours)
		if err != nil {
			return err
		}
		if st.foreign {
			ours = slices.DeleteFunc(ours, func(p []string) bool { return slices.Equal(p, t.baseURL) })
		}
	}
	if t.reverse {
		slices.Reverse(ours)
	}
	needed := map[string]value{}
	var containers [][]string
	for _, p := range ours {
		if cur, err := doc.Get(p); err != nil {
			return err
		} else if cur != nil && t.isNeeded(p) {
			needed[pathID(p)] = *cur
		}
		if err := doc.Delete(p); err != nil {
			return err
		}
		for n := 1; n < len(p); n++ {
			if !containsPath(containers, p[:n]) {
				containers = append(containers, p[:n])
			}
		}
		if t.reverse {
			if err := pruneEmpty(doc, parents(containers, p)); err != nil {
				return err
			}
		}
	}
	for _, p := range ours {
		if v, ok := needed[pathID(p)]; ok {
			if err := t.keepNeeded(doc, p, v); err != nil {
				return err
			}
		}
	}
	return pruneEmpty(doc, containers)
}

// oursByHeader returns the keys in doc that hold our values, going by the hashes of
// a header, which may be empty.
func (t *tool) oursByHeader(doc document, h header) ([][]string, error) {
	rec := &record{header: h}
	ours, err := t.leftovers(doc, rec)
	if err != nil {
		return nil, err
	}
	for i, k := range h.Keys {
		v, err := doc.Get(k.Path)
		if err != nil {
			return nil, err
		}
		if v != nil && rec.holds(t, i, v) && !containsPath(ours, k.Path) {
			ours = append(ours, k.Path)
		}
	}
	return ours, nil
}

var (
	localURL       = regexp.MustCompile(`^http://127\.0\.0\.1:(\d{1,5})(/v1)?$`)
	localKey       = regexp.MustCompile(`^dr-[0-9a-f]{64}$`) // see secrets.EnsureLocalKey
	localKeyInText = regexp.MustCompile(`dr-[0-9a-f]{64}`)
)

// localPort returns the port of an address that we wrote, or 0.
func localPort(url string) int {
	m := localURL.FindStringSubmatch(url)
	if m == nil {
		return 0
	}
	port, _ := strconv.Atoi(m[1])
	return port
}

// leftovers returns the keys that hold a value D-Router wrote at some time, maybe
// on another port or from another data directory. Only the token proves it: it is in
// the record (which may be nil) or has the form of a local key. Next to any other
// token, a local address is the user's own gateway.
func (t *tool) leftovers(doc document, rec *record) ([][]string, error) {
	settings := t.settings(Endpoint{Port: 1, Key: "x"})
	proven := false
	for _, s := range settings {
		if !s.secret {
			continue
		}
		cur, err := doc.Get(s.path)
		if err != nil {
			return nil, err
		}
		i := rec.find(s.path)
		proven = cur != nil && (localKey.MatchString(t.text(cur)) || i >= 0 && rec.holds(t, i, cur))
	}
	if !proven {
		return nil, nil
	}
	var ours [][]string
	for _, s := range settings {
		cur, err := doc.Get(s.path)
		if err != nil {
			return nil, err
		}
		is := s.secret || s.raw != "" && t.same(cur, s.raw)
		if slices.Equal(s.path, t.baseURL) {
			is = localURL.MatchString(t.text(cur))
		}
		if s.optional && rec != nil && len(rec.Keys) > 0 && rec.find(s.path) < 0 {
			is = false // the user had it before
		}
		if is {
			ours = append(ours, s.path)
		}
	}
	return ours, nil
}

// address is the form in which addresses are compared.
func (t *tool) address(url *value) string { return strings.TrimRight(t.text(url), "/") }
