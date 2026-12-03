package addon

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// ErrNoAPI is the error of Host.APIFor and of its transport when the core
// serves no API (before it is built, or in a test without one).
var ErrNoAPI = errors.New("addon: the core's API is not available")

// ErrNoLoopback is the error of Host.APIFor for an addon that is not granted
// the loopback, or a request it may not be bound to, and of its transport
// for a route outside the files or a round trip once the bound request
// ended.
var ErrNoLoopback = errors.New("addon: the API loopback is not available to this addon or request")

// errHandlerPanic ends the body of a round trip whose handler panicked: the
// reader gets an error, never a clean end of a truncated body.
var errHandlerPanic = errors.New("addon: the API's handler panicked")

// HandlerTransport returns an http.RoundTripper that serves each request
// with h in the same process, as Host.APIFor does with the core's handler.
// The response's body is streamed as h writes it (a download is never held
// in memory), and the round trip returns as soon as h has written its
// header or returned.
//
// The request is served in a fresh context that only carries the
// cancellation of the request's own: none of the values of the caller's
// context (its session, its router's state) reaches h, which reads the
// credentials of the request alone. A nil h answers every request with
// ErrNoAPI.
func HandlerTransport(h http.Handler) http.RoundTripper {
	return handlerTransport{h: h}
}

type handlerTransport struct{ h http.Handler }

func (t handlerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.h == nil {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, ErrNoAPI
	}
	ctx, cancel := context.WithCancel(context.Background())
	pr, pw := io.Pipe()
	// The end of the caller's context ends the served request and the
	// pipe: a handler blocked writing to a body nobody reads returns.
	stop := context.AfterFunc(req.Context(), func() {
		cancel()
		_ = pr.CloseWithError(req.Context().Err())
	})
	in := req.Clone(ctx)
	if in.Body == nil {
		in.Body = http.NoBody
	}
	if in.RequestURI == "" {
		in.RequestURI = in.URL.RequestURI()
	}
	w := &pipeWriter{header: http.Header{}, pw: pw, ready: make(chan struct{})}
	go func() {
		defer func() {
			// A RoundTripper closes the request's body, whatever happens.
			_ = in.Body.Close()
			if p := recover(); p != nil {
				w.WriteHeader(http.StatusInternalServerError)
				_ = pw.CloseWithError(errHandlerPanic)
				return
			}
			w.WriteHeader(http.StatusOK) // nothing written: an empty 200, as net/http does
			_ = pw.Close()
		}()
		t.h.ServeHTTP(w, in)
	}()
	select {
	case <-w.ready:
	case <-req.Context().Done():
		stop()
		cancel()
		_ = pr.CloseWithError(req.Context().Err())
		return nil, req.Context().Err()
	}
	resp := &http.Response{
		Status:        strconv.Itoa(w.code) + " " + http.StatusText(w.code),
		StatusCode:    w.code,
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        w.sent,
		Body:          &pipeBody{PipeReader: pr, done: func() { stop(); cancel() }},
		ContentLength: -1,
		Request:       req,
	}
	if n, err := strconv.ParseInt(w.sent.Get("Content-Length"), 10, 64); err == nil {
		resp.ContentLength = n
	}
	return resp, nil
}

// pipeWriter is the ResponseWriter of an in-process round trip: the header
// is frozen at WriteHeader (a copy, as net/http sends it), the body goes
// into the pipe.
type pipeWriter struct {
	mu     sync.Mutex
	header http.Header
	sent   http.Header
	code   int
	pw     *io.PipeWriter
	ready  chan struct{}
}

func (w *pipeWriter) Header() http.Header { return w.header }

func (w *pipeWriter) WriteHeader(code int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.sent != nil || code < 200 {
		return // only the first final status counts; 1xx are not passed on
	}
	w.code = code
	w.sent = w.header.Clone()
	close(w.ready)
}

func (w *pipeWriter) Write(b []byte) (int, error) {
	w.WriteHeader(http.StatusOK)
	return w.pw.Write(b)
}

// Flush is a no-op: every Write already reaches the reader.
func (w *pipeWriter) Flush() {}

// SetReadDeadline, SetWriteDeadline and EnableFullDuplex answer what
// http.ResponseController asks (tus does at each read): an in-process
// round trip has no connection, so there is no deadline to set, and its
// body and response are already read and written at once. The client's
// own connection keeps its deadlines, pushed by the addon while its bytes
// come. Without them, tus logged a warning for each read of the body.
func (w *pipeWriter) SetReadDeadline(time.Time) error  { return nil }
func (w *pipeWriter) SetWriteDeadline(time.Time) error { return nil }
func (w *pipeWriter) EnableFullDuplex() error          { return nil }

// pipeBody ends the served request's context when the caller closes the
// body, so a handler still writing stops.
type pipeBody struct {
	*io.PipeReader
	once sync.Once
	done func()
}

// Close ends the handler's context first, then the pipe: a handler whose
// write fails on the closed pipe then always finds its context cancelled
// (closing the pipe first let it see a live context, by chance).
func (b *pipeBody) Close() error {
	b.once.Do(b.done)
	return b.PipeReader.Close()
}
