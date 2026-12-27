package main

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"drouter/internal/config"
	"drouter/internal/engine"
)

const (
	goodKey = "sk-good-0123456789abcdef"
	badKey  = "sk-bad-0123456789abcdef"
)

// TestMain lets the test binary be the real program in a process of its own.
func TestMain(m *testing.M) {
	if os.Getenv("DROUTER_TEST_RUN_MAIN") == "1" {
		main()
		return
	}
	os.Exit(m.Run())
}

// cli runs commands with a temporary home and data directory.
type cli struct {
	*testing.T
	home, data string
	upstream   string // address of a provider that accepts goodKey
}

func newCLI(t *testing.T) *cli {
	t.Helper()
	root := t.TempDir()
	c := &cli{T: t, home: filepath.Join(root, "home"), data: filepath.Join(root, "data")}
	if err := os.Mkdir(c.home, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string]string{
		"HOME": c.home, "USERPROFILE": c.home, "AppData": filepath.Join(c.home, "AppData"),
		"XDG_CONFIG_HOME": filepath.Join(c.home, ".config"), "CODEX_HOME": "", "PATH": "",
	} {
		t.Setenv(name, value)
	}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+goodKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		io.WriteString(w, `{"data":[{"id":"big"},{"id":"small"}]}`)
	}))
	t.Cleanup(s.Close)
	c.upstream = s.URL
	return c
}

func (c *cli) args(args []string) []string {
	return append([]string{"--data-dir", c.data, "--secrets", "dev"}, args...)
}

type result struct {
	code     int
	out, err string
}

func (c *cli) run(stdin string, args ...string) result {
	c.Helper()
	return c.runWith(c.Context(), stdin, args...)
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func (c *cli) runWith(ctx context.Context, stdin string, args ...string) result {
	var out bytes.Buffer
	var errs lockedBuffer // the log of the engine writes to it as well
	code := run(ctx, c.args(args), strings.NewReader(stdin), &out, &errs)
	return result{code, out.String(), errs.String()}
}

// ok runs a command that has to succeed and returns what it prints.
func (c *cli) ok(args ...string) string {
	c.Helper()
	r := c.run("", args...)
	if r.code != 0 {
		c.Fatalf("%v: exit %d\n%s%s", args, r.code, r.out, r.err)
	}
	return r.out
}

func (c *cli) fails(code int, r result, want ...string) {
	c.Helper()
	if r.code != code {
		c.Errorf("exit %d, want %d\n%s%s", r.code, code, r.out, r.err)
	}
	c.contains(r.err, want...)
}

func (c *cli) contains(text string, want ...string) {
	c.Helper()
	for _, w := range want {
		if !strings.Contains(text, w) {
			c.Errorf("%q is not in:\n%s", w, text)
		}
	}
}

func (c *cli) setUp() {
	c.Helper()
	if r := c.run(goodKey, "provider", "add", "local", "--base-url", c.upstream); r.code != 0 {
		c.Fatal(r)
	}
	c.ok("route", "set", "main", "local/big")
}

func (c *cli) write(rel, text string) string {
	c.Helper()
	path := filepath.Join(c.home, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		c.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		c.Fatal(err)
	}
	return path
}

func (c *cli) read(path string) string {
	c.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		c.Fatal(err)
	}
	return string(b)
}

// absent fails if text is in a file below the data directory.
func (c *cli) absent(text string) {
	c.Helper()
	filepath.WalkDir(c.data, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.Contains(c.read(path), text) {
			c.Errorf("%q is in %s", text, d.Name())
		}
		return nil
	})
}

