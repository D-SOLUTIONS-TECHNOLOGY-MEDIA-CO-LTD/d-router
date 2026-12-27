// Command drouter runs D-Router and changes its settings from a terminal.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"

	"drouter/internal/engine"
	"drouter/internal/secrets"
	"drouter/internal/toolconfig"
)

const usage = `D-Router: one local address for your coding tools, with your own API keys.

Usage: drouter [options] <command>

First steps
  provider add <id>                  add a provider; asks for the API key
  models <provider>                  list the models of a provider
  route set main <provider/model>... choose the models, the first one that works is used
  tool connect <tool>                point a coding tool to D-Router
  serve                              run D-Router until Ctrl+C

More commands
  status                             show the settings and today's requests
  provider list | remove <id>        show or remove providers
  provider add <id> --base-url URL   add any provider with an OpenAI-compatible API
  route set fast [<provider/model>...]
                                     models for small background work; none: same as main
  tool list                          show the coding tools
  tool preview <tool>                show what connecting would change
  tool disconnect <tool>             put the previous settings of a tool back
  port <number>                      use another port, also in the connected tools

Providers: openai, anthropic, gemini, openrouter, deepseek
Tools:     claude-code, codex, opencode

Options
  --data-dir DIR         where D-Router keeps its data
  --secrets keyring|dev  where API keys are kept: in the keychain of the system
                         (default), or UNENCRYPTED in a file, for development only

API keys are never given on the command line. provider add asks for the key, or
reads it from a pipe.
`

const (
	appName    = "D-Router"
	secretsDev = "dev"
)

const leakedKey = "If this was a real key, delete it from the shell history or replace it."

// usageError is a wrong command line. Its text never repeats an argument, which
// could be a key pasted by mistake.
type usageError string

func (e usageError) Error() string { return string(e) }

// app is one run of the program.
type app struct {
	ctx            context.Context
	stdin          io.Reader
	stdout, stderr io.Writer

	dataDir, secrets, baseURL string
	given                     string // the global options, to repeat them in hints
}

// program is how the user started D-Router, for commands they can copy.
var program = "drouter"

func main() {
	program = quoted(os.Args[0])
	ctx, cancel := context.WithCancel(context.Background())
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, stopSignals()...)
	go func() {
		<-signals
		// A second Ctrl+C ends the program at once. A second hangup does not: a closed
		// terminal can send more than one.
		signal.Reset(os.Interrupt, syscall.SIGTERM)
		cancel()
	}()
	os.Exit(run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

// run returns the exit code: 0, 1 for an error, 2 for a wrong command line.
func run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	a := &app{ctx: ctx, stdin: stdin, stdout: stdout, stderr: stderr}
	words, err := a.parse(args)
	if err == nil {
		err = a.command(words)
	}
	var wrong usageError
	switch {
	case err == nil:
		return 0
	case errors.Is(err, flag.ErrHelp):
		a.print(usage)
		return 0
	case errors.As(err, &wrong):
		a.warn("%s\nTo see all commands: %s help", wrong, program)
		return 2
	case errors.Is(err, context.Canceled) && ctx.Err() != nil:
		a.warn("Cancelled.")
	case errors.Is(err, engine.ErrInUse):
		a.warn("Error: %v.\nStop it first (Ctrl+C where `drouter serve` runs), then run this command again.", err)
	default:
		a.warn("Error: %v", err)
	}
	return 1
}

// parse reads the options, which may be anywhere, and returns the other words.
func (a *app) parse(args []string) ([]string, error) {
	f := flag.NewFlagSet("drouter", flag.ContinueOnError)
	f.SetOutput(io.Discard) // its messages repeat what was typed
	f.StringVar(&a.dataDir, "data-dir", "", "")
	f.StringVar(&a.secrets, "secrets", "keyring", "")
	f.StringVar(&a.baseURL, "base-url", "", "")
	var words []string
	for {
		if err := f.Parse(args); errors.Is(err, flag.ErrHelp) {
			return nil, err
		} else if err != nil {
			return nil, usageError("Unknown option, or an option without its value. API keys are not given as an option.")
		}
		if f.NArg() == 0 {
			break
		}
		words = append(words, f.Arg(0))
		args = f.Args()[1:]
	}
	if a.dataDir != "" {
		dir, err := filepath.Abs(a.dataDir)
		if err != nil {
			return nil, err
		}
		a.dataDir = dir
		a.given += " --data-dir " + quoted(dir)
	} else if len(words) > 0 {
		dir, err := os.UserConfigDir()
		if err != nil {
			return nil, fmt.Errorf("%w; choose a directory with --data-dir", err)
		}
		a.dataDir = filepath.Join(dir, appName)
	}
	switch a.secrets {
	case "keyring":
	case secretsDev:
		a.given += " --secrets dev"
	default:
		return nil, usageError("--secrets has to be keyring or dev.")
	}
	return words, nil
}

