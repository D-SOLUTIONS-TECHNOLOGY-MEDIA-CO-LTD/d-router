package router

import (
	"net/http"
	"regexp"
	"slices"
	"strings"

	"drouter/internal/provider"
	"drouter/internal/version"
)

// private lists the tool's headers that a provider must not get: credentials, what
// is about the connection to D-Router, and what the HTTP client sets itself. The
// body is sent uncompressed, whatever the tool did.
var private = []string{
	"Authorization", "X-Api-Key", "Api-Key", "X-Goog-Api-Key", "Cookie",
	"Host", "Content-Length", "Content-Encoding", "Accept-Encoding", "Origin", "Referer", "Forwarded",
	"Connection", "Keep-Alive", "Te", "Trailer", "Transfer-Encoding", "Upgrade", "Expect",
}

// credential matches header names that look like a secret of the user or a mark of a
// login. Custom headers for a gateway reach us too, from the shell or from project
// settings, and must not go on to a provider.
var credential = regexp.MustCompile(`(?i)auth|token|key|secret|cookie|session|password|credential|jwt`)

// upstreamHeader builds the header of a request. tool is the header of the tool if
// the provider speaks its format, and nil otherwise.
func upstreamHeader(d provider.Definition, key string, tool http.Header, stream bool) http.Header {
	h := forwarded(tool)
	h.Del(d.AuthHeader)

	own := http.Header{}
	d.Authorize(own, key)
	own.Set("Content-Type", "application/json")
	own.Set("Accept", "application/json")
	if stream {
		own.Set("Accept", "text/event-stream")
	}
	own.Set("User-Agent", version.UserAgent())
	for name, values := range own {
		// The tool's choice wins, for example of anthropic-version.
		if h.Get(name) == "" {
			h[name] = values
		}
	}
	return h
}

// forwarded returns the headers of the tool that a provider may see: all but the
// private ones, since tools send some that we do not know, such as beta flags.
func forwarded(tool http.Header) http.Header {
	hop := []string{}
	for name, values := range tool {
		if http.CanonicalHeaderKey(name) != "Connection" {
			continue
		}
		for _, value := range values {
			for listed := range strings.SplitSeq(value, ",") {
				hop = append(hop, http.CanonicalHeaderKey(strings.TrimSpace(listed)))
			}
		}
	}
	h := http.Header{}
	for name, values := range tool {
		name = http.CanonicalHeaderKey(name)
		if slices.Contains(private, name) || slices.Contains(hop, name) || credential.MatchString(name) ||
			strings.HasPrefix(name, "Proxy-") || strings.HasPrefix(name, "X-Forwarded-") {
			continue
		}
		h[name] = slices.Clone(values)
	}
	return h
}

// clientHeader is the header of an answer for the tool. Of the provider's own only
// the request ID is kept.
func clientHeader(upstream http.Header, contentType string) http.Header {
	h := http.Header{"Content-Type": {contentType}}
	for _, name := range []string{"X-Request-Id", "Request-Id"} {
		if id := upstream.Get(name); id != "" {
			h.Set(name, id)
		}
	}
	return h
}
