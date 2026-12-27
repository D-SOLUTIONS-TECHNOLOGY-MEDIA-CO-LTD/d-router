// Package server answers the tools on the local HTTP endpoints /v1/*.
package server

import (
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"time"

	"drouter/internal/config"
	"drouter/internal/provider"
	"drouter/internal/router"
	"drouter/internal/translate"
)

// maxBody is the largest request, also after decompression.
const maxBody = 64 << 20

// Options is what the handler works with. OnDone, OnRefused, Paused and Log
// may be nil.
type Options struct {
	Router   *router.Router
	LocalKey func() string // the key that the tools must send
	Settings func() config.Settings
	// OnDone is called once for every call that reached the router, also for a
	// cancelled one. The reply is complete only when it returns, so it must not block.
	OnDone func(tool string, o router.Outcome, d time.Duration)
	// OnRefused is called for a request that is answered without a handler. The reason
	// is a short fixed phrase. It must not block.
	OnRefused func(tool, reason string, status int)
	Paused    func() bool
	Log       *slog.Logger // of panics
}

// Handler returns the handler of the local endpoints.
func Handler(o Options) http.Handler { return newHandler(o, maxBody) }

func newHandler(o Options, limit int64) *handler {
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	return &handler{o, limit}
}

type handler struct {
	Options
	limit int64 // of a body
}

type endpoint struct {
	method string
	format provider.Format // of errors, and of a call
	serve  func(*handler, *reply, *http.Request, provider.Format)
}

const modelsPath = "/v1/models"

var endpoints = map[string]endpoint{
	"/v1/messages":              {http.MethodPost, provider.Messages, (*handler).call},
	"/v1/messages/count_tokens": {http.MethodPost, provider.Messages, (*handler).countTokens},
	"/v1/chat/completions":      {http.MethodPost, provider.Chat, (*handler).call},
	"/v1/responses":             {http.MethodPost, provider.Responses, (*handler).call},
	modelsPath:                  {http.MethodGet, provider.Chat, (*handler).models},
}

func (h *handler) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	w := &reply{ResponseWriter: rw}
	e, known := endpoints[r.URL.Path]
	if !known {
		e.format = formatOf(r.URL.Path)
	} else if r.URL.Path == modelsPath && wantsMessages(r) {
		e.format = provider.Messages
	}
	defer h.recover(w, e.format)
	refuse := func(reason string, status int, message string) {
		if h.OnRefused != nil {
			h.OnRefused(toolName(r.UserAgent()), reason, status)
		}
		w.fail(e.format, status, message)
	}

	_, hasOrigin := r.Header["Origin"]
	switch {
	case !isLocal(r.Host):
		refuse("wrong host", http.StatusForbidden, "D-Router only answers requests to 127.0.0.1 or localhost")
	case hasOrigin:
		refuse("web page", http.StatusForbidden, "D-Router does not answer requests from web pages")
	case !known:
		refuse("unknown address", http.StatusNotFound, "D-Router has no such endpoint")
	case r.Method != e.method:
		w.Header().Set("Allow", e.method)
		refuse("wrong method", http.StatusMethodNotAllowed, "this endpoint only accepts "+e.method)
	case !h.authenticated(r.Header):
		refuse("wrong key", http.StatusUnauthorized, "the D-Router key is wrong or missing; connect this tool in D-Router again")
	case h.Paused != nil && h.Paused():
		h.drain(r)
		refuse("paused", http.StatusServiceUnavailable, "D-Router is paused")
	default:
		e.serve(h, w, r, e.format)
	}
}

// wantsMessages tells the two APIs with a model list apart.
func wantsMessages(r *http.Request) bool { return r.Header.Get("Anthropic-Version") != "" }

// formatOf chooses the error shape for a path that is no endpoint.
func formatOf(path string) provider.Format {
	switch {
	case strings.HasPrefix(path, "/v1/messages"):
		return provider.Messages
	case strings.HasPrefix(path, "/v1/responses"):
		return provider.Responses
	}
	return provider.Chat
}

// isLocal checks a Host header. A web page that has its own name resolve to this
// computer sends that name.
func isLocal(host string) bool {
	name, port, hasPort := strings.Cut(host, ":")
	if hasPort {
		if _, err := strconv.ParseUint(port, 10, 16); err != nil {
			return false
		}
	}
	return name == "127.0.0.1" || strings.EqualFold(name, "localhost")
}

