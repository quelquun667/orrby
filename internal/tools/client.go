package tools

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// The client is Orrby's side: it hands a file to the Tools service (the
// orrby-tools container) by a token URL on Orrby's internal listener, or,
// without Docker, runs the Tools server above inside Orrby with the ffmpeg of
// the machine (ORRBY_FFMPEG), the same checks, and resource limits on each
// program. Either way ffmpeg reads the file only through that URL.

const (
	// clientTimeout bounds one call: the service's own deadline (30 s by
	// default) and the time to send the answer.
	clientTimeout = 45 * time.Second
	// checkTimeout bounds a health check (Check).
	checkTimeout = 15 * time.Second
	// freshOK and freshFailed are how long Available trusts the last check.
	freshOK     = time.Minute
	freshFailed = 10 * time.Second
	// localHost names the in-process server in its URLs (never resolved).
	localHost = "tools.local"
	// sampleSeconds is the duration of the sample video.
	sampleSeconds = 1.0
	// convertIdle is how long a conversion's stream may stay silent: the
	// service sends its progress twice a second, so a silent service is
	// stuck, and the job and its heavy slot are given back.
	convertIdle = 2 * time.Minute
)

// sampleVideo is a 1-second MP4 (64x48, 2 KB) whose index sits at the end,
// so reading it takes several Range requests, like a real video. Check has it
// probed through the whole path: token, internal listener, Tools, ffprobe.
//
//go:embed sample.mp4
var sampleVideo []byte

// Sample returns a reader of the sample video, for the internal listener.
func Sample() *bytes.Reader { return bytes.NewReader(sampleVideo) }

// ErrNotConfigured is returned when Orrby has neither the Tools service nor
// a local ffmpeg.
var ErrNotConfigured = errors.New("tools: no Tools service (ORRBY_TOOLS_LISTEN) and no local ffmpeg (ORRBY_FFMPEG)")

// Error is a refusal of the Tools service, with its stable code ("busy",
// "timeout", "too_large", "unreadable", "url_not_allowed", ...).
type Error struct {
	Status  int
	Code    string
	Message string
}

func (e *Error) Error() string {
	return fmt.Sprintf("tools: %s (%d): %s", e.Code, e.Status, e.Message)
}

// PosterOptions are the options of a poster.
type PosterOptions struct {
	// At is the position in seconds; nil: a tenth of the duration.
	At *float64
	// Width caps the width in pixels (0: 640); never enlarged.
	Width int
}

// Client calls the Tools service, or the local one. A nil *Client is a
// client of nothing: Available is false and every job is ErrNotConfigured.
type Client struct {
	base     string // the service, without a trailing slash
	blobBase string // the internal listener as the service reaches it
	secret   string // the shared secret of the service ("" in Orrby)
	http     *http.Client
	// long has no overall timeout: a conversion streams for as long as it
	// runs, bounded by its context and the service's deadline.
	long *http.Client
	// convertIdle and convertLimit bound a conversion: the silence between
	// two frames and the whole call (convertIdle and ConvertTokenTTL;
	// tests shorten them).
	convertIdle, convertLimit time.Duration
	tokens                    *Tokens
	logger                    *slog.Logger
	now                       func() time.Time
	// remote: the service is a container of its own (NewClient), not the
	// server that runs inside Orrby (NewLocalClient).
	remote bool

	mu       sync.Mutex
	checked  time.Time
	ok       bool
	checking chan struct{}
}

// ClientConfig configures NewClient and NewLocalClient.
type ClientConfig struct {
	// ServiceURL is the Tools service ("http://orrby-tools:8081"). Unused by
	// NewLocalClient.
	ServiceURL string
	// BlobBase is Orrby's internal listener as the service reaches it:
	// "http://" and the host:port of ORRBY_TOOLS_LISTEN.
	BlobBase string
	// Secret is the shared secret of the Tools service (WriteSecret), sent
	// with every job. Unused by NewLocalClient.
	Secret string
	Logger *slog.Logger
	// Now is the clock of the tokens and of the health checks (time.Now).
	Now func() time.Time
}

