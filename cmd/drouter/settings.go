package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"golang.org/x/term"

	"drouter/internal/config"
	"drouter/internal/engine"
	"drouter/internal/provider"
)

var (
	providerID = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,23}$`)
	keyLike    = regexp.MustCompile(`^(sk|dr|rk|pk|xai|gsk|key|aiza)[-_]|^[0-9a-f]{20,}$`)
	// keyInModel is narrower, as a provider may give its models any name: the prefixes of
	// known kinds of keys, with what follows them if a name could begin the same way.
	keyInModel = regexp.MustCompile(`(^|[/\s])((?i:sk)[-_]|gsk_|AIza[\w-]{10}|xai-[A-Za-z0-9]{20}|dr-[0-9a-f]{16}|hf_[A-Za-z0-9]{20})`)
)

// checkID refuses what cannot be the ID of a provider, above all a key: the ID is
// saved and shown.
func checkID(id string) error {
	if !providerID.MatchString(id) || keyLike.MatchString(id) {
		return usageError("This is not a provider name. Use up to 24 small letters, digits, dots and dashes, for example openai or my-server. " +
			"An API key does not belong on the command line.")
	}
	return nil
}

func (a *app) addProvider(args []string) error {
	id := args[0]
	if err := checkID(id); err != nil {
		return err
	}
	p := config.Provider{ID: id, Preset: id}
	known := slices.Contains(provider.Presets(), id)
	switch {
	case known && a.baseURL != "":
		return usageError("This provider has a fixed address. Choose another name to use --base-url.")
	case a.baseURL != "":
		p.Preset, p.BaseURL = provider.PresetCustom, a.baseURL
	case !known:
		return usageError("Unknown provider. Known ones are " + strings.Join(provider.Presets(), ", ") +
			". For any other OpenAI-compatible one, add its address with --base-url.")
	}
	def, err := provider.Resolve(p)
	if err != nil {
		return err
	}
	e, _, err := a.open(nil)
	if err != nil {
		return err
	}
	defer e.Close()

	if def.KeyURL != "" {
		a.warn("Get an API key at %s", def.KeyURL)
	}
	key, err := a.readKey(known)
	if err != nil {
		return err
	}
	a.warn("Checking the key ...")
	switch err := e.AddProvider(a.ctx, p, key); {
	case errors.Is(err, provider.ErrBadKey):
		return fmt.Errorf("%w. Nothing was saved.\nCopy the whole key and try again", err)
	case errors.Is(err, provider.ErrOffline):
		return fmt.Errorf("%w. Nothing was saved.\nCheck the internet connection and the address, then try again", err)
	case err != nil:
		return err
	}
	a.print("%s is set up.\n", id)
	a.print("Next: %s\n", a.hint("models "+id))
	return nil
}

// readKey asks for the key, or reads all of a pipe.
func (a *app) readKey(needed bool) (string, error) {
	file, _ := a.stdin.(*os.File)
	terminal := file != nil && term.IsTerminal(int(file.Fd()))
	read := func() ([]byte, error) { return io.ReadAll(io.LimitReader(a.stdin, 64<<10)) }
	if terminal {
		fd := int(file.Fd())
		before, err := term.GetState(fd)
		if err != nil {
			return "", err
		}
		// Also after Ctrl+C, or the terminal would stay without echo.
		defer term.Restore(fd, before)
		read = func() ([]byte, error) { return term.ReadPassword(fd) }
		more := ""
		if !needed {
			more = ", or nothing if it needs none"
		}
		fmt.Fprintf(a.stderr, "Paste the API key%s, and press Enter (it is not shown): ", more)
		defer fmt.Fprintln(a.stderr)
	}
	type result struct {
		key []byte
		err error
	}
	done := make(chan result, 1)
	go func() {
		key, err := read()
		done <- result{key, err}
	}()
	select {
	case <-a.ctx.Done():
		return "", a.ctx.Err()
	case r := <-done:
		if r.err != nil {
			return "", fmt.Errorf("the key could not be read: %w", r.err)
		}
		return provider.NormalizeKey(string(r.key)), nil
	}
}

func (a *app) table() *tabwriter.Writer { return tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0) }

func (a *app) listProviders([]string) error {
	v, err := engine.Read(a.dataDir)
	if err != nil {
		return err
	}
	if len(v.Settings.Providers) == 0 {
		a.print("No provider is set up yet.\nNext: %s\nProviders: %s\n",
			a.hint("provider add <id>"), strings.Join(provider.Presets(), ", "))
		return nil
	}
	t := a.table()
	for _, p := range v.Settings.Providers {
		if p.Preset == provider.PresetCustom {
			fmt.Fprintf(t, "%s\t%s\n", p.ID, p.BaseURL)
		} else if def, err := provider.Resolve(p); err == nil {
			fmt.Fprintf(t, "%s\t%s\n", p.ID, def.Name)
		}
	}
	return t.Flush()
}

func (a *app) removeProvider(args []string) error {
	if err := checkID(args[0]); err != nil {
		return err
	}
	e, _, err := a.open(nil)
	if err != nil {
		return err
	}
	defer e.Close()
	if err := e.RemoveProvider(args[0]); err != nil {
		return err
	}
	a.print("%s was removed, with its API key and its models.\n", args[0])
	a.needMain(e.Settings())
	return nil
}

func (a *app) models(args []string) error {
	if err := checkID(args[0]); err != nil {
		return err
	}
	e, _, err := a.open(nil)
	if err != nil {
		return err
	}
	defer e.Close()
	names, err := e.Models(a.ctx, args[0])
	if err != nil {
		return fmt.Errorf("the models could not be listed: %w", err)
	}
	for _, name := range names {
		a.print("%s\n", config.ModelRef{Provider: args[0], Model: name})
	}
	a.warn("Next: %s", a.hint("route set main <one of these names>"))
	return nil
}

func (a *app) setRoute(args []string) error {
	list, names := args[0], args[1:]
	if list != "main" && list != "fast" {
		return usageError("The lists are main and fast: `drouter route set main <provider/model>`.")
	}
	if list == "main" && len(names) == 0 {
		return usageError("The main list needs at least one model, written as provider/model.")
	}
	var refs []config.ModelRef
	for _, name := range names {
		r, err := config.ParseModelRef(name)
		if err != nil || checkID(r.Provider) != nil {
			return usageError("A model is written as provider/model, for example openai/<model>. `drouter models <provider>` lists the names.")
		}
		if keyInModel.MatchString(r.Model) {
			return usageError("This looks like an API key, not like a model. A model is written as provider/model, for example openai/<model>.\n" + leakedKey)
		}
		refs = append(refs, r)
	}
	e, _, err := a.open(nil)
	if err != nil {
		return err
	}
	defer e.Close()
	s := e.Settings()
	if list == "main" {
		s.Main = refs
	} else {
		s.Fast = refs
	}
	if err := e.SetRoutes(s.Main, s.Fast, s.Extra); err != nil {
		return err
	}
	a.printRoutes(e.Settings())
	if !a.needMain(e.Settings()) && list == "main" {
		a.print("Next: %s\n", a.hint("tool connect <tool>"))
	}
	return nil
}

func (a *app) printRoutes(s config.Settings) {
	show := func(name string, refs []config.ModelRef, none string) {
		var parts []string
		for i, r := range refs {
			parts = append(parts, fmt.Sprintf("%d. %s", i+1, r))
		}
		if parts == nil {
			parts = []string{none}
		}
		a.print("%-12s%s\n", name, strings.Join(parts, "  "))
	}
	show("Main model", s.Main, "not set")
	show("Fast model", s.Fast, "same as main")
}

// needMain says what to do if no model has been chosen, and reports whether that is so.
func (a *app) needMain(s config.Settings) bool {
	if len(s.Main) > 0 {
		return false
	}
	a.print("No main model is set, so D-Router cannot answer yet.\nNext: %s\n", a.hint("route set main <provider/model>"))
	return true
}

func (a *app) port(args []string) error {
	port, err := strconv.Atoi(args[0])
	if err != nil {
		return usageError("The port has to be a number.")
	}
	e, tools, err := a.open(nil)
	if err != nil {
		return err
	}
	defer e.Close()
	moved, err := e.SetPort(port)
	if err != nil {
		return err
	}
	a.print("D-Router uses port %d.\n", port)
	files := map[string]string{}
	for _, s := range tools.Status() {
		files[s.ID] = s.File
	}
	failed := 0
	for _, m := range moved {
		if m.Err == nil {
			a.print("%s has the new port. Restart it if it is running.\n", m.Name)
			continue
		}
		failed++
		a.warn("%s could not get the new port. %s", m.Name, a.connectProblem(m.ID, files[m.ID], m.Err))
		a.warn("Then run: %s", a.hint("tool connect "+m.ID))
	}
	if failed > 0 {
		return errors.New("the port was changed, but not in every tool")
	}
	return nil
}

func (a *app) status([]string) error {
	v, err := engine.Read(a.dataDir)
	if err != nil {
		return err
	}
	s := v.Settings
	if a.running(s.Port) {
		a.print("%-12srunning at %s\n", "Server", address(s.Port))
	} else {
		a.print("%-12snot running, start it with: %s\n", "Server", a.hint("serve"))
	}
	a.printRoutes(s)
	var ids []string
	for _, p := range s.Providers {
		ids = append(ids, p.ID)
	}
	if ids == nil {
		ids = []string{"none"}
	}
	a.print("%-12s%s\n", "Providers", strings.Join(ids, ", "))
	tools, err := a.toolManager(nil) // Status needs no keys
	if err != nil {
		return err
	}
	connected := []string{}
	all := tools.Status()
	for _, t := range all {
		if t.Connected {
			connected = append(connected, t.Name)
		}
	}
	if len(connected) == 0 {
		connected = append(connected, "none connected")
	}
	a.print("%-12s%s\n", "Tools", strings.Join(connected, ", "))
	a.print("%-12s%d requests, %d tokens, %d answered by a later model of the list\n", "Today", v.Today.Requests, v.Today.Tokens, v.Today.Switched)
	a.print("%-12s%s\n", "Data", a.dataDir)
	a.wrongPorts(all, s.Port)
	return nil
}

func address(port int) string { return fmt.Sprintf("http://127.0.0.1:%d", port) }

// running asks the port for a D-Router. No key is sent, as another program could
// be listening there.
func (a *app) running(port int) bool {
	ctx, cancel := context.WithTimeout(a.ctx, 2*time.Second)
	defer cancel()
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, address(port)+"/v1/models", nil)
	if err != nil {
		return false
	}
	resp, err := (&http.Transport{DisableKeepAlives: true}).RoundTrip(r)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	return resp.StatusCode == http.StatusUnauthorized && strings.Contains(string(body), appName)
}
