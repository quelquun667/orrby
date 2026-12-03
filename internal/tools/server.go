package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/quelquun667/orrby/internal/logthrottle"
)

// Config is what the Tools server is started with.
type Config struct {
	// FFmpeg and FFprobe are the paths of the programs.
	FFmpeg, FFprobe string
	// Allow lists the host:port pairs a job may read from (Orrby's internal
	// listener). A URL on any other host is refused, so the container cannot
	// be used to reach anything else.
	Allow []string
	// MaxJobs is how many jobs run at once; the next ones are answered 503.
	MaxJobs int
	// Timeout is the deadline of one job, from the request to the answer.
	Timeout time.Duration
	Logger  *slog.Logger
	// Limits are applied to each program as soon as it starts, before its
	// proxy forwards a byte of the file. The Tools container leaves them
	// zero (Docker caps the container); Orrby sets them when it runs the
	// ffmpeg of its own machine (ORRBY_FFMPEG). Either way a program may
	// write no file and no core dump (applyLimits).
	Limits Limits
	// Sweep kills, before and after each job, every process of the machine
	// but this server's (sweep_linux.go), and refuses the job when one
	// survives. Only for the Tools container, where nothing else runs; it
	// needs MaxJobs 1, so that no job ever runs beside another.
	Sweep bool
	// ConvertTimeout is the deadline of a conversion (/v1/convert), which
	// takes longer than a probe; zero: DefaultConvertTimeout.
	ConvertTimeout time.Duration
	// ConvertLimits replace Limits for a conversion: its processor time
	// is longer. Zero fields are not set, as for Limits.
	ConvertLimits Limits
	// MaxOutput caps what one conversion writes, in bytes; zero:
	// DefaultMaxOutput. The caller may ask for less (max_bytes).
	MaxOutput int64
	// ConvertMemory is the memory a conversion may use, in bytes: the
	// Tools container's (its mem_limit). A picture larger than its action
	// converts within it is refused (too_large) instead of being killed
	// half-way. Zero: the memory limit of a conversion's program
	// (ConvertLimits, then Limits), else DefaultConvertMemory.
	ConvertMemory int64
	// SecretFile, when set, holds the secret every job request must carry
	// (secret.go): the Tools container's. Empty: no secret (Orrby's local
	// ffmpeg, which no other process can call).
	SecretFile string
}

// Limits are the resource limits of one program. Zero fields are not set.
type Limits struct {
	// Memory caps the memory it may write to, in bytes (RLIMIT_DATA: its
	// heap, private mappings and thread stacks). Not its address space
	// (RLIMIT_AS): glibc reserves 64 MB of it per thread arena, so a cap on
	// it would fail on a machine with many cores, not on a crafted file.
	Memory uint64
	// CPUSeconds caps its processor time (RLIMIT_CPU).
	CPUSeconds uint64
	// Nice lowers its priority, from 1 to 19.
	Nice int
}

// Limits that are not settings: they are what makes a crafted file harmless.
const (
	maxRequestBytes = 4 << 10
	maxProbeBytes   = 1 << 20
	maxPosterBytes  = 4 << 20
	// maxPixels refuses a frame that would need more memory than the container
	// has: 8192 x 8192, above 8K UHD (33 Mpixels).
	maxPixels   = 8192 * 8192
	maxStreams  = 32
	defaultWide = 640
	maxWide     = 1920
)

// The defaults of a conversion.
const (
	DefaultConvertTimeout = 2 * time.Hour
	DefaultMaxOutput      = 16 << 30
	// DefaultConvertMemory is used only when the memory cannot be read:
	// a cautious value, half of what deploy/docker-compose.yml gives the
	// Tools container (mem_limit: 1g).
	DefaultConvertMemory = 512 << 20
)

// Server answers /v1/probe, /v1/poster, /v1/convert and /healthz.
type Server struct {
	cfg   Config
	allow map[string]bool
	slots chan struct{}
	// refusals writes the refusals a caller can repeat (a job without the
	// secret, a request the proxy refuses): one line a minute per reason.
	refusals *logthrottle.Throttle
}

