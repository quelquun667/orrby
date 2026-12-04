package update

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quelquun667/orrby/internal/db/store"
)

// LatestURL is the one address Orrby asks. A constant: no setting nor
// environment variable changes it; the tests build their checker with their
// own server (newChecker).
const LatestURL = "https://api.github.com/repos/quelquun667/orrby/releases/latest"

// The keys of the settings table.
const (
	// SettingEnabled is the switch: "false" turns the check off; missing or
	// anything else is on (on by default, owner's decision, 2026-12-04).
	SettingEnabled = "update_check"
	// SettingState is the kept State, as JSON.
	SettingState = "update_check_state"
)

const (
	// requestTimeout bounds a whole request, the body read included.
	requestTimeout = 10 * time.Second
	// maxBody is the most of GitHub's answer read (1 MiB).
	maxBody = 1 << 20
	// maxRedirects: GitHub may answer a moved repository with a redirect,
	// always on its own host.
	maxRedirects = 3
	// The random shift added to each planned request, so that servers
	// started together do not all ask at the same second.
	jitterFirst = 30 * time.Second
	jitterDaily = 30 * time.Minute
)

// The codes of a failed request, kept in State.Error.
const (
	ErrNetwork  = "network"          // no answer (DNS, refused, TLS...)
	ErrTimeout  = "timeout"          // no full answer within 10 s
	ErrRedirect = "redirect"         // a redirect to another host, refused
	ErrStatus   = "status"           // an HTTP status other than 200
	ErrTooLarge = "too_large"        // an answer over 1 MiB
	ErrInvalid  = "invalid_response" // not JSON, or tag_name not vX.Y.Z
)

// State is what the last requests left, kept in the settings table so that
// a restart neither asks again before its time nor forgets the answer.
type State struct {
	// Latest is the latest release, "X.Y.Z" ("" before the first success).
	Latest string `json:"latest,omitempty"`
	// CheckedAt is the last request that succeeded.
	CheckedAt time.Time `json:"checkedAt,omitzero"`
	// AttemptAt is the last request, failed or not.
	AttemptAt time.Time `json:"attemptAt,omitzero"`
	// Error is the code of the last request when it failed, else "".
	Error string `json:"error,omitempty"`
	// Status is the HTTP status of an ErrStatus failure.
	Status int `json:"status,omitempty"`
}

// Settings reads and writes the settings table (*store.Queries).
type Settings interface {
	GetSetting(ctx context.Context, key string) (string, error)
	SetSetting(ctx context.Context, arg store.SetSettingParams) error
}

// Read returns the switch and the kept state. A state that does not decode
// reads as empty (the next request writes it again).
func Read(ctx context.Context, s Settings) (enabled bool, st State, err error) {
	v, err := s.GetSetting(ctx, SettingEnabled)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		enabled = true
	case err != nil:
		return false, State{}, err
	default:
		enabled = v != "false"
	}
	raw, err := s.GetSetting(ctx, SettingState)
	if errors.Is(err, sql.ErrNoRows) {
		return enabled, State{}, nil
	}
	if err != nil {
		return false, State{}, err
	}
	if json.Unmarshal([]byte(raw), &st) != nil {
		st = State{}
	}
	return enabled, st, nil
}

// Checker asks for the latest release on its calendar (Run).
type Checker struct {
	settings Settings
	logger   *slog.Logger
	url      string
	client   *http.Client
	timeout  time.Duration
	now      func() time.Time
	// after waits d: its channel receives when d has passed; stop drops it.
	after  func(d time.Duration) (c <-chan time.Time, stop func())
	jitter func(max time.Duration) time.Duration
	// wake tells Run the switch changed.
	wake chan struct{}
	// checking: the switch was turned back on (Recheck) and the request
	// this asks for has not finished yet. It is set to false only by the
	// run that made that request (tryOnce), never by a loop that found the
	// switch off.
	checking atomic.Bool
	// mu guards cancelAttempt and orders Recheck against the end of a
	// request.
	mu sync.Mutex
	// cancelAttempt ends the request in flight, if any: the switch changed,
	// so its answer must not be kept.
	cancelAttempt context.CancelFunc
}