func TestKeyOnCommandLine(t *testing.T) {
	c := newCLI(t)
	for _, args := range [][]string{
		{"provider", "add", "openai", goodKey},
		{"provider", "add", goodKey},
		{"provider", "add", goodKey, "--base-url", c.upstream},
		{"provider", "add", "0123456789abcdef0123456789abcdef", "--base-url", c.upstream},
		{"provider", "add", "openai", "--key", goodKey},
		{"provider", "add", "openai", "--key=" + goodKey},
		{"provider", "add", "openai", "--" + goodKey},
		{"provider", "remove", goodKey},
		{"provider", goodKey},
		{"models", goodKey},
		{"route", "set", "main", goodKey},
		{"route", "set", "main", goodKey + "/x"},
		{"route", "set", "main", "mine/" + goodKey},
		{"route", "set", "main", "mine/ " + goodKey},
		{"route", "set", "main", "mine/x", "mine/openai/" + goodKey},
		{"route", "set", "fast", "mine/AIzaSy" + "0123456789abcdef0123456789"},
		{"route", "set", "main", "mine/gsk_0123456789abcdef"},
		{"route", "set", "main", "mine/dr-" + strings.Repeat("0123456789abcdef", 4)},
		{"route", "set", goodKey},
		{"tool", "connect", goodKey},
		{"tool", "preview", goodKey},
		{"tool", "disconnect", goodKey},
		{"port", goodKey},
		{"status", goodKey},
		{goodKey},
		{"--secrets", goodKey, "status"},
	} {
		r := c.run(goodKey, args...)
		c.fails(2, r)
		if strings.Contains(r.out+r.err, goodKey) || strings.Contains(r.err, "0123456789abcdef") {
			t.Errorf("%v repeats the key:\n%s%s", args, r.out, r.err)
		}
	}
	if _, err := os.Stat(c.data); err == nil {
		t.Error("a wrong command line made the data directory")
	}
}

// Names that begin like a key, or have many letters and digits, are still models.
func TestModelNamesAreNotKeys(t *testing.T) {
	for _, name := range []string{
		"gpt-5.1-codex-max", "claude-opus-4-5-20251101", "gemini-3-pro-preview", "models/gemini-2.5-flash", "deepseek-chat",
		"openai/gpt-oss-120b:free", "x-ai/grok-4", "xai-grok-4-fast-reasoning", "skt/ax-4.0", "skywork/skywork-r1v",
		"rl-research/dr-tulu-8b", "dr-tulu-8b", "hf_mirror/some-model", "hf:zai-org/GLM-4.6", "accounts/fireworks/models/kimi-k2",
		"ft:gpt-4o-mini-2024-07-18:my-org::7p4lURel", "0123456789abcdef0123456789abcdef", "task-sk-1", "AIza", "llama3.3:70b-instruct-q4_K_M",
	} {
		if keyInModel.MatchString(name) {
			t.Errorf("%s is refused", name)
		}
	}
}

func TestUsage(t *testing.T) {
	c := newCLI(t)
	for _, args := range [][]string{{}, {"help"}, {"--help"}, {"tool", "-h"}} {
		if r := c.run("", args...); r.code != 0 || r.out != usage || r.err != "" {
			t.Errorf("%v: %+v", args, r)
		}
	}
	for _, args := range [][]string{
		{"tool"}, {"port"}, {"port", "x"}, {"route", "set"}, {"route", "set", "main"}, {"route", "set", "main", "x"},
		{"provider", "add", "unknown"}, {"provider", "add", "openai", "--base-url", c.upstream},
		{"status", "--base-url", c.upstream}, {"--data-dir"},
	} {
		c.fails(2, c.run("", args...), "drouter help")
	}
}