// NewClient returns the client of the Tools service at cfg.ServiceURL.
func NewClient(cfg ClientConfig) (*Client, error) {
	u, err := url.Parse(cfg.ServiceURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return nil, fmt.Errorf("tools: the service URL must be an http URL, got %q", cfg.ServiceURL)
	}
	transport := &http.Transport{
		// Never through a proxy of the environment: the service is on the
		// internal network.
		Proxy:                 nil,
		DialContext:           (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
		ResponseHeaderTimeout: clientTimeout,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       time.Minute,
	}
	c, err := newClient(cfg, strings.TrimSuffix(cfg.ServiceURL, "/"), transport)
	if err != nil {
		return nil, err
	}
	c.remote = true
	return c, nil
}

// Remote reports whether the Tools service is a container of its own, which
// the administrator started and can stop, and not the one that runs inside
// Orrby (ORRBY_FFMPEG). False for a nil client.
func (c *Client) Remote() bool { return c != nil && c.remote }

// NewLocalClient runs a Tools server inside Orrby with local (its programs,
// limits, deadline and slots) and returns its client. Its allow list is set
// to the host:port of cfg.BlobBase, the internal listener on the loopback.
func NewLocalClient(cfg ClientConfig, local Config) (*Client, error) {
	u, err := url.Parse(cfg.BlobBase)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("tools: bad internal listener URL %q", cfg.BlobBase)
	}
	local.Allow = []string{u.Host}
	if local.Logger == nil {
		local.Logger = cfg.Logger
	}
	srv, err := New(local)
	if err != nil {
		return nil, err
	}
	cfg.Secret = ""
	return newClient(cfg, "http://"+localHost, streamTransport{srv.Handler()})
}

