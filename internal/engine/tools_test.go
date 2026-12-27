package engine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"drouter/internal/config"
	"drouter/internal/provider"
	"drouter/internal/toolconfig"
)

// stubborn refuses to connect some tools.
type stubborn struct {
	Tools
	refuse map[string]error
	calls  []string
}

func (s *stubborn) Connect(id string, e toolconfig.Endpoint) error {
	s.calls = append(s.calls, id)
	if err := s.refuse[id]; err != nil {
		return err
	}
	return s.Tools.Connect(id, e)
}

// withTools gives the engine a real tool manager in a temporary home.
func withTools(t *testing.T, adjust ...func(*hooks)) (*fixture, *stubborn, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("CODEX_HOME", "")
	f := newFixture(t, adjust...)
	tools := &stubborn{Tools: toolconfig.New(home, f.secrets, f.dir), refuse: map[string]error{}}
	f.Engine.tools = tools
	return f, tools, home
}

const claudeBefore = `{
  "theme": "dark",
  "env": {"ANTHROPIC_BASE_URL": "https://gateway.example", "ANTHROPIC_AUTH_TOKEN": "user-token-0123"}
}
`

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte(text), 0o600)); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A new port goes into the files of connected tools only, and disconnecting still
// brings the original back.
func TestSetPortMovesTools(t *testing.T) {
	for _, running := range []bool{false, true} {
		t.Run(fmt.Sprintf("running %v", running), func(t *testing.T) {
			f, tools, home := withTools(t, realPorts)
			claude := filepath.Join(home, ".claude", "settings.json")
			codex := filepath.Join(home, ".codex", "config.toml")
			openCode := filepath.Join(home, ".config", "opencode", "opencode.json")
			const codexBefore = "# mine\nmodel = \"o\"\n"
			const openCodeBefore = "{\"model\": \"a/b\"}\n"
			write(t, claude, claudeBefore)
			write(t, codex, codexBefore)
			write(t, openCode, openCodeBefore)

			first, second := freePort(t), freePort(t)
			if _, err := f.Engine.SetPort(first); err != nil {
				t.Fatal(err)
			}
			if running {
				f.start()
			}
			for _, id := range []string{"claude-code", "codex"} {
				if err := f.ConnectTool(id); err != nil {
					t.Fatal(err)
				}
			}
			// The user goes back to a provider of their own: no longer ours.
			own := strings.Replace(read(t, codex), `model_provider = "d-router"`, `model_provider = "own"`, 1)
			write(t, codex, own)
			tools.calls = nil

			moved, err := f.Engine.SetPort(second)
			if err != nil {
				t.Fatal(err)
			}
			if len(moved) != 1 || moved[0].ID != "claude-code" || moved[0].Name != "Claude Code" || moved[0].Err != nil {
				t.Errorf("result %+v", moved)
			}
			if fmt.Sprint(tools.calls) != "[claude-code]" {
				t.Errorf("connected again: %v", tools.calls)
			}
			if text := read(t, claude); !strings.Contains(text, fmt.Sprintf("http://127.0.0.1:%d", second)) || !strings.Contains(text, f.LocalKey()) {
				t.Errorf("after the change:\n%s", text)
			}
			if read(t, codex) != own || read(t, openCode) != openCodeBefore {
				t.Error("another tool was changed")
			}
			// The same port again writes the same.
			before := read(t, claude)
			moved, err = f.Engine.SetPort(second)
			if err != nil || len(moved) != 1 || moved[0].Err != nil || read(t, claude) != before {
				t.Errorf("same port: %+v %v", moved, err)
			}
			if err := f.DisconnectTool("claude-code"); err != nil {
				t.Fatal(err)
			}
			if got := read(t, claude); got != claudeBefore {
				t.Errorf("after disconnecting:\n%s", got)
			}
		})
	}
}

// One tool that cannot be changed stops neither the port nor the other tools.
func TestSetPortWithToolFailure(t *testing.T) {
	f, tools, home := withTools(t)
	for _, id := range []string{"claude-code", "codex", "opencode"} {
		if err := f.ConnectTool(id); err != nil {
			t.Fatal(err)
		}
	}
	broken := errors.New("disk is full")
	tools.refuse["claude-code"] = broken // the first one
	moved, err := f.Engine.SetPort(23456)
	if err != nil || f.Settings().Port != 23456 {
		t.Fatalf("port %d, %v", f.Settings().Port, err)
	}
	got := map[string]error{}
	for _, m := range moved {
		got[m.ID] = m.Err
	}
	if len(got) != 3 || got["codex"] != nil || got["opencode"] != nil || !errors.Is(got["claude-code"], broken) {
		t.Errorf("results %v", got)
	}
	if !strings.Contains(read(t, filepath.Join(home, ".config", "opencode", "opencode.json")), ":23456/v1") {
		t.Error("the tool after the failed one was not changed")
	}
}

