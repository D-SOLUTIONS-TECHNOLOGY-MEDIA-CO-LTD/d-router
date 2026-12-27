package router

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptrace"
	"sync"
	"time"
)

var errTimeout = errors.New("upstream timed out")

// phases limits each step until the response header on its own, so that a large
// request on a slow line does not look like a dead provider. The HTTP client reports
// the steps from several goroutines, and repeats them when it retries or follows a
// redirect.
type phases struct {
	limits limits
	timer  *time.Timer

	mu     sync.Mutex
	done   bool    // the header is there, or the request has failed
	upload *upload // the latest copy of the body
}

// next starts a step.
func (p *phases) next(limit time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.done {
		p.timer.Reset(limit)
	}
}

// wrote starts the wait for the header. A report about an earlier try, whose copy
// of the body has been replaced, is ignored, and so is a failed one: the client
// deals with it.
func (p *phases) wrote(info httptrace.WroteRequestInfo) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.done && info.Err == nil && p.upload.left == 0 {
		p.timer.Reset(p.limits.header)
	}
}

// finish stops the timer. From then on it belongs to the caller: a provider can
// answer before it has read the whole request, and the upload goes on.
func (p *phases) finish() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.done = true
	p.timer.Stop()
}

// newRequest builds a request. Without stepwise one limit covers all steps.
func (p *phases) newRequest(ctx context.Context, url string, body []byte, stepwise bool) (*http.Request, error) {
	if stepwise {
		ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
			GetConn:      func(string) { p.next(p.limits.connect) },
			GotConn:      func(httptrace.GotConnInfo) { p.next(p.limits.write) },
			WroteRequest: p.wrote,
		})
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, p.newUpload(body))
	if err != nil {
		return nil, err
	}
	req.ContentLength = int64(len(body))
	req.GetBody = func() (io.ReadCloser, error) { return p.newUpload(body), nil }
	return req, nil
}

// upload is a copy of the request body that knows how much is left.
type upload struct {
	phases *phases
	r      *bytes.Reader
	left   int // guarded by phases.mu
}

func (p *phases) newUpload(body []byte) *upload {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.upload = &upload{phases: p, r: bytes.NewReader(body), left: len(body)}
	return p.upload
}

func (u *upload) Read(b []byte) (int, error) {
	n, err := u.r.Read(b)
	u.phases.mu.Lock()
	defer u.phases.mu.Unlock()
	u.left -= n
	return n, err
}

func (u *upload) Close() error { return nil }

// idleReader runs the timer only while it waits for the upstream, so a slow tool
// does not count.
type idleReader struct {
	r     io.Reader
	timer *time.Timer
	limit time.Duration
}

func (r *idleReader) Read(p []byte) (int, error) {
	r.timer.Reset(r.limit)
	defer r.timer.Stop()
	return r.r.Read(p)
}
