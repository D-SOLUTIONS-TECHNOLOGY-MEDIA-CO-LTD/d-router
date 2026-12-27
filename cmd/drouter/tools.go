package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"drouter/internal/config"
	"drouter/internal/engine"
	"drouter/internal/secrets"
	"drouter/internal/toolconfig"
)

const codex = "codex"

func (a *app) listTools([]string) error {
	m, err := a.toolManager(nil) // Status needs no keys
	if err != nil {
		return err
	}
	v, err := engine.Read(a.dataDir)
	if err != nil {
		return err
	}
	t := a.table()
	all := m.Status()
	for _, s := range all {
		state := "not connected"
		switch {
		case s.Connected && s.UserModified:
			state = "connected, settings changed since"
		case s.Connected:
			state = "connected"
		case s.UserModified:
			state = "connected before, does not use D-Router now"
		case !s.Installed:
			state = "not found on this computer"
		}
		fmt.Fprintf(t, "%s\t%s\t%s\t%s\n", s.ID, s.Name, state, s.File)
	}
	if err := t.Flush(); err != nil {
		return err
	}
	a.wrongPorts(all, v.Settings.Port)
	return nil
}

// wrongPorts names the connected tools that do not reach D-Router, because an earlier
// change of the port did not get into their files.
func (a *app) wrongPorts(all []toolconfig.ToolStatus, port int) {
	for _, s := range all {
		if s.Connected && s.Port != port {
			a.print("%s points to port %d, but D-Router uses port %d. To repair it: %s\n",
				s.Name, s.Port, port, a.hint("tool connect "+s.ID))
		}
	}
}

// findTool returns the state of a tool. An unknown ID is not repeated, it could be a
// key.
func findTool(m *toolconfig.Manager, id string) (toolconfig.ToolStatus, error) {
	var ids []string
	for _, s := range m.Status() {
		if s.ID == id {
			return s, nil
		}
		ids = append(ids, s.ID)
	}
	return toolconfig.ToolStatus{}, usageError("Unknown tool. D-Router knows " + strings.Join(ids, ", ") + ".")
}

func (a *app) previewTool(args []string) error {
	if _, err := a.toolID(args[0]); err != nil {
		return err
	}
	s := a.secretStore()
	m, err := a.toolManager(s)
	if err != nil {
		return err
	}
	tool, err := findTool(m, args[0])
	if err != nil {
		return err
	}
	v, err := engine.Read(a.dataDir)
	if err != nil {
		return err
	}
	key, err := s.Get(secrets.LocalKey)
	if errors.Is(err, secrets.ErrNotFound) {
		key = "new" // made by the first command that needs it; shown masked
	} else if err != nil {
		return fmt.Errorf("the keychain that holds the keys cannot be used: %w", err)
	}
	if err := a.showChanges(m, tool, toolconfig.Endpoint{Port: v.Settings.Port, Key: key}); err != nil {
		return err
	}
	a.toolNotes(m, tool)
	a.print("Nothing was changed. To do it: %s\n", a.hint("tool connect "+tool.ID))
	return nil
}

// toolID checks a tool name before the secret store is touched.
func (a *app) toolID(id string) (toolconfig.ToolStatus, error) {
	m, err := a.toolManager(nil)
	if err != nil {
		return toolconfig.ToolStatus{}, err
	}
	return findTool(m, id)
}

// showChanges prints what connecting changes. The local key is masked.
func (a *app) showChanges(m *toolconfig.Manager, tool toolconfig.ToolStatus, e toolconfig.Endpoint) error {
	changes, err := m.Preview(tool.ID, e)
	if err != nil {
		return errors.New(a.connectProblem(tool.ID, tool.File, err))
	}
	if len(changes) == 0 {
		a.print("%s already has these settings.\n", tool.File)
		return nil
	}
	a.print("Changes in %s:\n", tool.File)
	var aside []toolconfig.Change
	for _, c := range changes {
		switch {
		case c.After == "":
			aside = append(aside, c)
		case c.Before == "":
			a.print("  %s = %s\n", c.Path, c.After)
		default:
			a.print("  %s = %s (now %s)\n", c.Path, c.After, c.Before)
		}
	}
	if aside != nil {
		a.print("Set aside until you disconnect, because they would bypass D-Router, not work with it or send it your other credentials:\n")
		for _, c := range aside {
			a.print("  %s (now %s)\n", c.Path, c.Before)
		}
	}
	return nil
}