// authenticated accepts the local key in either header. Tools may fill the other
// one with a key of their own.
func (h *handler) authenticated(header http.Header) bool {
	want := []byte(h.LocalKey())
	if len(want) == 0 {
		return false
	}
	given := []string{header.Get("X-Api-Key")}
	if scheme, token, _ := strings.Cut(header.Get("Authorization"), " "); strings.EqualFold(scheme, "Bearer") {
		given = append(given, strings.TrimSpace(token))
	}
	ok := 0
	for _, key := range given {
		ok |= subtle.ConstantTimeCompare([]byte(key), want)
	}
	return ok == 1
}

// recover answers a request whose handler panicked. The value of the panic can hold
// content, so only its type is logged.
func (h *handler) recover(w *reply, format provider.Format) {
	v := recover()
	if v == nil {
		return
	}
	if v == http.ErrAbortHandler {
		panic(v)
	}
	h.Log.Error("request handler panicked", "type", fmt.Sprintf("%T", v), "stack", stack())
	if w.started {
		panic(http.ErrAbortHandler) // the tool must not take the answer as complete
	}
	w.fail(format, http.StatusInternalServerError, "internal error in D-Router")
}

// stack returns the names of the calling functions.
func stack() []string {
	pcs := make([]uintptr, 32)
	frames := runtime.CallersFrames(pcs[:runtime.Callers(3, pcs)])
	var names []string
	for {
		frame, more := frames.Next()
		names = append(names, frame.Function)
		if !more {
			return names
		}
	}
}

func (h *handler) call(w *reply, r *http.Request, format provider.Format) {
	request, ok := h.read(w, r, format)
	if !ok {
		return
	}
	start := time.Now()
	out := router.Outcome{Status: http.StatusInternalServerError} // if the router panics
	defer func() {
		if h.OnDone != nil {
			h.OnDone(toolName(r.UserAgent()), out, time.Since(start))
		}
	}()
	var err error
	out, err = h.Router.Do(r.Context(), router.Call{
		Client: format, Model: request.model, Body: request.body, Header: r.Header, Stream: request.stream,
	}, &sink{w, http.NewResponseController(w)})
	w.routerError(format, err)
}

func (h *handler) countTokens(w *reply, r *http.Request, format provider.Format) {
	request, ok := h.read(w, r, format)
	if !ok {
		return
	}
	body, err := h.Router.CountTokens(r.Context(), request.body, request.model, r.Header)
	if err != nil {
		w.routerError(format, err)
		return
	}
	w.json(http.StatusOK, body)
}

// routerError answers with an error of the router.
func (w *reply) routerError(format provider.Format, err error) {
	var (
		unknown   *router.UnknownModelError
		rejected  *router.RejectedError
		exhausted *router.ExhaustedError
	)
	switch {
	case err == nil, errors.Is(err, router.ErrInterrupted): // the tool has got everything
	case errors.Is(err, translate.ErrInvalid):
		w.fail(format, http.StatusBadRequest, err.Error())
	case errors.As(err, &unknown):
		w.fail(format, http.StatusNotFound, err.Error())
	case errors.As(err, &rejected):
		w.json(rejected.Status, rejected.Body())
	case errors.As(err, &exhausted):
		w.fail(format, exhausted.Status, err.Error())
	default:
		// The call was stopped. Returning would send an empty or cut answer as if it
		// was complete.
		panic(http.ErrAbortHandler)
	}
}

// toolName maps a User-Agent to one of a few fixed names.
func toolName(agent string) string {
	agent = strings.ToLower(agent)
	for _, tool := range []struct{ prefix, name string }{
		{"claude-cli", "claude-code"}, {"codex", "codex"}, {"opencode", "opencode"}, {"d-router/", "d-router"},
	} {
		if strings.HasPrefix(agent, tool.prefix) {
			return tool.name
		}
	}
	return "other"
}

// drain reads what the tool still sends, up to a limit. Many clients see a reset
// connection instead of an answer that comes before the end of their request.
func (h *handler) drain(r *http.Request) { _, _ = io.CopyN(io.Discard, r.Body, h.limit) }
