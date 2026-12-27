package server

import (
	"encoding/json"
	"maps"
	"net/http"

	"drouter/internal/config"
	"drouter/internal/provider"
	"drouter/internal/sse"
	"drouter/internal/translate"
)

// reply remembers whether the answer was started.
type reply struct {
	http.ResponseWriter
	started bool
}

func (w *reply) WriteHeader(status int) {
	w.started = true
	w.ResponseWriter.WriteHeader(status)
}

func (w *reply) Write(b []byte) (int, error) {
	w.started = true
	return w.ResponseWriter.Write(b)
}

// Unwrap is for http.ResponseController.
func (w *reply) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *reply) json(status int, body []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(body) // fails only if the tool has left
}

// fail answers with an error in the format of the API.
func (w *reply) fail(format provider.Format, status int, message string) {
	w.json(status, translate.ErrorBody(format, status, message))
}

// sink passes the answer of the router to the tool.
type sink struct {
	*reply
	control *http.ResponseController
}

func (s *sink) Start(status int, h http.Header) {
	maps.Copy(s.Header(), h)
	if h.Get("Content-Type") == "text/event-stream" {
		s.Header().Set("Cache-Control", "no-cache")
	}
	s.WriteHeader(status)
}

func (s *sink) Event(e sse.Event) error {
	if err := sse.Write(s, e); err != nil {
		return err
	}
	return s.control.Flush()
}

func (s *sink) Body(b []byte) error {
	_, err := s.Write(b)
	return err
}

// models lists the names a tool can ask for.
func (h *handler) models(w *reply, r *http.Request, _ provider.Format) {
	settings := h.Settings()
	ids, owners := []string{"main", "fast"}, []string{"d-router", "d-router"}
	seen := map[config.ModelRef]bool{}
	for _, list := range [][]config.ModelRef{settings.Main, settings.Fast, settings.Extra} {
		for _, ref := range list {
			if !seen[ref] {
				seen[ref] = true
				ids, owners = append(ids, ref.String()), append(owners, ref.Provider)
			}
		}
	}

	anthropic := r.Header.Get("Anthropic-Version") != ""
	data := make([]map[string]any, len(ids))
	for i, id := range ids {
		if anthropic {
			data[i] = map[string]any{"type": "model", "id": id, "display_name": id, "created_at": "1970-01-01T00:00:00Z"}
		} else {
			data[i] = map[string]any{"object": "model", "id": id, "created": 0, "owned_by": owners[i]}
		}
	}
	list := map[string]any{"object": "list", "data": data}
	if anthropic {
		list = map[string]any{"data": data, "has_more": false, "first_id": ids[0], "last_id": ids[len(ids)-1]}
	}
	body, _ := json.Marshal(list) // strings and numbers, cannot fail
	w.json(http.StatusOK, body)
}
