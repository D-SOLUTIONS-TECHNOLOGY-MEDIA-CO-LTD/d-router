package secrets

import (
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"
)

func TestStores(t *testing.T) {
	keyring.MockInit()
	for name, s := range map[string]Store{
		"memory":  NewMemory(),
		"keyring": NewKeyring("drouter-test"),
		"devfile": NewDevFile(filepath.Join(t.TempDir(), "dev", "keys.json")),
	} {
		t.Run(name, func(t *testing.T) {
			key := ProviderKey("contract-test")
			if _, err := s.Get(key); !errors.Is(err, ErrNotFound) {
				t.Fatalf("Get missing: %v", err)
			}
			if err := s.Delete(key); !errors.Is(err, ErrNotFound) {
				t.Fatalf("Delete missing: %v", err)
			}
			if err := s.Set(key, "v1"); err != nil {
				t.Fatal(err)
			}
			if err := s.Set(key, "v2"); err != nil {
				t.Fatal(err)
			}
			if got, err := s.Get(key); err != nil || got != "v2" {
				t.Fatalf("Get = %q, %v", got, err)
			}
			if err := s.Delete(key); err != nil {
				t.Fatal(err)
			}
			if _, err := s.Get(key); !errors.Is(err, ErrNotFound) {
				t.Fatalf("Get after delete: %v", err)
			}
		})
	}
}

func TestProviderKey(t *testing.T) {
	if got := ProviderKey("openai"); got != "provider/openai" {
		t.Fatalf("got %q", got)
	}
}

func TestEnsureLocalKeyStable(t *testing.T) {
	s := NewMemory()
	first, err := EnsureLocalKey(s)
	if err != nil {
		t.Fatal(err)
	}
	second, err := EnsureLocalKey(s)
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Fatal("local key changed between calls")
	}
	if len(first) != 67 || !strings.HasPrefix(first, "dr-") {
		t.Fatalf("bad key shape, len %d", len(first))
	}
	if _, err := hex.DecodeString(first[3:]); err != nil {
		t.Fatal(err)
	}
	other, err := EnsureLocalKey(NewMemory())
	if err != nil {
		t.Fatal(err)
	}
	if other == first {
		t.Fatal("key is not random")
	}
}

// lockedStore fails every Get with err but would accept writes.
type lockedStore struct {
	Store
	err  error
	sets int
}

func (s *lockedStore) Get(string) (string, error) { return "", s.err }

func (s *lockedStore) Set(string, string) error {
	s.sets++
	return nil
}

func TestEnsureLocalKeyKeepsStoreError(t *testing.T) {
	boom := errors.New("keychain locked")
	s := &lockedStore{err: boom}
	if _, err := EnsureLocalKey(s); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if s.sets != 0 {
		t.Fatalf("Set called %d times: the key would be rotated", s.sets)
	}
}

func TestDevFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "keys.json")
	key := ProviderKey("openai")
	t.Setenv("DROUTER_KEY_PROVIDER_OPENAI", "")

	if err := NewDevFile(path).Set(key, "from-file"); err != nil {
		t.Fatal(err)
	}
	if got, err := NewDevFile(path).Get(key); err != nil || got != "from-file" {
		t.Fatalf("after reopen: %q, %v", got, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("file mode %o", perm)
	}

	t.Setenv("DROUTER_KEY_PROVIDER_OPENAI", "from-env")
	if got, err := NewDevFile(path).Get(key); err != nil || got != "from-env" {
		t.Fatalf("env priority: %q, %v", got, err)
	}
}

func TestDevFileEnvNameSanitized(t *testing.T) {
	t.Setenv("DROUTER_KEY_PROVIDER_MY_HOST_2", "v")
	s := NewDevFile(filepath.Join(t.TempDir(), "keys.json"))
	if got, err := s.Get(ProviderKey("my-host.2")); err != nil || got != "v" {
		t.Fatalf("%q, %v", got, err)
	}
}

func TestDevFileCorrupt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "keys.json")
	if err := os.WriteFile(path, []byte("zq9-marker"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := NewDevFile(path)
	err := s.Set("a", "b")
	if err == nil {
		t.Fatal("want error")
	}
	if strings.Contains(err.Error(), "zq9") {
		t.Fatalf("error leaks content: %v", err)
	}
	if b, _ := os.ReadFile(path); string(b) != "zq9-marker" {
		t.Fatal("corrupt file was overwritten")
	}
}