// New checks cfg and returns the server.
func New(cfg Config) (*Server, error) {
	if cfg.FFmpeg == "" || cfg.FFprobe == "" {
		return nil, errors.New("tools: ffmpeg and ffprobe paths are required")
	}
	if len(cfg.Allow) == 0 {
		return nil, errors.New("tools: no allowed host: set ORRBY_TOOLS_ALLOW to the host:port of Orrby's internal listener")
	}
	if cfg.MaxJobs < 1 {
		return nil, errors.New("tools: MaxJobs must be at least 1")
	}
	if cfg.Sweep && cfg.MaxJobs != 1 {
		return nil, errors.New("tools: the sweep of stray processes needs MaxJobs 1")
	}
	if cfg.Timeout <= 0 {
		return nil, errors.New("tools: Timeout must be positive")
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}
	if cfg.ConvertTimeout <= 0 {
		cfg.ConvertTimeout = DefaultConvertTimeout
	}
	if cfg.MaxOutput <= 0 {
		cfg.MaxOutput = DefaultMaxOutput
	}
	if cfg.ConvertMemory <= 0 {
		cfg.ConvertMemory = DefaultConvertMemory
		if m := (&Server{cfg: cfg}).convertLimits().Memory; m > 0 && m <= 1<<62 {
			cfg.ConvertMemory = int64(m)
		}
	}
	s := &Server{cfg: cfg, allow: map[string]bool{}, slots: make(chan struct{}, cfg.MaxJobs),
		refusals: logthrottle.New(cfg.Logger, time.Minute)}
	for _, a := range cfg.Allow {
		a = strings.ToLower(strings.TrimSpace(a))
		if a == "" || strings.ContainsAny(a, "/@?#") || !strings.Contains(a, ":") {
			return nil, fmt.Errorf("tools: allowed host %q must be host:port", a)
		}
		s.allow[a] = true
	}
	return s, nil
}

// Handler is the HTTP handler of the server.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /v1/probe", s.job(s.cfg.Timeout, s.probe))
	mux.HandleFunc("POST /v1/poster", s.job(s.cfg.Timeout, s.poster))
	mux.HandleFunc("POST /v1/convert", s.job(s.cfg.ConvertTimeout, s.convert))
	return mux
}

// Timeout is the deadline of a probe or a poster.
func (s *Server) Timeout() time.Duration { return s.cfg.Timeout }

// LongestTimeout is the longest deadline of a job (a conversion's), for the
// HTTP server's write timeout.
func (s *Server) LongestTimeout() time.Duration { return max(s.cfg.Timeout, s.cfg.ConvertTimeout) }

// request is the body of both routes.
type request struct {
	URL string `json:"url"`
	// At is the poster's position in seconds; omitted, a tenth of the duration.
	At *float64 `json:"at,omitempty"`
	// Width caps the poster's width in pixels (the picture is never enlarged).
	Width int `json:"width,omitempty"`
	// Action is a conversion of internal/addons/convert/actions
	// (/v1/convert only), MaxSide its size option, and MaxBytes caps its
	// output below the server's MaxOutput (0: MaxOutput).
	Action   string `json:"action,omitempty"`
	MaxSide  int    `json:"max_side,omitempty"`
	MaxBytes int64  `json:"max_bytes,omitempty"`
}

// apiError is an error with the status and the stable code the client sees.
type apiError struct {
	status int
	code   string
	msg    string
}

func (e *apiError) Error() string { return e.code + ": " + e.msg }

var (
	errBusy      = &apiError{http.StatusServiceUnavailable, "busy", "all job slots are in use, try again"}
	errTimedOut  = &apiError{http.StatusGatewayTimeout, "timeout", "the job took longer than its limit"}
	errTooBig    = &apiError{http.StatusUnprocessableEntity, "too_large", "the media is larger than the limits"}
	errUnreadble = &apiError{http.StatusUnprocessableEntity, "unreadable", "the file could not be read as a video"}
	// errSourceFailed: the URL of the job answered something else than the
	// file (a refusal, an error) or stopped in the middle. Orrby refuses a
	// file moved, trashed or changed since the job began: the file may be
	// fine, and a new job may read it.
	errSourceFailed = &apiError{http.StatusConflict, "source_failed", "the file's URL refused the job or stopped while it was read"}
	// errStray: a process left by an earlier job could not be stopped, so
	// no job runs beside it (Config.Sweep). Orrby sees the service as
	// unavailable until the container restarts.
	errStray = &apiError{http.StatusServiceUnavailable, "unavailable", "a process left by an earlier job could not be stopped: restart the Tools container"}
)

