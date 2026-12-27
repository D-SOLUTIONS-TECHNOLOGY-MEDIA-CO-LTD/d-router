package translate

import (
	"maps"
	"slices"

	"drouter/internal/sse"
)

// chainRequest translates a request to Chat and from there to the upstream format.
func chainRequest(toChat, fromChat requestConverter, body []byte, model string) (Result, error) {
	first, err := toChat(body, model)
	if err != nil {
		return Result{}, err
	}
	second, err := fromChat(first.Body, model)
	if err != nil {
		return Result{}, err
	}
	dropped := slices.Concat(first.Dropped, second.Dropped)
	slices.Sort(dropped)
	return Result{
		Body:    second.Body,
		Dropped: slices.Compact(dropped),
		Hints: Hints{
			CustomTools: merged(first.Hints.CustomTools, second.Hints.CustomTools),
			Namespaced:  merged(first.Hints.Namespaced, second.Hints.Namespaced),
		},
	}, nil
}

func merged[V any](a, b map[string]V) map[string]V {
	if a == nil {
		return b
	}
	out := maps.Clone(a)
	maps.Copy(out, b)
	return out
}

func chainResponse(toChat, fromChat responseConverter, body []byte, model string, h Hints) ([]byte, Usage, error) {
	chat, usage, err := toChat(body, model, h)
	if err != nil {
		return nil, Usage{}, err
	}
	out, _, err := fromChat(chat, model, h)
	if err != nil {
		return nil, Usage{}, err
	}
	return out, usage, nil
}

// chainedStream translates upstream events to Chat and those to the client format.
type chainedStream struct {
	first, second Stream
	content       bool
	failed        error
}

func (s *chainedStream) HasContent() bool { return s.content }
func (s *chainedStream) Usage() Usage     { return s.first.Usage() }

func (s *chainedStream) Push(e sse.Event) ([]sse.Event, error) {
	if s.failed != nil {
		return nil, s.failed
	}
	chat, err := s.first.Push(e)
	if err != nil {
		s.failed = err
		return nil, err
	}
	return s.forward(chat)
}

// forward passes Chat events on. Events produced before an error are not returned,
// so they do not count as content either.
func (s *chainedStream) forward(chat []sse.Event) ([]sse.Event, error) {
	var out []sse.Event
	for _, e := range chat {
		events, err := s.second.Push(e)
		if err != nil {
			s.failed = err
			return nil, err
		}
		out = append(out, events...)
	}
	s.content = s.second.HasContent()
	return out, nil
}

func (s *chainedStream) Finish(cause error) []sse.Event {
	if cause == nil {
		cause = s.failed
	}
	var out []sse.Event
	if cause == nil {
		// The end of the first stream may be a normal one or an error event, which
		// the second one reports as an error.
		out, cause = s.forward(s.first.Finish(nil))
	}
	last := s.second.Finish(cause)
	if cause == nil {
		s.content = s.second.HasContent()
	}
	return append(out, last...)
}
