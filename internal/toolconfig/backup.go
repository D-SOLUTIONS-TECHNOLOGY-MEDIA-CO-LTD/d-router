package toolconfig

import (
	"bytes"
	"cmp"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"drouter/internal/secrets"
)

const (
	keyName     = "toolconfig-key" // the AES key in the secrets store
	backupsKept = 3
)

// header is the part of a record that is not encrypted, so that Status works
// without the keychain. It has no user values, only salted hashes of what we wrote.
type header struct {
	File string     `json:"file"`
	Salt []byte     `json:"salt"`
	Keys []keyState `json:"keys"`
}

// keyState is a key we changed. Written has the hashes of the values that count as
// ours: the one we write, and the one that was there if it was ours already.
type keyState struct {
	Path    []string `json:"path"`
	Written []string `json:"written"`
}

func (k keyState) hash(t *tool, salt []byte, v *value) string {
	text := ""
	if v != nil {
		text = "=" + t.canon(v.Raw)
	}
	h := sha256.New()
	h.Write(salt)
	fmt.Fprintf(h, "%s\x00%s", pathID(k.Path), text)
	return hex.EncodeToString(h.Sum(nil))
}

// holds reports whether v is a value we wrote for key i.
func (h header) holds(t *tool, i int, v *value) bool {
	k := h.Keys[i]
	return slices.Contains(k.Written, k.hash(t, h.Salt, v))
}

// record is what is needed to undo Connect.
type record struct {
	header    `json:"-"`
	Originals []*value // for each of Keys, nil if it was not set
	Made      [][]string
	MadeFile  bool
	Dirs      []string // directories we made, the innermost first
	Sums      []string // of the whole file, as we wrote it
	// Snapshot is the whole file before we changed it, empty if there was none. It
	// is nil once the user has edited the file.
	Snapshot *[]byte
	// Unknown is set if the file already held a connection that we had no record of.
	// The originals of those keys are nil then, but there may have been some.
	Unknown bool
	notices
}

// notices is what Disconnect has to tell the user when it is done: the file concerned,
// or nothing.
type notices struct {
	Withheld string // ErrCredentialsWithheld
	Lost     string // ErrOriginalsLost
}

func (n *notices) add(more notices) {
	n.Withheld = cmp.Or(n.Withheld, more.Withheld)
	n.Lost = cmp.Or(n.Lost, more.Lost)
}

func (n notices) err() error {
	var errs []error
	if n.Withheld != "" {
		errs = append(errs, fmt.Errorf("%w: %s", ErrCredentialsWithheld, n.Withheld))
	}
	if n.Lost != "" {
		errs = append(errs, fmt.Errorf("%w: %s", ErrOriginalsLost, n.Lost))
	}
	return errors.Join(errs...)
}

func (r *record) add(k keyState, orig *value) {
	r.Keys = append(r.Keys, k)
	r.Originals = append(r.Originals, orig)
}

func (r *record) addMade(path []string) {
	if !containsPath(r.Made, path) {
		r.Made = append(r.Made, path)
	}
}

func (r *record) addDirs(dirs []string) {
	for _, d := range dirs {
		if !slices.Contains(r.Dirs, d) {
			r.Dirs = append(r.Dirs, d)
		}
	}
	slices.SortStableFunc(r.Dirs, func(a, b string) int { return len(b) - len(a) })
}

func (r *record) find(path []string) int {
	if r == nil {
		return -1
	}
	return slices.IndexFunc(r.Keys, func(k keyState) bool { return slices.Equal(k.Path, path) })
}

// wrote reports whether c is byte for byte what we wrote.
func (r *record) wrote(c content) bool {
	return r != nil && c.exists && slices.Contains(r.Sums, sum(c.data))
}

func (r *record) isSnapshot(c content) bool {
	return r.Snapshot != nil && c.exists == !r.MadeFile && string(c.data) == string(*r.Snapshot)
}

// gone reports whether none of the keys we wrote is in doc: someone took the whole
// connection out.
func (r *record) gone(t *tool, doc document) (bool, error) {
	if r == nil {
		return false, nil
	}
	for i, k := range r.Keys {
		if r.holds(t, i, nil) {
			continue // a key we took out
		}
		if v, err := doc.Get(k.Path); err != nil || v != nil {
			return false, err
		}
	}
	return true, nil
}

func pathID(path []string) string { return strings.Join(path, "\x1f") }

func containsPath(paths [][]string, path []string) bool {
	return slices.ContainsFunc(paths, func(p []string) bool { return slices.Equal(p, path) })
}