// sweep runs sweepStrays around a job (when says "before" or "after").
func (s *Server) sweep(when string) error {
	killed, left, err := sweepStrays()
	if killed > 0 {
		// Only a crafted file leaves a process behind its job.
		s.cfg.Logger.Warn("tools: processes outlived their job and were stopped", "when", when, "count", killed)
	}
	if err != nil {
		s.cfg.Logger.Error("tools: the processes of the container could not be listed: jobs are refused", "error", err.Error())
		return errStray
	}
	if len(left) > 0 {
		s.cfg.Logger.Error("tools: processes left by a job could not be stopped: jobs are refused until the container restarts", "pids", left)
		return errStray
	}
	return nil
}

// job wraps a handler: it reads the request, admits the job, applies the
// deadline, and writes either the answer or the error as JSON.
func (s *Server) job(timeout time.Duration, h func(ctx context.Context, w http.ResponseWriter, req request, target string) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req request
		var target string
		var err error
		if s.cfg.SecretFile != "" {
			// Before anything else: a caller without the secret takes no slot.
			err = s.checkSecret(r)
			if err != nil {
				s.refusals.Warn("api:"+err.Error(), "tools: a job request was refused: no shared secret, or a wrong one", "route", r.URL.Path, "error", err.Error())
			}
		}
		if err == nil {
			req, target, err = s.readRequest(w, r)
		}
		if err == nil {
			select {
			case s.slots <- struct{}{}:
				defer func() { <-s.slots }()
			default:
				w.Header().Set("Retry-After", "1")
				err = errBusy
			}
		}
		if err == nil && s.cfg.Sweep {
			// Deferred after the slot's release, so it runs before it: the
			// next job never starts before the sweep of this one.
			defer func() { _ = s.sweep("after") }()
			err = s.sweep("before")
		}
		if err == nil {
			ctx, cancel := context.WithTimeout(r.Context(), timeout)
			defer cancel()
			err = h(ctx, w, req, target)
		}
		if err == nil {
			return
		}
		var ae *apiError
		if !errors.As(err, &ae) {
			s.cfg.Logger.Error("tools job failed", "route", r.URL.Path, "error", err.Error())
			ae = &apiError{http.StatusInternalServerError, "internal", "the Tools server failed"}
		}
		writeJSON(w, ae.status, map[string]string{"error": ae.code, "message": ae.msg})
	}
}

func (s *Server) readRequest(w http.ResponseWriter, r *http.Request) (request, string, error) {
	var req request
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return req, "", &apiError{http.StatusBadRequest, "bad_request", "the body must be a small JSON object"}
	}
	target, err := s.checkURL(req.URL)
	if err != nil {
		return req, "", err
	}
	if req.At != nil && (*req.At < 0 || *req.At > 1e7) {
		return req, "", &apiError{http.StatusBadRequest, "bad_request", "at must be a number of seconds"}
	}
	if req.Width < 0 || req.Width > maxWide {
		return req, "", &apiError{http.StatusBadRequest, "bad_request", fmt.Sprintf("width must be between 1 and %d", maxWide)}
	}
	if err := checkConversion(r.URL.Path, req); err != nil {
		return req, "", err
	}
	return req, target, nil
}

// checkURL accepts only a plain http URL on an allowed host:port, with no
// credentials, so ffmpeg can only read what Orrby serves it. It returns the
// URL in its canonical form.
func (s *Server) checkURL(raw string) (string, error) {
	bad := func(msg string) (string, error) {
		return "", &apiError{http.StatusForbidden, "url_not_allowed", msg}
	}
	if raw == "" || len(raw) > 2048 || strings.ContainsAny(raw, "\x00\r\n\t ") {
		return bad("the url is empty, too long or has control characters")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.User != nil || u.Fragment != "" || u.Opaque != "" {
		return bad("only a plain http URL without credentials is read")
	}
	if !s.allow[strings.ToLower(u.Host)] {
		return bad("the host is not one of the allowed hosts")
	}
	return u.String(), nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