// plain is what no POSIX shell treats specially.
var plain = regexp.MustCompile(`^[A-Za-z0-9_./:,@%+-]+$`)

// quoted writes a path so that a shell takes it as one word, as it is.
func quoted(path string) string {
	if runtime.GOOS == "windows" { // " cannot be in a path there
		if strings.ContainsAny(path, " \t'&;()$") {
			return `"` + path + `"`
		}
		return path
	}
	if plain.MatchString(path) {
		return path
	}
	return "'" + strings.ReplaceAll(path, "'", `'\''`) + "'"
}

func (a *app) command(words []string) error {
	if len(words) == 0 || words[0] == "help" {
		return flag.ErrHelp
	}
	name, args := words[0], words[1:]
	if name == "provider" || name == "route" || name == "tool" {
		if len(args) == 0 {
			return usageError(fmt.Sprintf("`drouter %s` needs one more word.", name))
		}
		name, args = name+" "+args[0], args[1:]
	}
	commands := map[string]struct {
		min, max int // number of arguments
		run      func([]string) error
	}{
		"serve":           {0, 0, a.serve},
		"status":          {0, 0, a.status},
		"port":            {1, 1, a.port},
		"models":          {1, 1, a.models},
		"provider add":    {1, 1, a.addProvider},
		"provider list":   {0, 0, a.listProviders},
		"provider remove": {1, 1, a.removeProvider},
		"route set":       {1, 1 << 10, a.setRoute},
		"tool list":       {0, 0, a.listTools},
		"tool preview":    {1, 1, a.previewTool},
		"tool connect":    {1, 1, a.connectTool},
		"tool disconnect": {1, 1, a.disconnectTool},
	}
	c, ok := commands[name]
	switch {
	case !ok:
		return usageError("Unknown command.")
	case a.baseURL != "" && name != "provider add":
		return usageError("--base-url is only for `provider add`.")
	case len(args) > c.max && name == "provider add":
		return usageError("The API key is not accepted on the command line: the shell keeps a history and other programs can see it. " +
			"Run the command without it and paste the key when asked.\n" + leakedKey)
	case len(args) > c.max:
		return usageError(fmt.Sprintf("Too many arguments for `drouter %s`.", name))
	case len(args) < c.min:
		return usageError(fmt.Sprintf("`drouter %s` needs an argument.", name))
	}
	return c.run(args)
}

func (a *app) print(format string, args ...any) {
	if len(args) == 0 {
		fmt.Fprint(a.stdout, format)
		return
	}
	fmt.Fprintf(a.stdout, format, args...)
}

func (a *app) warn(format string, args ...any) { fmt.Fprintf(a.stderr, format+"\n", args...) }

// hint is a command the user can copy.
func (a *app) hint(command string) string { return program + a.given + " " + command }

// secretStore returns where the keys are kept.
func (a *app) secretStore() secrets.Store {
	if a.secrets == secretsDev {
		path := filepath.Join(a.dataDir, "dev-secrets.json")
		a.warn("Warning: --secrets dev keeps API keys UNENCRYPTED in %s", path)
		return secrets.NewDevFile(path)
	}
	service := appName
	if strings.Contains(a.given, "--data-dir") {
		// A key belongs to the address that is saved in the data directory, so two
		// directories must not share one.
		service += " " + a.dataDir
	}
	return secrets.NewKeyring(service)
}

func (a *app) toolManager(s secrets.Store) (*toolconfig.Manager, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	return toolconfig.New(home, s, a.dataDir), nil
}

// open returns the engine, for commands that change something. log may be nil.
func (a *app) open(log *slog.Logger) (*engine.Engine, *toolconfig.Manager, error) {
	s := a.secretStore()
	tools, err := a.toolManager(s)
	if err != nil {
		return nil, nil, err
	}
	e, err := engine.Open(engine.Options{DataDir: a.dataDir, Secrets: s, Tools: tools, Log: log})
	return e, tools, err
}