func newClient(cfg ClientConfig, base string, rt http.RoundTripper) (*Client, error) {
	u, err := url.Parse(cfg.BlobBase)
	if err != nil || u.Scheme != "http" || u.Host == "" || u.Path != "" || u.User != nil {
		return nil, fmt.Errorf("tools: the internal listener URL must be http://host:port, got %q", cfg.BlobBase)
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Client{
		base: base, blobBase: cfg.BlobBase, secret: cfg.Secret,
		http:        &http.Client{Transport: rt, Timeout: clientTimeout, CheckRedirect: noRedirect},
		long:        &http.Client{Transport: rt, CheckRedirect: noRedirect},
		convertIdle: convertIdle, convertLimit: ConvertTokenTTL,
		tokens: NewTokens(cfg.Now), logger: cfg.Logger, now: cfg.Now,
	}, nil
}

func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// streamTransport answers a request with an in-process handler, streaming
// its answer: the request returns once the handler wrote its header, and the
// body reads what it writes next (a conversion's frames). Closing the body
// fails the handler's next write, which stops its job; so does the end of
// the request's context, which also unblocks a read of the body.
type streamTransport struct{ h http.Handler }

func (t streamTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	pr, pw := io.Pipe()
	sw := &streamWriter{header: http.Header{}, pw: pw, ready: make(chan struct{})}
	go func() {
		defer func() {
			if v := recover(); v != nil {
				_ = pw.CloseWithError(fmt.Errorf("tools: handler panic: %v", v))
				sw.WriteHeader(http.StatusInternalServerError)
				return
			}
			sw.WriteHeader(http.StatusOK)
			_ = pw.Close()
		}()
		t.h.ServeHTTP(sw, r)
	}()
	select {
	case <-sw.ready:
	case <-r.Context().Done():
		_ = pr.CloseWithError(r.Context().Err())
		return nil, r.Context().Err()
	}
	context.AfterFunc(r.Context(), func() { _ = pr.CloseWithError(r.Context().Err()) })
	return &http.Response{
		Status: http.StatusText(sw.status), StatusCode: sw.status, Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header: sw.sent, Body: pr, ContentLength: -1, Request: r,
	}, nil
}

// streamWriter is the http.ResponseWriter of streamTransport.
type streamWriter struct {
	header, sent http.Header
	status       int
	pw           *io.PipeWriter
	once         sync.Once
	ready        chan struct{}
}

func (w *streamWriter) Header() http.Header { return w.header }

func (w *streamWriter) WriteHeader(code int) {
	w.once.Do(func() {
		w.status, w.sent = code, w.header.Clone()
		close(w.ready)
	})
}

func (w *streamWriter) Write(p []byte) (int, error) {
	w.WriteHeader(http.StatusOK)
	return w.pw.Write(p)
}

// Flush is a no-op: every Write reaches the reader.
func (w *streamWriter) Flush() {}

// Tokens are the client's job tokens, which the internal listener checks.
func (c *Client) Tokens() *Tokens {
	if c == nil {
		return nil
	}
	return c.tokens
}

// Probe probes the file g opens. Its token lives only for the call.
func (c *Client) Probe(ctx context.Context, g Grant) (Probe, error) {
	var p Probe
	err := c.job(ctx, g, "/v1/probe", request{}, TokenTTL, false, func(body io.Reader) error {
		return json.NewDecoder(io.LimitReader(body, maxProbeBytes)).Decode(&p)
	})
	return p, err
}

// Poster returns one JPEG frame of the file g opens. Its token lives only
// for the call.
func (c *Client) Poster(ctx context.Context, g Grant, o PosterOptions) ([]byte, error) {
	var img []byte
	err := c.job(ctx, g, "/v1/poster", request{At: o.At, Width: o.Width}, TokenTTL, false, func(body io.Reader) error {
		b, err := io.ReadAll(io.LimitReader(body, maxPosterBytes+1))
		if err == nil && len(b) > maxPosterBytes {
			err = fmt.Errorf("tools: the poster is larger than %d bytes", maxPosterBytes)
		}
		img = b
		return err
	})
	return img, err
}

// job issues a token for g valid ttl, posts req with its URL to route by
// the long client when long, reads the answer with read, and revokes the token whatever happened.
func (c *Client) job(ctx context.Context, g Grant, route string, req request, ttl time.Duration, long bool, read func(io.Reader) error) error {
	if c == nil {
		return ErrNotConfigured
	}
	hc := c.http
	if long {
		hc = c.long
	}
	token, revoke, err := c.tokens.IssueFor(g, ttl)
	if err != nil {
		return err
	}
	defer revoke()
	req.URL = c.blobBase + BlobPath + token
	body, err := json.Marshal(req)
	if err != nil {
		return err
	}
	hr, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+route, bytes.NewReader(body))
	if err != nil {
		return err
	}
	hr.Header.Set("Content-Type", "application/json")
	if c.secret != "" {
		hr.Header.Set("Authorization", "Bearer "+c.secret)
	}
	resp, err := hc.Do(hr)
	if err != nil {
		// The error names the service, not the token (it is in the body).
		return fmt.Errorf("tools: call %s: %w", route, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		var e struct{ Error, Message string }
		_ = json.NewDecoder(io.LimitReader(resp.Body, 4<<10)).Decode(&e)
		if e.Error == "" {
			e.Error = "http_" + fmt.Sprint(resp.StatusCode)
		}
		return &Error{Status: resp.StatusCode, Code: e.Error, Message: Redact(e.Message)}
	}
	return read(resp.Body)
}

// Health asks the service whether it runs (GET /healthz).
func (c *Client) Health(ctx context.Context) error {
	if c == nil {
		return ErrNotConfigured
	}
	hr, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/healthz", http.NoBody)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(hr)
	if err != nil {
		return fmt.Errorf("tools: health: %w", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		return fmt.Errorf("tools: health: status %d", resp.StatusCode)
	}
	return nil
}

// Check proves the whole path: the service answers, and it reads the sample
// video through a token on the internal listener (several Range requests)
// and finds its duration. A busy service counts as working.
func (c *Client) Check(ctx context.Context) error {
	if err := c.Health(ctx); err != nil {
		return err
	}
	p, err := c.Probe(ctx, Grant{Sample: true})
	var te *Error
	if errors.As(err, &te) && te.Code == "busy" {
		return nil
	}
	if err != nil {
		return err
	}
	if p.Duration == nil || math.Abs(*p.Duration-sampleSeconds) > 0.1 {
		return fmt.Errorf("tools: the sample video was misread (duration %v)", p.Duration)
	}
	return nil
}

// CachePlan is what a call that must not wait for a health check does with
// the last answer: PlanCached decides it.
type CachePlan struct {
	// Answer is the last answer, kept whatever its age.
	Answer bool
	// Start: the answer is stale and no check runs, so one starts now.
	Start bool
	// Checking: a check runs, or starts now, so the answer may change.
	Checking bool
}

// PlanCached decides, from the time of the last check (zero: none yet), its
// answer ok and whether a check runs (running), what a call that must not
// wait does. At most one check runs: a stale answer starts one only when
// none runs.
func PlanCached(checked, now time.Time, ok, running bool) CachePlan {
	fresh := freshFailed
	if ok {
		fresh = freshOK
	}
	stale := checked.IsZero() || now.Sub(checked) >= fresh
	return CachePlan{Answer: ok, Start: stale && !running, Checking: stale || running}
}

// Status is the last answer of Available, without waiting for a check, and
// whether a check runs for the next call (#344): a request that only reports
// the state (the Components page, a change of the components, `orrby
// install`) must not wait for a health check, which can take seconds when the
// Tools container is absent (the DNS lookup of its name times out). When the
// answer is stale, or none was learnt yet (false until the check that runs at
// boot ends), one check runs in the background, never two.
func (c *Client) Status() (available, checking bool) {
	if c == nil {
		return false, false
	}
	c.mu.Lock()
	plan := PlanCached(c.checked, c.now(), c.ok, c.checking != nil)
	var ch chan struct{}
	was, first := c.ok, c.checked.IsZero()
	if plan.Start {
		ch = make(chan struct{})
		c.checking = ch
	}
	c.mu.Unlock()
	if ch != nil {
		go c.runCheck(context.Background(), ch, was, first)
	}
	return plan.Answer, plan.Checking
}

// AnswerKnown decides whether an answer of the Tools service has been learnt,
// from the time of the last check that ended (zero: none yet). A check that
// ended with a failure is an answer too ("not there"); a check its caller
// left before the end teaches nothing and leaves checked as it was. Once
// true it stays true: a new check runs with the last answer kept.
func AnswerKnown(checked time.Time) bool { return !checked.IsZero() }

// Answered reports whether a check of the service has ended since Orrby
// started (#160): the answer Status gives is then a real one, kept while
// the next check runs, and not the "unavailable" of a server that never
// asked yet. False for a nil client.
func (c *Client) Answered() bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return AnswerKnown(c.checked)
}

// Cached is Status without the "checking" half.
func (c *Client) Cached() bool {
	ok, _ := c.Status()
	return ok
}

// Available reports whether jobs can run: the last Check, run again when it
// is older than a minute (ten seconds after a failure). Callers that arrive
// during a check wait for it. A change is logged.
func (c *Client) Available(ctx context.Context) bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	if !c.checked.IsZero() {
		fresh := freshFailed
		if c.ok {
			fresh = freshOK
		}
		if c.now().Sub(c.checked) < fresh {
			ok := c.ok
			c.mu.Unlock()
			return ok
		}
	}
	if ch := c.checking; ch != nil {
		c.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return false
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.ok
	}
	ch := make(chan struct{})
	c.checking = ch
	was, first := c.ok, c.checked.IsZero()
	c.mu.Unlock()
	return c.runCheck(ctx, ch, was, first)
}