// New is the checker of LatestURL, on the real clock.
func New(settings Settings, logger *slog.Logger) *Checker {
	return newChecker(settings, logger, LatestURL, http.DefaultTransport)
}

func newChecker(settings Settings, logger *slog.Logger, latestURL string, rt http.RoundTripper) *Checker {
	c := &Checker{
		settings: settings,
		logger:   logger,
		url:      latestURL,
		timeout:  requestTimeout,
		now:      time.Now,
		after: func(d time.Duration) (<-chan time.Time, func()) {
			t := time.NewTimer(d)
			return t.C, func() { t.Stop() }
		},
		jitter: func(max time.Duration) time.Duration { return rand.N(max) }, //nolint:gosec // spreads a schedule, not a secret
		wake:   make(chan struct{}, 1),
	}
	host := ""
	if u, err := url.Parse(latestURL); err == nil {
		host = u.Host
	}
	c.client = &http.Client{
		Transport: rt,
		// Redirects are followed only to the host asked (api.github.com).
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > maxRedirects {
				return errRedirect
			}
			if req.URL.Host != host || req.URL.Scheme != via[0].URL.Scheme {
				return errRedirect
			}
			return nil
		},
	}
	return c
}

var errRedirect = errors.New("redirect to another host refused")

// Wake tells Run the switch changed (turned off: no request at all). A
// request in flight is cancelled and its answer is not kept.
func (c *Checker) Wake() {
	c.mu.Lock()
	if c.cancelAttempt != nil {
		c.cancelAttempt()
	}
	c.mu.Unlock()
	c.signal()
}

func (c *Checker) signal() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// Recheck tells Run the switch was turned back on: a request goes at once
// (RecheckGap after the previous one at the soonest), and Checking is true
// until it is done.
func (c *Checker) Recheck() {
	// Set and cancel under the lock: a request ending now either sees the
	// cancel and leaves checking alone, or ends before and is overwritten.
	c.mu.Lock()
	c.checking.Store(true)
	if c.cancelAttempt != nil {
		c.cancelAttempt()
	}
	c.mu.Unlock()
	c.signal()
}

// Checking reports a request asked by Recheck that has not finished.
func (c *Checker) Checking() bool { return c.checking.Load() }

// Run asks on the calendar of NextAttempt until ctx ends. With the switch
// off it makes no request and waits for Wake.
func (c *Checker) Run(ctx context.Context) {
	start := true
	// last is the last request this run made, kept in memory: the pause
	// after it never depends on reading back a state that may not have been
	// written (a full disk, a busy database).
	var last State
	for ctx.Err() == nil {
		on, st, err := Read(ctx, c.settings)
		if err != nil {
			if ctx.Err() == nil {
				c.logger.Error("update check: read its state", "error", err.Error())
			}
			c.sleep(ctx, FirstDelay)
			continue
		}
		if !on {
			// checking is left as it is: a Recheck may have come since the
			// read, and its request must still go.
			c.sleep(ctx, 0)
			continue
		}
		plan := PlanState(st, last)
		recheck := c.checking.Load()
		now := c.now()
		due := NextAttempt(plan, now, start, recheck)
		start = false
		if !recheck {
			shift := jitterDaily
			if plan.AttemptAt.IsZero() || due.Sub(now) <= FirstDelay {
				shift = jitterFirst
			}
			due = due.Add(c.jitter(shift))
		}
		if d := due.Sub(now); d > 0 && !c.sleep(ctx, d) {
			// Woken by the switch: plan again from what it says now.
			continue
		}
		if ctx.Err() != nil {
			return
		}
		if made, ok := c.tryOnce(ctx); ok {
			last = made
		}
	}
}