func TestProvider(t *testing.T) {
	c := newCLI(t)
	c.contains(c.ok("provider", "list"), "No provider is set up yet")

	add := []string{"provider", "add", "local", "--base-url", c.upstream}
	r := c.run(badKey+"\n", add...)
	c.fails(1, r, "API key was rejected", "Nothing was saved")
	if strings.Contains(r.err, badKey) {
		t.Error("the message has the key")
	}
	c.absent(badKey)
	c.contains(c.ok("provider", "list"), "No provider is set up yet")

	r = c.run(" \t"+goodKey+"\r\n\n", add...)
	if r.code != 0 {
		t.Fatal(r)
	}
	c.contains(r.err, "UNENCRYPTED")
	c.contains(r.out, "local is set up", "--secrets dev models local")
	if strings.Contains(r.out+r.err, goodKey) {
		t.Error("the output has the key")
	}
	c.contains(c.ok("provider", "list"), "local", c.upstream)
	if out := c.ok("models", "local"); out != "local/big\nlocal/small\n" {
		t.Errorf("models %q", out)
	}
	c.fails(1, c.run("", "models", "other"), "not set up")
	c.fails(1, c.run("", "route", "set", "main", "other/x"), "unknown provider")

	c.contains(c.ok("route", "set", "main", "local/big", "local/small"), "1. local/big  2. local/small", "same as main")
	c.contains(c.ok("route", "set", "fast", "local/small"), "1. local/big", "1. local/small")
	c.contains(c.ok("route", "set", "fast"), "same as main")
	c.contains(c.ok("status"), "not running", "local/big", "none connected", c.data)
	c.contains(c.ok("provider", "remove", "local"), "was removed", "No main model")
	c.fails(1, c.run("", "provider", "remove", "local"), "not set up")

	c.fails(1, c.run("", "provider", "add", "openai"), "API key was rejected", "it is empty")
	c.fails(1, c.run("x", "provider", "add", "far", "--base-url", "http://example.com"), "https")
}

func TestToolCommands(t *testing.T) {
	c := newCLI(t)
	const before = "# mine\nmodel = \"o\"\nreview_model = \"r\"\n"
	path := c.write(".codex/config.toml", before)
	c.contains(c.ok("tool", "list"), "claude-code", "Codex CLI", "not connected", path)
	r := c.run("", "tool", "preview", "codex")
	c.contains(r.out, "model = main (now o)", "Set aside", "review_model (now r)", "Nothing was changed")
	if _, err := os.Stat(filepath.Join(c.data, "drouter.db")); err == nil || c.read(path) != before {
		t.Error("preview has written something")
	}

	c.setUp()
	out := c.ok("tool", "connect", "codex")
	c.contains(out, "model = main (now o)", "review_model (now r)", "is connected", "Restart Codex CLI", "metadata",
		"billed", "Next: drouter --data-dir "+c.data+" --secrets dev serve")
	file := c.read(path)
	for _, line := range strings.Split(file, "\n") {
		if key, ok := strings.CutPrefix(line, "experimental_bearer_token = "); ok && strings.Contains(out, strings.Trim(key, `"`)) {
			t.Error("the local key is in the output")
		}
	}
	c.contains(c.ok("tool", "list"), "connected")
	c.contains(c.ok("status"), "Codex CLI")

	c.contains(c.ok("port", "23456"), "port 23456", "Codex CLI has the new port")
	c.contains(c.read(path), "http://127.0.0.1:23456/v1")
	c.fails(1, c.run("", "port", "80"), "outside")

	c.contains(c.ok("tool", "disconnect", "codex"), "is disconnected", "Restart")
	if got := c.read(path); got != before {
		t.Errorf("after disconnecting:\n%s", got)
	}
	c.contains(c.ok("tool", "disconnect", "codex"), "was not connected")

	c.contains(c.ok("tool", "connect", "claude-code"), "Anthropic does not support")
}

