package engine

import (
	"errors"

	"drouter/internal/toolconfig"
)

// Tools changes the configuration of coding tools. It is a *toolconfig.Manager
// except in tests.
type Tools interface {
	Status() []toolconfig.ToolStatus
	Preview(id string, e toolconfig.Endpoint) ([]toolconfig.Change, error)
	Notes(id string) []toolconfig.Note
	Connect(id string, e toolconfig.Endpoint) error
	Disconnect(id string) error
}

var errNoTools = errors.New("engine: opened without a tool manager")

// ToolResult says how changing one tool went. Err is nil if it was done.
type ToolResult struct {
	ID, Name string
	Err      error
}

// Tools returns the state of every tool that can be connected.
func (e *Engine) Tools() []toolconfig.ToolStatus {
	if e.tools == nil {
		return nil
	}
	return e.tools.Status()
}

// PreviewTool returns what ConnectTool would change, with keys masked, and what the
// user should know about the file of the tool.
func (e *Engine) PreviewTool(id string) ([]toolconfig.Change, []toolconfig.Note, error) {
	if e.tools == nil {
		return nil, nil, errNoTools
	}
	changes, err := e.tools.Preview(id, e.endpoint())
	return changes, e.tools.Notes(id), err
}

// ConnectTool points a tool to this engine. Its errors are those of
// toolconfig.Manager.Connect.
func (e *Engine) ConnectTool(id string) error {
	if e.tools == nil {
		return errNoTools
	}
	e.toolsMu.Lock()
	defer e.toolsMu.Unlock()
	defer e.changed()
	if err := e.tools.Connect(id, e.endpoint()); err != nil {
		return err
	}
	e.forgive(func(r *Refusal) bool { return r.Tool == id }) // it has the right key now
	return nil
}

// DisconnectTool puts the settings of a tool back. Its errors are those of
// toolconfig.Manager.Disconnect; some of them mean that it was done.
func (e *Engine) DisconnectTool(id string) error {
	if e.tools == nil {
		return errNoTools
	}
	e.toolsMu.Lock()
	defer e.toolsMu.Unlock()
	defer e.changed()
	return e.tools.Disconnect(id)
}

func (e *Engine) endpoint() toolconfig.Endpoint {
	return toolconfig.Endpoint{Port: e.Settings().Port, Key: e.localKey}
}

// moveTools writes the current address into every connected tool. One that the user
// has pointed somewhere else is left alone. The caller holds toolsMu.
func (e *Engine) moveTools() []ToolResult {
	if e.tools == nil {
		return nil
	}
	defer e.changed()
	var all []ToolResult
	for _, s := range e.tools.Status() {
		if !s.Connected {
			continue
		}
		err := e.tools.Connect(s.ID, e.endpoint())
		if err != nil {
			e.log.Error("a tool did not get the new port", "tool", s.ID)
		}
		all = append(all, ToolResult{s.ID, s.Name, err})
	}
	return all
}
