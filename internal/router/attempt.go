package router

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"

	"drouter/internal/config"
	"drouter/internal/provider"
	"drouter/internal/secrets"
	"drouter/internal/sse"
	"drouter/internal/translate"
)

const maxErrorBody = 64 << 10

// attempt is one call to one entry.
type attempt struct {
	router *Router
	call   Call
	sink   Sink
	ref    config.ModelRef

	key      string
	upstream provider.Format
	hints    translate.Hints
	dropped  []string
	header   http.Header // of the upstream response

	started bool // the sink was started
	usage   translate.Usage
}

// run answers the call. A failure is the entry's fault; an error is not and ends
// the call.
func (a *attempt) run(ctx context.Context, settings config.Settings) (*failure, error) {
	configured, def, failed := lookup(settings, a.ref.Provider)
	if failed != nil {
		return failed, nil
	}
	upstream, ok := chooseFormat(def, a.call.Client, a.ref.Model)
	if !ok {
		return &failure{reason: "format not supported"}, nil
	}
	a.upstream = upstream
	translated, err := translate.Request(a.call.Client, upstream, a.call.Body, a.ref.Model)
	if errors.Is(err, translate.ErrInvalid) {
		return nil, err
	}
	if err != nil {
		return &failure{reason: "format not supported"}, nil
	}
	a.hints, a.dropped = translated.Hints, translated.Dropped
	if a.key, failed = a.router.key(configured); failed != nil {
		return failed, nil
	}

	body := translated.Body
	if upstream == provider.Chat {
		// The newer models of OpenAI refuse max_tokens; others know only that.
		if configured.Preset == "openai" {
			body = translate.RenameMaxTokens(body)
		}
		if a.router.deps.Reasoning != nil {
			body = a.router.deps.Reasoning.Restore(a.ref.Provider, body)
		}
		if configured.Preset == "deepseek" {
			body = translate.BlankReasoning(body)
		}
	}
	var toolHeader http.Header
	if upstream == a.call.Client {
		toolHeader = a.call.Header
	}
	return a.send(ctx, def.Endpoints[upstream], upstreamHeader(def, a.key, toolHeader, a.call.Stream), body)
}

func lookup(settings config.Settings, id string) (config.Provider, provider.Definition, *failure) {
	i := slices.IndexFunc(settings.Providers, func(p config.Provider) bool { return p.ID == id })
	if i < 0 {
		return config.Provider{}, provider.Definition{}, &failure{reason: "provider not set up"}
	}
	def, err := provider.Resolve(settings.Providers[i])
	if err != nil {
		return config.Provider{}, provider.Definition{}, &failure{reason: "provider not set up"}
	}
	return settings.Providers[i], def, nil
}

// chooseFormat prefers the client's own format, which needs no translation.
func chooseFormat(d provider.Definition, client provider.Format, model string) (provider.Format, bool) {
	for _, f := range []provider.Format{client, provider.Chat, provider.Messages} {
		if d.Speaks(f, model) {
			return f, true
		}
	}
	return "", false
}

// key returns the API key of a provider. It is empty for a local server that needs
// none.
func (r *Router) key(p config.Provider) (string, *failure) {
	read := r.deps.Key
	if read == nil {
		read = func(p config.Provider) (string, error) { return r.deps.Secrets.Get(secrets.ProviderKey(p.ID)) }
	}
	key, err := read(p)
	if errors.Is(err, ErrProviderChanged) {
		return "", &failure{reason: "provider was changed"}
	}
	if errors.Is(err, secrets.ErrNotFound) {
		return "", &failure{reason: "no API key", state: StateCheckKey}
	}
	if err != nil {
		return "", &failure{reason: "API key cannot be read"}
	}
	key = provider.NormalizeKey(key)
	if strings.ContainsFunc(key, unicode.IsControl) { // cannot be sent
		return "", badKey(0)
	}
	return key, nil
}

// send makes the request and passes the answer on. parent is the context of the
// call; the one of the request also ends when the upstream is too slow.
func (a *attempt) send(parent context.Context, url string, h http.Header, body []byte) (*failure, error) {
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	limits := a.router.limits
	limit := limits.total
	if a.call.Stream {
		limit = limits.connect
	}
	timer := time.AfterFunc(limit, func() { cancel(errTimeout) })
	p := &phases{limits: limits, timer: timer}
	defer p.finish()

	req, err := p.newRequest(ctx, url, body, a.call.Stream)
	if err != nil {
		return &failure{reason: "provider not set up"}, nil
	}
	req.Header = h
	resp, err := a.router.client.Do(req)
	if err != nil {
		return lost(parent, ctx, 0)
	}
	defer resp.Body.Close()
	a.header = resp.Header

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		if f := statusFailure(resp.StatusCode, resp.Header, a.router.deps.Now()); f != nil {
			return unlessStopped(parent, f)
		}
		p.finish()
		timer.Reset(limits.header)
		// A part of the body, or none, is enough: the status tells the rest.
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
		reported := provider.ParseAPIError(raw)
		if resp.StatusCode == http.StatusBadRequest && reported.BadKey() {
			return unlessStopped(parent, badKey(resp.StatusCode))
		}
		return unlessStopped(parent, a.rejection(resp.StatusCode, resp.StatusCode, reported))
	}
	if a.call.Stream {
		p.finish()
		return a.stream(parent, ctx, &idleReader{resp.Body, timer, limits.idle})
	}
	return a.whole(parent, ctx, resp.Body)
}