// tryOnce makes the request, unless the switch is off by now. The request
// has its own context, which Wake and Recheck cancel: a switch turned off
// while it is in flight keeps nothing of its answer. Only the run that made
// the request puts checking back to false. It returns the request made, if
// any, whether its state was written or not.
func (c *Checker) tryOnce(ctx context.Context) (State, bool) {
	actx, cancel := context.WithCancel(ctx)
	defer cancel()
	c.mu.Lock()
	c.cancelAttempt = cancel
	c.mu.Unlock()
	// The switch is read after the cancel is set: a Wake before that left
	// the switch written, so this read sees it.
	on, st, err := Read(ctx, c.settings)
	made := err == nil && on && actx.Err() == nil
	var done State
	if made {
		done = c.attempt(actx, st)
	}
	c.mu.Lock()
	c.cancelAttempt = nil
	if made && actx.Err() == nil {
		c.checking.Store(false)
	}
	c.mu.Unlock()
	return done, made
}

// sleep waits d (0: until woken) and reports whether it ran out, rather
// than being woken or cancelled.
func (c *Checker) sleep(ctx context.Context, d time.Duration) bool {
	var timer <-chan time.Time
	if d > 0 {
		ch, stop := c.after(d)
		defer stop()
		timer = ch
	}
	select {
	case <-timer:
		return true
	case <-c.wake:
		return false
	case <-ctx.Done():
		return false
	}
}

// attempt makes one request and keeps its result: a failure keeps the last
// release found. It returns the state of the request made, for the loop's
// calendar; a request cut by the switch or the stop returns it with
// errCanceled and writes nothing.
func (c *Checker) attempt(ctx context.Context, st State) State {
	now := c.now()
	latest, code, status := c.fetch(ctx)
	if ctx.Err() != nil {
		// Stopping, or the switch changed: nothing learned, nothing kept.
		st.AttemptAt, st.Error, st.Status = now, errCanceled, 0
		return st
	}
	st.AttemptAt = now
	st.Error, st.Status = code, status
	if code == "" {
		st.Latest, st.CheckedAt = latest, now
		c.logger.Info("update check", "latest", latest)
	} else {
		c.logger.Warn("update check failed", "error", code, "status", status)
	}
	raw, err := json.Marshal(st)
	if err != nil {
		c.logger.Error("update check: keep its state", "error", err.Error())
		return st
	}
	// The cancel test and the write go together, under the lock Wake and
	// Recheck cancel under: a request cut by the switch never writes, and
	// never logs a write that failed on its cancelled context.
	c.mu.Lock()
	defer c.mu.Unlock()
	if ctx.Err() != nil {
		st.Error, st.Status = errCanceled, 0
		return st
	}
	if err := c.settings.SetSetting(ctx, store.SetSettingParams{Key: SettingState, Value: string(raw)}); err != nil && ctx.Err() == nil {
		c.logger.Error("update check: keep its state", "error", err.Error())
	}
	return st
}

// fetch asks for the latest release: its version "X.Y.Z", or the code of
// the failure (and the HTTP status of an ErrStatus).
func (c *Checker) fetch(ctx context.Context) (latest, code string, status int) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url, nil)
	if err != nil {
		return "", ErrNetwork, 0
	}
	// Nothing else is sent: no version, no identifier (owner's decision,
	// 2026-12-04). GitHub refuses a request without a User-Agent.
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "Orrby")
	resp, err := c.client.Do(req)
	if err != nil {
		return "", failure(ctx, err), 0
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", ErrStatus, resp.StatusCode
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return "", failure(ctx, err), 0
	}
	if len(body) > maxBody {
		return "", ErrTooLarge, 0
	}
	var release struct {
		TagName string `json:"tag_name"`
	}
	if json.Unmarshal(body, &release) != nil {
		return "", ErrInvalid, 0
	}
	v, ok := ParseTag(release.TagName)
	if !ok {
		return "", ErrInvalid, 0
	}
	return v.String(), "", 0
}

func failure(ctx context.Context, err error) string {
	var nerr net.Error
	switch {
	case errors.Is(err, errRedirect):
		return ErrRedirect
	case errors.Is(ctx.Err(), context.DeadlineExceeded), errors.As(err, &nerr) && nerr.Timeout():
		return ErrTimeout
	default:
		return ErrNetwork
	}
}