// Each problem and each notice is told in plain words.
func TestToolMessages(t *testing.T) {
	t.Run("ignored file", func(t *testing.T) {
		c := newCLI(t)
		c.write(".claude/settings.json", "{\n// note\n}")
		for _, command := range []string{"preview", "connect"} {
			c.fails(1, c.run("", "tool", command, "claude-code"), "comments", "settings.json", "Nothing was changed")
		}
	})
	t.Run("not editable", func(t *testing.T) {
		c := newCLI(t)
		c.write(".codex/config.toml", "model_providers = {}\n")
		c.fails(1, c.run("", "tool", "connect", "codex"), "form that D-Router does not change", "[sections]")
	})
	t.Run("broken file", func(t *testing.T) {
		c := newCLI(t)
		c.write(".codex/config.toml", "= {")
		c.fails(1, c.run("", "tool", "connect", "codex"), "has a mistake")
	})
	t.Run("profile", func(t *testing.T) {
		c := newCLI(t)
		c.write(".codex/config.toml", "profile = \"p\"\n[profiles.p]\nsandbox_mode = \"read-only\"\n")
		c.contains(c.ok("tool", "connect", "codex"), "do not start with it", "--profile NAME")
	})
	t.Run("originals lost", func(t *testing.T) {
		c := newCLI(t)
		c.write(".codex/config.toml", "model = \"o\"\n")
		c.ok("tool", "connect", "codex")
		if err := os.RemoveAll(filepath.Join(c.data, "toolconfig")); err != nil {
			t.Fatal(err)
		}
		c.contains(c.ok("tool", "disconnect", "codex"), "is disconnected", "previous ones are not known")
	})
	t.Run("originals lost on connect", func(t *testing.T) {
		c := newCLI(t)
		c.write(".codex/config.toml", "model = \"o\"\n")
		c.ok("tool", "connect", "codex")
		// Everything but the keys is still there.
		if err := os.Remove(filepath.Join(c.data, "dev-secrets.json")); err != nil {
			t.Fatal(err)
		}
		c.fails(1, c.run("", "tool", "connect", "codex"), "Disconnect it first", "tool disconnect codex")
	})
	t.Run("credentials withheld and address left", func(t *testing.T) {
		c := newCLI(t)
		path := c.write(".codex/config.toml", "[model_providers.d-router]\nbase_url = \"https://old.example/v1\"\nname = \"x\"\n")
		c.ok("tool", "connect", "codex")
		c.write(".codex/config.toml", c.read(path)+"env_key = \"MINE\"\n")
		c.contains(c.ok("tool", "disconnect", "codex"), "must not go to another address", "address of D-Router is still in", path)
	})
}

func freePort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	return port
}

// start runs serve in a process of its own and waits until it answers.
func (c *cli) start() (*exec.Cmd, *bufio.Reader) {
	c.Helper()
	cmd := exec.Command(os.Args[0], c.args([]string{"serve"})...)
	cmd.Env = append(os.Environ(), "DROUTER_TEST_RUN_MAIN=1")
	out, err := cmd.StdoutPipe()
	if err != nil {
		c.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		c.Fatal(err)
	}
	c.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	lines := bufio.NewReader(out)
	line, err := lines.ReadString('\n')
	if err != nil || !strings.HasPrefix(line, "D-Router is running at http://127.0.0.1:") {
		c.Fatalf("serve printed %q, %v", line, err)
	}
	return cmd, lines
}

func TestServe(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no signals to other processes")
	}
	c := newCLI(t)
	c.setUp()
	c.ok("port", freePort(t))
	c.ok("tool", "connect", "codex")
	for _, sig := range []os.Signal{os.Interrupt, syscall.SIGTERM} {
		cmd, out := c.start()

		// Reading works beside it, writing does not.
		c.contains(c.ok("status"), "running at http://127.0.0.1:")
		c.contains(c.ok("tool", "list"), "connected")
		c.contains(c.ok("tool", "preview", "opencode"), "d-router/main")
		c.contains(c.ok("provider", "list"), "local")
		for _, args := range [][]string{
			{"serve"}, {"port", "23456"}, {"models", "local"}, {"provider", "remove", "local"},
			{"route", "set", "main", "local/small"}, {"tool", "connect", "opencode"}, {"tool", "disconnect", "codex"},
		} {
			c.fails(1, c.run("", args...), "already running with this data directory", "Ctrl+C")
		}

		if err := cmd.Process.Signal(sig); err != nil {
			t.Fatal(err)
		}
		rest, _ := io.ReadAll(out)
		if err := cmd.Wait(); err != nil {
			t.Errorf("%v: %v", sig, err)
		}
		c.contains(string(rest), "Codex CLI still points to D-Router", "tool disconnect codex")
	}

	// A process that dies does not keep the lock.
	cmd, _ := c.start()
	cmd.Process.Kill()
	cmd.Wait()
	c.contains(c.ok("status"), "not running")
	c.ok("tool", "disconnect", "codex")
}

