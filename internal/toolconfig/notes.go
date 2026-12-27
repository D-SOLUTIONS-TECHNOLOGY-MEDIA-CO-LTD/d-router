package toolconfig

// Note is something in a tool's file that the user should know about.
type Note string

const (
	// NoteProfile: Codex does not start while its file has `profile` at the top. We
	// only set that aside if the profile chooses a model.
	NoteProfile Note = "profile"
	// NoteAddressLeft: the tool is not connected, but our address stays in its file
	// next to something the user added there.
	NoteAddressLeft Note = "address left"
)

// Notes looks at the file of a tool. If that cannot be read there are none; Preview
// gives the reason.
func (m *Manager) Notes(id string) []Note {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, err := m.tool(id)
	if err != nil || !t.keepAddress { // Codex only
		return nil
	}
	path := t.file(m)
	_, cur, err := open(path)
	if err != nil {
		return nil
	}
	doc, err := t.parseUsable(path, cur)
	if err != nil {
		return nil
	}
	var notes []Note
	if v, err := doc.Get([]string{"profile"}); err == nil && v != nil {
		notes = append(notes, NoteProfile)
	}
	h, _ := m.vault.readHeader(t.id)
	connected, _ := t.inspect(path, h)
	if v, err := doc.Get(t.baseURL); err == nil && !connected && localURL.MatchString(t.text(v)) {
		notes = append(notes, NoteAddressLeft)
	}
	return notes
}
