package server

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"drouter/internal/provider"
)

type toolRequest struct {
	body   []byte // uncompressed JSON
	model  string
	stream bool
}

// read returns the request, or answers with an error that does not quote it.
func (h *handler) read(w *reply, r *http.Request, format provider.Format) (toolRequest, bool) {
	fail := func(status int, message string) (toolRequest, bool) {
		h.drain(r)
		w.fail(format, status, message)
		return toolRequest{}, false
	}
	encoding := strings.Join(r.Header.Values("Content-Encoding"), ",")
	compressed := strings.EqualFold(encoding, "gzip")
	if !compressed && encoding != "" && !strings.EqualFold(encoding, "identity") {
		return fail(http.StatusUnsupportedMediaType, "D-Router can only read requests that are not compressed or use gzip")
	}
	body, err := h.readBody(r, compressed)
	if tooLarge := (*http.MaxBytesError)(nil); errors.As(err, &tooLarge) {
		return fail(http.StatusRequestEntityTooLarge, fmt.Sprintf("the request is larger than %d MiB", maxBody>>20))
	}
	if err != nil {
		return fail(http.StatusBadRequest, "the request body could not be read")
	}

	// A map, as the names must match exactly.
	var members map[string]json.RawMessage
	if json.Unmarshal(body, &members) != nil || members == nil {
		return fail(http.StatusBadRequest, "the request body is not a JSON object")
	}
	req := toolRequest{body: body}
	if json.Unmarshal(members["model"], &req.model) != nil || req.model == "" {
		return fail(http.StatusBadRequest, "model is required and must be a string")
	}
	if stream := members["stream"]; stream != nil && json.Unmarshal(stream, &req.stream) != nil {
		return fail(http.StatusBadRequest, "stream must be true or false")
	}
	return req, true
}

func (h *handler) readBody(r *http.Request, compressed bool) ([]byte, error) {
	limited := http.MaxBytesReader(nil, r.Body, h.limit)
	if !compressed {
		var b bytes.Buffer
		if r.ContentLength > 0 && r.ContentLength <= h.limit {
			b.Grow(int(r.ContentLength) + bytes.MinRead) // saves copies of large images
		}
		_, err := b.ReadFrom(limited)
		return b.Bytes(), err
	}
	z, err := gzip.NewReader(limited)
	if err != nil {
		return nil, err
	}
	return io.ReadAll(http.MaxBytesReader(nil, z, h.limit))
}