func TestServePortBusy(t *testing.T) {
	c := newCLI(t)
	c.setUp()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	c.ok("port", port)
	c.fails(1, c.run("", "serve"), "port "+port, "another program", "port <number>")
}

func TestCancelledWhileReadingKey(t *testing.T) {
	c := newCLI(t)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	stop, done := context.WithCancel(t.Context())
	context.AfterFunc(ctx, done)
	in, w := io.Pipe()
	defer w.Close()
	var out, errs bytes.Buffer
	if code := run(stop, c.args([]string{"provider", "add", "openai"}), in, &out, &errs); code != 1 || !strings.Contains(errs.String(), "Cancelled") {
		t.Errorf("exit %d: %s", code, errs.String())
	}
}

// One tool that fails is named, and the command does not end with success.
func TestPortWithToolFailure(t *testing.T) {
	c := newCLI(t)
	c.write(".codex/config.toml", "")
	c.ok("tool", "connect", "codex")
	c.ok("tool", "connect", "claude-code")
	// Without the key, the record of Codex cannot be read any more; its file still has
	// our values. The other tool has a readable record again after a new connection.
	record := filepath.Join(c.data, "toolconfig")
	entries, err := os.ReadDir(record)
	if err != nil {
		t.Fatal(err)
	}
	broken := false
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "codex") && !e.IsDir() {
			path := filepath.Join(record, e.Name())
			text := c.read(path)
			if err := os.WriteFile(path, []byte(text[:len(text)-20]+strings.Repeat("A", 20)), 0o600); err != nil {
				t.Fatal(err)
			}
			broken = true
		}
	}
	if !broken {
		t.Fatalf("no record of codex in %v", entries)
	}
	r := c.run("", "port", "23456")
	c.fails(1, r, "Codex CLI could not get the new port", "tool disconnect codex", "not in every tool")
	c.contains(r.out, "port 23456", "Claude Code has the new port")
	// The same command again does not hide it, and the overviews tell.
	r = c.run("", "port", "23456")
	c.fails(1, r, "Codex CLI could not get the new port", "not in every tool")
	for _, command := range [][]string{{"status"}, {"tool", "list"}} {
		out := c.ok(command...)
		c.contains(out, "Codex CLI points to port 20777, but D-Router uses port 23456", "--secrets dev tool connect codex")
		if strings.Contains(out, "Claude Code points") {
			t.Errorf("%v names a tool that is right:\n%s", command, out)
		}
	}
	v, err := engine.Read(c.data)
	if err != nil || v.Settings.Port != 23456 || v.Settings.Port == config.Default().Port {
		t.Error(fmt.Sprint(v, err))
	}
	// As the message says.
	c.ok("tool", "disconnect", "codex")
	c.ok("tool", "connect", "codex")
	c.contains(c.ok("port", "23456"), "Codex CLI has the new port", "Claude Code has the new port")
	if out := c.ok("status"); strings.Contains(out, "points to port") {
		t.Errorf("after the repair:\n%s", out)
	}
}

// After a crash between saving the port and changing the tools, the same command repairs.
func TestPortAfterCrash(t *testing.T) {
	c := newCLI(t)
	path := c.write(".codex/config.toml", "model = \"o\"\n")
	c.ok("tool", "connect", "codex")
	before := c.read(path)
	c.ok("port", "23456")
	if err := os.WriteFile(path, []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}
	c.contains(c.ok("status"), "Codex CLI points to port 20777")
	c.contains(c.ok("port", "23456"), "Codex CLI has the new port")
	c.contains(c.read(path), "http://127.0.0.1:23456/v1")
	if out := c.ok("tool", "list"); strings.Contains(out, "points to port") {
		t.Errorf("after the repair:\n%s", out)
	}
}
