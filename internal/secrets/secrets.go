// Package secrets stores API keys and the local access key.
package secrets

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/zalando/go-keyring"
)

// ErrNotFound is returned when no secret exists under a name.
var ErrNotFound = errors.New("secret not found")

// Store holds named secrets.
type Store interface {
	Get(name string) (string, error)
	Set(name, value string) error
	Delete(name string) error
}

// LocalKey is the name of the key that tools use to call the local server.
const LocalKey = "local-key"

// ProviderKey is the name of the API key of provider id.
func ProviderKey(id string) string { return "provider/" + id }

var localKeyMu sync.Mutex

// EnsureLocalKey returns the local key, creating it on first use.
func EnsureLocalKey(s Store) (string, error) {
	localKeyMu.Lock()
	defer localKeyMu.Unlock()

	key, err := s.Get(LocalKey)
	// Only a missing key is replaced: a locked keychain must not rotate it.
	if !errors.Is(err, ErrNotFound) {
		return key, err
	}
	b := make([]byte, 32)
	rand.Read(b) // never fails
	key = "dr-" + hex.EncodeToString(b)
	if err := s.Set(LocalKey, key); err != nil {
		return "", err
	}
	return key, nil
}

type keyringStore struct{ service string }

// NewKeyring stores secrets in the operating system keychain.
func NewKeyring(service string) Store { return keyringStore{service} }

func (k keyringStore) Get(name string) (string, error) {
	v, err := keyring.Get(k.service, name)
	return v, keyringErr(err)
}

func (k keyringStore) Set(name, value string) error {
	return keyringErr(keyring.Set(k.service, name, value))
}

func (k keyringStore) Delete(name string) error {
	return keyringErr(keyring.Delete(k.service, name))
}

func keyringErr(err error) error {
	if errors.Is(err, keyring.ErrNotFound) {
		return ErrNotFound
	}
	return err
}

type memoryStore struct {
	mu sync.Mutex
	m  map[string]string
}

// NewMemory keeps secrets in memory only.
func NewMemory() Store { return &memoryStore{m: map[string]string{}} }

func (s *memoryStore) Get(name string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.m[name]
	if !ok {
		return "", ErrNotFound
	}
	return v, nil
}

func (s *memoryStore) Set(name, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[name] = value
	return nil
}

func (s *memoryStore) Delete(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.m[name]; !ok {
		return ErrNotFound
	}
	delete(s.m, name)
	return nil
}

type devFileStore struct {
	mu   sync.Mutex
	path string
}

// NewDevFile is for development and CI only. Get prefers the environment
// ("provider/openai" is DROUTER_KEY_PROVIDER_OPENAI); otherwise secrets live
// UNENCRYPTED in a JSON file with mode 0600.
func NewDevFile(path string) Store { return &devFileStore{path: path} }

func envName(name string) string {
	return "DROUTER_KEY_" + strings.Map(func(r rune) rune {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			return r
		}
		return '_'
	}, strings.ToUpper(name))
}

func (s *devFileStore) Get(name string) (string, error) {
	if v := os.Getenv(envName(name)); v != "" {
		return v, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.read()
	if err != nil {
		return "", err
	}
	v, ok := m[name]
	if !ok {
		return "", ErrNotFound
	}
	return v, nil
}

func (s *devFileStore) Set(name, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.read()
	if err != nil {
		return err
	}
	m[name] = value
	return s.write(m)
}

func (s *devFileStore) Delete(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.read()
	if err != nil {
		return err
	}
	if _, ok := m[name]; !ok {
		return ErrNotFound
	}
	delete(m, name)
	return s.write(m)
}

func (s *devFileStore) read() (map[string]string, error) {
	m := map[string]string{}
	b, err := os.ReadFile(s.path)
	if errors.Is(err, fs.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return nil, err
	}
	// The decoder's error can quote file content, so it is not wrapped.
	if json.Unmarshal(b, &m) != nil || m == nil {
		return nil, fmt.Errorf("secrets file %s is not a JSON object of strings", s.path)
	}
	return m, nil
}

// write replaces the file atomically so a crash cannot truncate it.
func (s *devFileStore) write(m map[string]string) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".secrets-*") // created with mode 0600
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // no-op after a successful rename
	_, err = f.Write(b)
	if err := errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), s.path)
}