// A tool that did not get the port is tried again when the same port is set.
func TestSetPortAgain(t *testing.T) {
	for _, running := range []bool{false, true} {
		t.Run(fmt.Sprintf("running %v", running), func(t *testing.T) {
			f, tools, home := withTools(t, realPorts)
			if _, err := f.Engine.SetPort(freePort(t)); err != nil {
				t.Fatal(err)
			}
			if running {
				f.start()
			}
			if err := f.ConnectTool("codex"); err != nil {
				t.Fatal(err)
			}
			codex := filepath.Join(home, ".codex", "config.toml")
			before := read(t, codex)
			broken := errors.New("disk is full")
			tools.refuse["codex"] = broken
			port := freePort(t)
			for i := range 2 {
				moved, err := f.Engine.SetPort(port)
				if err != nil || len(moved) != 1 || !errors.Is(moved[0].Err, broken) {
					t.Errorf("try %d: %+v %v", i+1, moved, err)
				}
			}
			if read(t, codex) != before {
				t.Error("the file was changed")
			}
			delete(tools.refuse, "codex")
			moved, err := f.Engine.SetPort(port)
			if err != nil || len(moved) != 1 || moved[0].Err != nil {
				t.Errorf("repaired: %+v %v", moved, err)
			}
			if !strings.Contains(read(t, codex), fmt.Sprintf(":%d/v1", port)) {
				t.Error("the tool has the old port")
			}
		})
	}
	f := newFixture(t)
	f.Close()
	if f.SetPort(f.Settings().Port) == nil {
		t.Error("a closed engine accepts a port")
	}
}

// If the port cannot be used, no tool is touched.
func TestBusyPortLeavesTools(t *testing.T) {
	f, tools, _ := withTools(t, realPorts)
	if _, err := f.Engine.SetPort(freePort(t)); err != nil {
		t.Fatal(err)
	}
	f.start()
	if err := f.ConnectTool("codex"); err != nil {
		t.Fatal(err)
	}
	tools.calls = nil
	taken, err := listen(0)
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	if _, err := f.Engine.SetPort(portOf(taken)); !errors.Is(err, ErrPortBusy) || tools.calls != nil {
		t.Errorf("error %v, calls %v", err, tools.calls)
	}
}

func TestToolsWithoutManager(t *testing.T) {
	f := newFixture(t)
	if f.ConnectTool("codex") == nil || f.DisconnectTool("codex") == nil {
		t.Error("no error")
	}
	if moved, err := f.Engine.SetPort(23456); err != nil || moved != nil {
		t.Errorf("%v %v", moved, err)
	}
}

func TestModels(t *testing.T) {
	f := newFixture(t)
	f.add("up", serve(t, modelList(`{"data":[{"id":"b/x"},{"id":"a"}]}`)))
	if got, err := f.Models(t.Context(), "up"); err != nil || fmt.Sprint(got) != "[a b/x]" {
		t.Errorf("%v %v", got, err)
	}
	if _, err := f.Models(t.Context(), "other"); err == nil {
		t.Error("models of an unknown provider")
	}
	if err := f.secrets.Set("provider/up", "wrong"); err != nil {
		t.Fatal(err)
	}
	_, err := f.Models(t.Context(), "up")
	wantErr(t, err, provider.ErrBadKey)
	if err := f.secrets.Delete("provider/up"); err != nil {
		t.Fatal(err)
	}
	_, err = f.Models(t.Context(), "up")
	wantErr(t, err, provider.ErrBadKey)
}

func TestOneWriter(t *testing.T) {
	f := newFixture(t)
	f.route()
	_, err := Open(Options{DataDir: f.dir, Secrets: f.secrets})
	wantErr(t, err, ErrInUse)
	if _, err := Read(f.dir); err != nil { // reading goes on
		t.Error(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	f.open() // free again
	f.Close()
	// Also after an Open that failed.
	f.secrets.fault(errors.New("locked"), nil)
	if _, err := Open(Options{DataDir: f.dir, Secrets: f.secrets}); err == nil || errors.Is(err, ErrInUse) {
		t.Errorf("error %v", err)
	}
	f.secrets.fault(nil, nil)
	f.open()
}

func TestRead(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "none")
	v, err := Read(missing)
	if err != nil || v.Settings.Port != config.Default().Port {
		t.Errorf("%+v %v", v, err)
	}
	if _, err := os.Stat(missing); err == nil {
		t.Error("reading made the directory")
	}

	f := newFixture(t)
	f.add("up", upstream(t, answer))
	f.route("up/m")
	f.start()
	f.send(f.request(chatRequest))
	f.stop()
	v, err = Read(f.dir)
	if err != nil || len(v.Settings.Main) != 1 || v.Today != (Totals{Requests: 1, Tokens: 7}) {
		t.Errorf("%+v %v", v, err)
	}
}

// Read leaves the file mode alone, and a database that is still empty is like none.
func TestReadChangesNothing(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, databaseName)
	write(t, path, "")
	if v, err := Read(dir); err != nil || v.Settings.Port != config.Default().Port {
		t.Errorf("%+v %v", v, err)
	}
	if b := read(t, path); b != "" {
		t.Errorf("%d bytes were written", len(b))
	}
	if runtime.GOOS == "windows" {
		return
	}
	if err := os.Chmod(path, 0o640); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(dir); err != nil {
		t.Error(err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o640 {
		t.Errorf("mode %v, %v", info.Mode(), err)
	}
}