// unlessStopped returns f, or the error of the call if that was cancelled: then the
// failure is not the entry's.
func unlessStopped(parent context.Context, f *failure) (*failure, error) {
	if err := parent.Err(); err != nil {
		return nil, err
	}
	return f, nil
}

// lost is the result when the upstream cannot be reached or stops answering.
func lost(parent, ctx context.Context, status int) (*failure, error) {
	f := broken(status, "connection failed")
	if errors.Is(context.Cause(ctx), errTimeout) {
		f.reason, f.timeout = "timed out", true
	}
	return unlessStopped(parent, f)
}

// whole passes on a response that is not a stream.
func (a *attempt) whole(parent, ctx context.Context, r io.Reader) (*failure, error) {
	limit := a.router.limits.body
	raw, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return lost(parent, ctx, http.StatusOK)
	}
	if int64(len(raw)) > limit {
		return broken(http.StatusOK, "response too large"), nil
	}
	body, usage, err := translate.Response(a.upstream, a.call.Client, raw, a.call.Model, a.hints)
	if err != nil {
		return unlessStopped(parent, a.badReply(raw))
	}
	a.usage = usage
	if a.router.deps.Reasoning != nil && a.upstream == provider.Chat {
		var reply struct {
			Choices []struct {
				Message json.RawMessage `json:"message"`
			} `json:"choices"`
		}
		if json.Unmarshal(raw, &reply) == nil && len(reply.Choices) > 0 {
			a.router.deps.Reasoning.Capture(a.ref.Provider, reply.Choices[0].Message)
		}
	}
	if err := parent.Err(); err != nil {
		return nil, err
	}
	a.start("application/json")
	return nil, a.sink.Body(body)
}

func (a *attempt) start(contentType string) {
	a.started = true
	a.sink.Start(http.StatusOK, clientHeader(a.header, contentType))
}

// stream passes on a streamed response. Events are held until there is content, so
// that until then another entry can take over unseen.
func (a *attempt) stream(parent, ctx context.Context, r io.Reader) (*failure, error) {
	events := sse.NewReader(r)
	out := translate.NewStream(a.upstream, a.call.Client, a.call.Model, a.hints)
	defer func() { a.usage = out.Usage() }()
	var watcher *translate.Watcher
	if a.router.deps.Reasoning != nil && a.upstream == provider.Chat {
		watcher = a.router.deps.Reasoning.Watch(a.ref.Provider)
	}

	var held []sse.Event
	for {
		event, err := events.Next()
		if err != nil && err != io.EOF {
			failed, stopped := lost(parent, ctx, http.StatusOK)
			if stopped != nil {
				return nil, stopped
			}
			if errors.Is(err, sse.ErrTooLong) {
				failed.reason = "unreadable response"
			}
			return a.interrupt(parent, failed, out.Finish(err))
		}
		if err == nil {
			if watcher != nil {
				watcher.Push(event)
			}
			translated, err := out.Push(event)
			if err != nil {
				return a.interrupt(parent, a.badReply(event.Data), out.Finish(err))
			}
			held = append(held, translated...)
		}

		// The connection may stay open after the last event, and a tool may leave as
		// soon as it has it. So the end is settled before that event is sent.
		if err == io.EOF || endsStream(a.upstream, event) {
			last := out.Finish(nil)
			if hasError(a.call.Client, last) {
				failed := broken(http.StatusOK, "response incomplete")
				return a.interrupt(parent, failed, append(held, last...))
			}
			if watcher != nil {
				watcher.Finish()
			}
			return nil, a.emit(parent, append(held, last...))
		}
		if a.started || out.HasContent() {
			if err := a.emit(parent, held); err != nil {
				return nil, err
			}
			held = nil
		}
	}
}

// emit sends events to the tool, starting the answer if needed.
func (a *attempt) emit(ctx context.Context, events []sse.Event) error {
	for _, e := range events {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !a.started {
			a.start("text/event-stream")
		}
		if err := a.sink.Event(e); err != nil {
			return err
		}
	}
	return nil
}

// interrupt ends a stream that broke. Before any content the next entry can take
// over; after it the tool gets the events that end the stream with an error.
func (a *attempt) interrupt(parent context.Context, f *failure, last []sse.Event) (*failure, error) {
	if a.started {
		f.final = fmt.Errorf("%w: %s", ErrInterrupted, f.reason)
		if err := a.emit(parent, last); err != nil {
			return nil, err
		}
	}
	return unlessStopped(parent, f)
}

// endsStream reports whether e is the last event of a complete stream.
func endsStream(f provider.Format, e sse.Event) bool {
	if f == provider.Chat {
		return string(e.Data) == "[DONE]"
	}
	var head struct {
		Type string `json:"type"`
	}
	_ = json.Unmarshal(e.Data, &head)
	if head.Type == "" {
		head.Type = e.Name
	}
	if f == provider.Messages {
		return head.Type == "message_stop"
	}
	return head.Type == "response.completed" || head.Type == "response.incomplete"
}

// hasError reports whether events in the format of the client contain an error.
func hasError(client provider.Format, events []sse.Event) bool {
	check := translate.NewStream(client, client, "", translate.Hints{})
	for _, e := range events {
		if _, err := check.Push(e); err != nil {
			return true
		}
	}
	return false
}
