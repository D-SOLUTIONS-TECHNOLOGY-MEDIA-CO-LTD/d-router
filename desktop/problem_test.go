package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"drouter/internal/config"
	"drouter/internal/engine"
	"drouter/internal/provider"
	"drouter/internal/router"
	"drouter/internal/secrets"
	"drouter/internal/toolconfig"
)

func TestProblems(t *testing.T) {
	for _, c := range []struct {
		err  error
		code string
	}{
		{provider.ErrBadKey, "bad_key"},
		{provider.ErrOffline, "offline"},
		{fmt.Errorf("%w: %w", provider.ErrOffline, context.DeadlineExceeded), "offline"},
		{engine.ErrInUse, "in_use"},
		{fmt.Errorf("port 1: %w", engine.ErrPortBusy), "port_busy"},
		{engine.ErrKeychain, "keychain"},
		{engine.ErrNotRunning, "not_running"},
		{engine.ErrNoModel, "no_model"},
		{&engine.TrialError{Status: 502, Attempts: []router.Attempt{{Reason: "x"}}}, "all_failed"},
		{toolconfig.ErrUnparsable, "file_unreadable"},
		{toolconfig.ErrIgnoredByTool, "file_ignored"},
		{toolconfig.ErrNotEditable, "file_not_editable"},
		{toolconfig.ErrOriginalsLost, "originals_lost"},
		{toolconfig.ErrCredentialsWithheld, "credentials_withheld"},
		{fmt.Errorf("%w: %w", toolconfig.ErrOldFileDisconnected, toolconfig.ErrIgnoredByTool), "file_ignored"},
		{errNotInPlace, "not_in_place"},
		{context.Canceled, "cancelled"},
		{context.DeadlineExceeded, "cancelled"},
		{errors.New("something"), "unknown"},
	} {
		for _, err := range []error{c.err, fmt.Errorf("a: %w", fmt.Errorf("b: %w", c.err)), errors.Join(errors.New("x"), c.err)} {
			if p := problemOf(err); p.Code != c.code || p.Detail != err.Error() {
				t.Errorf("%v: %+v, want %s", err, p, c.code)
			}
		}
	}
	if problemOf(nil) != nil || asProblem(nil) != nil {
		t.Error("a problem without an error")
	}
}

// What a provider answers may quote the key.
func TestProblemsHaveNoKey(t *testing.T) {
	const key = "sk-KEY-MARKER-0123456789"
	for _, status := range []int{302, 400, 401, 403, 404, 500} {
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", "http://127.0.0.1:1/"+key)
			w.WriteHeader(status)
			io.WriteString(w, `{"error":{"message":"`+r.Header.Get("Authorization")+`"`)
		}))
		defer up.Close()
		e, err := engine.Open(engine.Options{DataDir: t.TempDir(), Secrets: secrets.NewMemory()})
		if err != nil {
			t.Fatal(err)
		}
		defer e.Close()
		p := problemOf(e.AddProvider(t.Context(), config.Provider{ID: "a", Preset: "custom", BaseURL: up.URL}, key))
		if p == nil || p.Detail == "" || strings.Contains(p.Detail, "MARKER") {
			t.Errorf("status %d: %+v", status, p)
		}
	}
}