func sum(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

func newSalt() []byte {
	b := make([]byte, 16)
	rand.Read(b) // never fails
	return b
}

// vault keeps records and backups, encrypted with a key from the secrets store.
type vault struct {
	dir     string
	secrets secrets.Store
}

// key returns the AES key. With create, a missing or unusable one is replaced.
// ErrOriginalsLost is only returned if the store says that there is none: a locked
// keychain is a different error.
func (v *vault) key(create bool) ([]byte, error) {
	text, err := v.secrets.Get(keyName)
	if err != nil && !errors.Is(err, secrets.ErrNotFound) {
		return nil, fmt.Errorf("read the backup key: %w", err)
	}
	if err == nil {
		if key, err := base64.StdEncoding.DecodeString(text); err == nil && len(key) == 32 {
			return key, nil
		}
	}
	if !create {
		return nil, ErrOriginalsLost
	}
	key := make([]byte, 32)
	rand.Read(key) // never fails
	text = base64.StdEncoding.EncodeToString(key)
	if err := v.secrets.Set(keyName, text); err != nil {
		return nil, fmt.Errorf("save the backup key: %w", err)
	}
	// Nothing may depend on a key that was not really stored.
	if got, err := v.secrets.Get(keyName); err != nil || got != text {
		return nil, errors.New("the backup key could not be saved")
	}
	return key, nil
}

func gcm(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func aad(id, purpose string, extra []byte) []byte {
	return append([]byte("drouter/toolconfig/1\x00"+id+"\x00"+purpose+"\x00"), extra...)
}

func (v *vault) seal(id, purpose string, plain, extra []byte) ([]byte, error) {
	key, err := v.key(true)
	if err != nil {
		return nil, err
	}
	a, err := gcm(key)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, a.NonceSize())
	rand.Read(nonce) // never fails
	return a.Seal(nonce, nonce, plain, aad(id, purpose, extra)), nil
}

func (v *vault) unseal(id, purpose string, data, extra []byte) ([]byte, error) {
	key, err := v.key(false)
	if err != nil {
		return nil, err
	}
	a, err := gcm(key)
	if err != nil {
		return nil, err
	}
	if len(data) < a.NonceSize() {
		return nil, ErrOriginalsLost
	}
	plain, err := a.Open(nil, data[:a.NonceSize()], data[a.NonceSize():], aad(id, purpose, extra))
	if err != nil {
		return nil, ErrOriginalsLost
	}
	return plain, nil
}

func (v *vault) recordPath(id string) string { return filepath.Join(v.dir, id+".record") }

// sealed is the format of a record file. Header is authenticated with Data.
type sealed struct{ Header, Data []byte }

// readHeader returns the header of a record. exists is true for a broken record too.
// The header is not authenticated.
func (v *vault) readHeader(id string) (h header, exists bool) {
	b, err := os.ReadFile(v.recordPath(id))
	if err != nil {
		return h, !errors.Is(err, fs.ErrNotExist)
	}
	var s sealed
	if json.Unmarshal(b, &s) != nil || json.Unmarshal(s.Header, &h) != nil {
		return header{}, true
	}
	return h, true
}

// load returns the record of a tool, or nil if there is none.
func (v *vault) load(id string) (*record, error) {
	b, err := os.ReadFile(v.recordPath(id))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var s sealed
	if json.Unmarshal(b, &s) != nil {
		return nil, ErrOriginalsLost
	}
	plain, err := v.unseal(id, "record", s.Data, s.Header)
	if err != nil {
		return nil, err
	}
	r := &record{}
	if json.Unmarshal(plain, r) != nil || json.Unmarshal(s.Header, &r.header) != nil || len(r.Originals) != len(r.Keys) {
		return nil, ErrOriginalsLost
	}
	return r, nil
}

// save stores a record. undo puts the previous one back.
func (v *vault) save(id string, r *record) (undo func() error, err error) {
	path := v.recordPath(id)
	old, err := readContent(path)
	if err != nil {
		return nil, err
	}
	head, err := json.Marshal(r.header)
	if err != nil {
		return nil, err
	}
	plain, err := json.Marshal(r)
	if err != nil {
		return nil, err
	}
	data, err := v.seal(id, "record", plain, head)
	if err != nil {
		return nil, err
	}
	b, err := json.Marshal(sealed{head, data})
	if err != nil {
		return nil, err
	}
	if err := replaceFile(path, b, nil, nil); err != nil {
		return nil, err
	}
	return func() error {
		if old.exists {
			return replaceFile(path, old.data, nil, nil)
		}
		return v.remove(id)
	}, nil
}

func (v *vault) remove(id string) error {
	err := os.Remove(v.recordPath(id))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	syncDir(v.dir)
	return err
}

// backups lists the backup files of a tool, the oldest first.
func (v *vault) backups(id string) ([]string, error) {
	entries, err := os.ReadDir(v.dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if backupNumber(id, e.Name()) > 0 {
			names = append(names, e.Name())
		}
	}
	slices.SortFunc(names, func(a, b string) int { return backupNumber(id, a) - backupNumber(id, b) })
	return names, nil
}

func backupNumber(id, name string) int {
	name, ok := strings.CutPrefix(name, id+".")
	digits, ok2 := strings.CutSuffix(name, ".backup")
	n, err := strconv.Atoi(digits)
	if !ok || !ok2 || err != nil {
		return 0
	}
	return n
}

// saveBackup keeps an encrypted copy of a whole file, and the newest few of them. A
// copy that is equal to the newest one is not stored again.
func (v *vault) saveBackup(id string, data []byte) error {
	names, err := v.backups(id)
	if err != nil {
		return err
	}
	n := 1
	if len(names) > 0 {
		newest := names[len(names)-1]
		if old, err := v.readBackup(id, newest); err == nil && bytes.Equal(old, data) {
			return nil
		}
		n = backupNumber(id, newest) + 1
	}
	b, err := v.seal(id, "backup", data, nil)
	if err != nil {
		return err
	}
	name := fmt.Sprintf("%s.%06d.backup", id, n)
	if err := replaceFile(filepath.Join(v.dir, name), b, nil, nil); err != nil {
		return err
	}
	names = append(names, name)
	for _, old := range names[:max(0, len(names)-backupsKept)] {
		if err := os.Remove(filepath.Join(v.dir, old)); err != nil {
			return err
		}
	}
	return nil
}

func (v *vault) readBackup(id, name string) ([]byte, error) {
	b, err := os.ReadFile(filepath.Join(v.dir, name))
	if err != nil {
		return nil, err
	}
	return v.unseal(id, "backup", b, nil)
}