// runCheck runs the check that Available or Status registered as c.checking
// (ch), logs a change, keeps the answer, and wakes those that wait for it.
//
// Whatever happens (a panic in the check included, which a handler's
// recover would otherwise turn into a "checking" that never ends), c.checking
// is cleared and ch is closed, so the next call starts a new check.
func (c *Client) runCheck(ctx context.Context, ch chan struct{}, was, first bool) bool {
	settled := false
	defer func() {
		if settled {
			return
		}
		c.mu.Lock()
		c.checking = nil
		c.mu.Unlock()
		close(ch)
	}()
	cctx, cancel := context.WithTimeout(ctx, checkTimeout)
	err := c.Check(cctx)
	cancel()
	if ctx.Err() != nil {
		// The caller left (a stop): nothing was learnt about the service.
		settled = true
		c.mu.Lock()
		c.checking = nil
		c.mu.Unlock()
		close(ch)
		return false
	}
	var te *Error
	switch {
	case errors.As(err, &te) && te.Status == http.StatusUnauthorized && (first || was):
		// An installation whose Compose file predates the tools-secret
		// volume, or a Tools container not recreated since.
		c.logger.Error("tools: the Tools service refuses Orrby's shared secret: video previews wait for it; both containers must mount the tools-secret volume (docs/upgrade.md)",
			"code", te.Code, "error", Redact(err.Error()))
	case err != nil && first:
		// At boot: the Tools container is off by default.
		c.logger.Info("tools: the Tools service does not answer: video previews wait for it (docker compose --profile outils up -d)",
			"error", Redact(err.Error()))
	case err != nil && was:
		c.logger.Warn("tools: the Tools service cannot run jobs any more: video previews wait for it",
			"error", Redact(err.Error()))
	case err == nil && (!was || first):
		c.logger.Info("tools: the Tools service is ready (the sample video was read through a job token)")
	}
	c.mu.Lock()
	c.ok, c.checked, c.checking = err == nil, c.now(), nil
	c.mu.Unlock()
	settled = true
	close(ch)
	return err == nil
}
