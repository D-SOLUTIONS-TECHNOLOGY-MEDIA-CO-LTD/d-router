package engine

import (
	"errors"

	"drouter/internal/toolconfig"
)

// Tools changes the configuration of coding tools. It is a *toolconfig.Manager
// except in tests.
type Tools interface {
	Status() []toolconfig.ToolStatus
	Connect(id string, e toolconfig.Endpoint) error
	Disconnect(id string) error
}

var errNoTools = errors.New("engine: opened without a tool manager")

// ToolResult says how changing one tool went. Err is nil if it was done.
type ToolResult struct {
	ID, Name string
	Err      error
}

// ConnectTool points a tool to this engine. Its errors are those of
// toolconfig.Manager.Connect.
func (e *Engine) ConnectTool(id string) error {
	if e.tools == nil {
		return errNoTools
	}
	e.toolsMu.Lock()
	defer e.toolsMu.Unlock()
	return e.tools.Connect(id, e.endpoint())
}

// DisconnectTool puts the settings of a tool back. Its errors are those of
// toolconfig.Manager.Disconnect; some of them mean that it was done.
func (e *Engine) DisconnectTool(id string) error {
	if e.tools == nil {
		return errNoTools
	}
	e.toolsMu.Lock()
	defer e.toolsMu.Unlock()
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
