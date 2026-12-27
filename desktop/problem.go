package main

import (
	"context"
	"errors"
	"slices"

	"drouter/internal/engine"
	"drouter/internal/provider"
	"drouter/internal/toolconfig"
)

// Problem is an error for the interface, which has a text for every Code. Detail is the
// original text.
type Problem struct {
	Code   string `json:"code"`
	Detail string `json:"detail"`
}

func (p *Problem) Error() string { return p.Code + ": " + p.Detail }

var errNotInPlace = errors.New("D-Router has to be in the Applications folder first")

// codes are in order: an error can wrap several of these, the first is the most
// specific.
var codes = []struct {
	err  error
	code string
}{
	{errNotInPlace, "not_in_place"},
	{errMove, "move_failed"},
	{provider.ErrBadKey, "bad_key"},
	{provider.ErrOffline, "offline"},
	{engine.ErrInUse, "in_use"},
	{engine.ErrPortBusy, "port_busy"},
	{engine.ErrKeychain, "keychain"},
	{engine.ErrNotRunning, "not_running"},
	{engine.ErrNoModel, "no_model"},
	{toolconfig.ErrOriginalsLost, "originals_lost"},
	{toolconfig.ErrCredentialsWithheld, "credentials_withheld"},
	{toolconfig.ErrNotEditable, "file_not_editable"},
	{toolconfig.ErrIgnoredByTool, "file_ignored"},
	{toolconfig.ErrUnparsable, "file_unreadable"},
	{context.Canceled, "cancelled"},
	{context.DeadlineExceeded, "cancelled"},
}

func problemOf(err error) *Problem {
	if err == nil {
		return nil
	}
	if p, ok := errors.AsType[*Problem](err); ok {
		return p
	}
	if _, ok := errors.AsType[*engine.TrialError](err); ok {
		return &Problem{"all_failed", err.Error()}
	}
	if i := slices.IndexFunc(codes, func(c struct {
		err  error
		code string
	}) bool {
		return errors.Is(err, c.err)
	}); i >= 0 {
		return &Problem{codes[i].code, err.Error()}
	}
	return &Problem{"unknown", err.Error()}
}

// asProblem is problemOf for a method that returns an error, where a nil *Problem would
// not be nil.
func asProblem(err error) error {
	if err == nil {
		return nil
	}
	return problemOf(err)
}