func (a *app) connectTool(args []string) error {
	tool, err := a.toolID(args[0])
	if err != nil {
		return err
	}
	e, m, err := a.open(nil)
	if err != nil {
		return err
	}
	defer e.Close()
	s := e.Settings()
	if err := a.showChanges(m, tool, toolconfig.Endpoint{Port: s.Port, Key: e.LocalKey()}); err != nil {
		return err
	}
	if err := e.ConnectTool(tool.ID); err != nil {
		return errors.New(a.connectProblem(tool.ID, tool.File, err))
	}
	a.print("%s is connected.\n\n", tool.Name)
	if !tool.Installed {
		a.print("- %s was not found on this computer. The settings are ready for when you install it.\n", tool.Name)
	}
	a.print("- Restart %s if it is running: a running session keeps the old settings.\n", tool.Name)
	a.print("- From now on it uses your API keys and is billed by use, not your subscription.\n")
	switch tool.ID {
	case codex:
		a.print("- Codex shows a warning that model metadata for `main` was not found. This is expected.\n")
	case "claude-code":
		if !allAnthropic(s) {
			a.print("- Anthropic does not support Claude Code with models of other companies. It can work, but not always as well.\n")
		}
	}
	a.toolNotes(m, tool)
	if !a.needMain(s) {
		a.print("Next: %s\n", a.hint("serve"))
	}
	a.print("To undo: %s\n", a.hint("tool disconnect "+tool.ID))
	return nil
}

func allAnthropic(s config.Settings) bool {
	return !slices.ContainsFunc(slices.Concat(s.Main, s.Fast), func(r config.ModelRef) bool {
		return !slices.ContainsFunc(s.Providers, func(p config.Provider) bool {
			return p.ID == r.Provider && p.Preset == "anthropic"
		})
	})
}

// toolNotes prints what the user should know about the file of a tool.
func (a *app) toolNotes(m *toolconfig.Manager, tool toolconfig.ToolStatus) {
	for _, n := range m.Notes(tool.ID) {
		if n == toolconfig.NoteProfile {
			a.print("- %s has a `profile` line at the top. Current versions of Codex do not start with it. "+
				"Remove the line and use `codex --profile NAME` instead.\n", tool.File)
		}
	}
}

// connectProblem explains an error of Connect or Preview.
func (a *app) connectProblem(id, file string, err error) string {
	switch {
	case errors.Is(err, toolconfig.ErrOldFileDisconnected):
		text := "The tool reads another settings file now. The old file was disconnected, but the new one could not be connected."
		for _, line := range doneNotices(err) {
			text += "\nAbout the old file: " + line
		}
		return text + "\nDetails: " + err.Error()
	case errors.Is(err, toolconfig.ErrOriginalsLost):
		return "The saved previous settings of this tool cannot be read. Nothing was changed.\n" +
			"Disconnect it first: " + a.hint("tool disconnect "+id)
	}
	return fileProblem(file, err)
}

// fileProblem explains why a file was left alone.
func fileProblem(file string, err error) string {
	switch {
	case errors.Is(err, toolconfig.ErrIgnoredByTool):
		return "The tool ignores " + file + ", because it has comments or commas at the end of a list. Nothing was changed.\n" +
			"Remove them and try again."
	case errors.Is(err, toolconfig.ErrNotEditable):
		return "A setting in " + file + " is written in a form that D-Router does not change. Nothing was changed.\n" +
			"Details: " + err.Error()
	case errors.Is(err, toolconfig.ErrUnparsable):
		return file + " has a mistake in it and cannot be read. Nothing was changed.\nCorrect the file and try again."
	}
	return err.Error()
}

// doneNotices explains the errors which mean that disconnecting was done, but not
// everything is as before.
func doneNotices(err error) (lines []string) {
	if errors.Is(err, toolconfig.ErrOriginalsLost) {
		lines = append(lines, "The settings of D-Router were removed, but the previous ones are not known any more. Check the file and enter them again if you need them.")
	}
	if errors.Is(err, toolconfig.ErrCredentialsWithheld) {
		lines = append(lines, "Some previous settings were not put back. The address or a key was changed while the tool was connected, and an old key must not go to another address. Enter them again if you need them.")
	}
	return lines
}

func (a *app) disconnectTool(args []string) error {
	tool, err := a.toolID(args[0])
	if err != nil {
		return err
	}
	e, m, err := a.open(nil)
	if err != nil {
		return err
	}
	defer e.Close()
	err = e.DisconnectTool(tool.ID)
	notices := doneNotices(err)
	switch {
	case err != nil && notices == nil:
		return errors.New(fileProblem(tool.File, err))
	case err == nil && !tool.Connected && !tool.UserModified:
		a.print("%s was not connected.\n", tool.Name)
	case err == nil:
		a.print("%s is disconnected. %s has its previous settings again; what you changed yourself stays.\n", tool.Name, tool.File)
	default:
		a.print("%s is disconnected.\n", tool.Name)
	}
	for _, line := range notices {
		a.print("- %s\n", line)
	}
	if notices != nil {
		a.print("  Details: %s\n", strings.ReplaceAll(err.Error(), "\n", "; ")) // names the file
	}
	if slices.Contains(m.Notes(tool.ID), toolconfig.NoteAddressLeft) {
		a.print("- The address of D-Router is still in the section [model_providers.d-router] of %s, because you added settings there. "+
			"Codex uses it only if `model_provider` names it. You can delete the section.\n", tool.File)
	}
	a.toolNotes(m, tool)
	a.print("Restart %s if it is running.\n", tool.Name)
	return nil
}
