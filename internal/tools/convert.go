package tools

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/quelquun667/orrby/internal/addons/convert/actions"
)

// A conversion (POST /v1/convert) reads the job's file through its token
// URL, like a probe, and ffmpeg writes the result to its stdout only: it may
// write no file (applyLimits). The arguments come from the action named in
// the request (internal/addons/convert/actions), built here from validated
// numbers: the caller never sends one.
//
// Its answer streams, since a video may take minutes: after the checks
// (probe, sizes, duration), a 200 whose body is a series of frames, each a
// type byte, a 4-byte big-endian length and the payload:
//   - 'D': bytes of the converted file, in order;
//   - 'P': progress, a float64 from 0 to 1 (8 bytes, big-endian bits);
//   - 'E': the failure, JSON {"error": code, "message": text}, last;
//   - 'K': success, empty, last.
// A body that ends without 'E' or 'K' is a failure: the caller keeps
// nothing of it. A refusal before the stream is a JSON error, as the other
// routes answer.

// ConvertContentType is the type of a conversion's stream.
const ConvertContentType = "application/x-orrby-convert"

// ConvertTokenTTL is how long the token of a conversion opens its file: the
// service's deadline, with a margin.
const ConvertTokenTTL = DefaultConvertTimeout + 5*time.Minute

const (
	frameData     = 'D'
	frameProgress = 'P'
	frameError    = 'E'
	frameDone     = 'K'
	// maxFrame bounds a frame's payload.
	maxFrame = 64 << 10
)

var (
	errTooLong     = &apiError{http.StatusUnprocessableEntity, "too_long", "the media lasts longer than the limit of this conversion"}
	errUnsupported = &apiError{http.StatusUnprocessableEntity, "unsupported", "the file has no stream this conversion reads"}
	errNoAction    = &apiError{http.StatusBadRequest, "bad_request", "unknown conversion or invalid options"}
)

// checkConversion validates the conversion fields of a request: required on
// /v1/convert, refused elsewhere.
func checkConversion(route string, req request) error {
	if route != "/v1/convert" {
		if req.Action != "" || req.MaxSide != 0 || req.MaxBytes != 0 {
			return errNoAction
		}
		return nil
	}
	a, ok := actions.Lookup(req.Action)
	if !ok || req.MaxBytes < 0 || a.Validate(actions.Options{MaxSide: req.MaxSide}, "") != nil {
		return errNoAction
	}
	return nil
}

// checkInput decides from the probe whether a may run on the file with
// the options o, and what it is: a stream of the right type, every picture
// of a sane size (a header that claims a huge picture is refused before a
// pixel is decoded), a picture that its conversion holds in memory bytes,
// and a duration within the action's limit.
func checkInput(a actions.Action, o actions.Options, p Probe, memory int64) (actions.Media, error) {
	var m actions.Media
	found := false
	for _, st := range p.Streams {
		if st.Type == "video" {
			if int64(st.Width)*int64(st.Height) > maxPixels {
				return m, errTooBig
			}
		}
		if st.Type != a.Stream || found {
			continue
		}
		found = true
		m.Width, m.Height, m.Codec, m.Deep = st.Width, st.Height, st.Codec, !plainPixFmts[st.PixFmt]
		if st.Duration != nil {
			m.Duration = *st.Duration
		}
	}
	if !found {
		return m, errUnsupported
	}
	if a.Stream == "video" && (m.Width <= 0 || m.Height <= 0) {
		return m, errUnreadble
	}
	if limit := a.MaxPixels(memory, m.Deep); limit > 0 && a.DecodedPixels(o, m) > limit {
		return m, tooManyPixels(int64(m.Width)*int64(m.Height), limit, memory, a.Input(o, m) != nil)
	}
	if p.Duration != nil && *p.Duration > m.Duration {
		m.Duration = *p.Duration
	}
	if a.MaxDuration > 0 && m.Duration > a.MaxDuration {
		return m, errTooLong
	}
	return m, nil
}

// plainPixFmts are the decoded formats of 8 bits per channel without
// alpha, for which a picture's conversion needs the least memory
// (actions.Action.PixelCost); any other one, a palette included (it may
// hold transparency), is deep.
var plainPixFmts = map[string]bool{
	"yuv420p": true, "yuvj420p": true, "yuv422p": true, "yuvj422p": true, "yuv444p": true, "yuvj444p": true,
	"yuv440p": true, "yuvj440p": true, "yuv411p": true, "yuvj411p": true, "nv12": true,
	"rgb24": true, "bgr24": true, "gray": true, "monob": true, "monow": true,
}

// tooManyPixels is the refusal of a picture larger than its conversion
// holds in the Tools service's memory: it says the limit, and how to
// raise it.
func tooManyPixels(pixels, limit, memory int64, reduced bool) error {
	how := "a smaller size may be possible for a JPEG"
	if reduced {
		how = "even read at a reduced size"
	}
	return &apiError{http.StatusUnprocessableEntity, "too_large", fmt.Sprintf(
		"the picture has %.1f megapixels: this conversion takes at most %.1f (%s) with the %d MiB of memory of the Tools service; "+
			"raise the memory of the Tools container (mem_limit, see docs/addons.md#memory-of-the-tools-container)",
		float64(pixels)/1e6, float64(limit)/1e6, how, memory>>20)}
}

// convert is POST /v1/convert.
func (s *Server) convert(ctx context.Context, w http.ResponseWriter, req request, target string) error {
	a, _ := actions.Lookup(req.Action) // checked by readRequest
	p, err := s.probeFormats(ctx, target, a.Demuxers)
	if err != nil {
		return err
	}
	o := actions.Options{MaxSide: req.MaxSide}
	m, err := checkInput(a, o, p, s.cfg.ConvertMemory)
	if err != nil {
		return err
	}
	after, err := a.Output(o, m)
	if err != nil {
		return errNoAction
	}
	maxOut := s.cfg.MaxOutput
	if req.MaxBytes > 0 && req.MaxBytes < maxOut {
		maxOut = req.MaxBytes
	}
	fw := &frameWriter{w: w, rc: http.NewResponseController(w)}
	w.Header().Set("Content-Type", ConvertContentType)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_ = fw.rc.Flush()

	data := &dataWriter{fw: fw}
	res, err := s.runJobTo(ctx, jobSpec{
		bin: s.cfg.FFmpeg, target: target, formats: a.Demuxers,
		before: append([]string{"-nostdin", "-nostats", "-progress", "pipe:2"}, a.Input(o, m)...),
		after:  after, maxOut: maxOut, out: data,
		errTo: func(tail io.Writer) io.Writer {
			return &progressWriter{rest: tail, duration: m.Duration, send: fw.progress}
		},
		limits: s.convertLimits(),
	})
	switch {
	case err != nil:
		err = s.failed("ffmpeg", res, err)
	case res.SourceFailed:
		// ffmpeg may end without an error on a cut input.
		err = errSourceFailed
	case data.n == 0:
		err = errUnreadble
	}
	var ae *apiError
	if err != nil && !errors.As(err, &ae) {
		ae = &apiError{http.StatusInternalServerError, "internal", "the Tools server failed"}
	}
	if ae != nil {
		b, _ := json.Marshal(map[string]string{"error": ae.code, "message": ae.msg})
		_ = fw.frame(frameError, b)
		return nil
	}
	_ = fw.frame(frameDone, nil)
	return nil
}

// convertLimits are the limits of a conversion's program.
func (s *Server) convertLimits() Limits {
	l := s.cfg.Limits
	if s.cfg.ConvertLimits.Memory > 0 {
		l.Memory = s.cfg.ConvertLimits.Memory
	}
	if s.cfg.ConvertLimits.CPUSeconds > 0 {
		l.CPUSeconds = s.cfg.ConvertLimits.CPUSeconds
	}
	if s.cfg.ConvertLimits.Nice > 0 {
		l.Nice = s.cfg.ConvertLimits.Nice
	}
	return l
}

// frameWriter writes the frames of a conversion; stdout and stderr are
// copied by two goroutines, hence the lock.
type frameWriter struct {
	mu   sync.Mutex
	w    io.Writer
	rc   *http.ResponseController
	last time.Time
}

func (f *frameWriter) frame(t byte, p []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	var h [5]byte
	h[0] = t
	binary.BigEndian.PutUint32(h[1:], uint32(len(p))) //nolint:gosec // len(p) <= maxFrame
	if _, err := f.w.Write(h[:]); err != nil {
		return err
	}
	if _, err := f.w.Write(p); err != nil {
		return err
	}
	if t != frameData {
		_ = f.rc.Flush()
	}
	return nil
}

// progress sends a fraction, at most twice a second.
func (f *frameWriter) progress(frac float64) {
	f.mu.Lock()
	now := time.Now()
	if now.Sub(f.last) < 500*time.Millisecond {
		f.mu.Unlock()
		return
	}
	f.last = now
	f.mu.Unlock()
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], math.Float64bits(frac))
	_ = f.frame(frameProgress, b[:])
}

// dataWriter cuts the program's stdout into data frames.
type dataWriter struct {
	fw *frameWriter
	n  int64
}

func (d *dataWriter) Write(p []byte) (int, error) {
	done := 0
	for len(p) > 0 {
		c := min(len(p), maxFrame)
		if err := d.fw.frame(frameData, p[:c]); err != nil {
			return done, err
		}
		done += c
		d.n += int64(c)
		p = p[c:]
	}
	return done, nil
}

// progressWriter reads ffmpeg's -progress lines on its stderr ("key=value",
// out_time_us in microseconds) and forwards the other lines to rest.
type progressWriter struct {
	rest     io.Writer
	duration float64
	send     func(float64)
	line     []byte
}

func (p *progressWriter) Write(b []byte) (int, error) {
	for _, c := range b {
		if c != '\n' {
			if len(p.line) < 4096 {
				p.line = append(p.line, c)
			}
			continue
		}
		p.handle(p.line)
		p.line = p.line[:0]
	}
	return len(b), nil
}

func (p *progressWriter) handle(line []byte) {
	if v, ok := bytes.CutPrefix(line, []byte("out_time_us=")); ok {
		us, err := strconv.ParseInt(string(v), 10, 64)
		switch {
		case err != nil || us < 0:
		case p.duration > 0:
			p.send(min(1, float64(us)/1e6/p.duration))
		default:
			// A file that gives no duration has no fraction to tell, but
			// the line still shows ffmpeg at work: the stream is not silent
			// (the caller ends it after two silent minutes).
			p.send(0)
		}
		return
	}
	if bytes.IndexByte(line, '=') > 0 && bytes.IndexByte(line, ' ') < 0 {
		return // another progress key
	}
	_, _ = p.rest.Write(append(line, '\n'))
}

// ConvertOptions are a conversion's choices, as the actions take them.
type ConvertOptions struct {
	// Action is the id of an action of internal/addons/convert/actions.
	Action string
	// MaxSide caps the largest side of a picture (0: kept).
	MaxSide int
	// MaxBytes caps the output (0: the service's limit).
	MaxBytes int64
	// Progress, when set, receives the fraction done, from 0 to 1.
	Progress func(float64)
}

// errStreamCut: the conversion's stream ended before its last frame.
var errStreamCut = errors.New("tools: the conversion stream ended early")

// Convert converts the file g opens and writes the result to w as it
// comes. A refusal or failure of the service is an *Error ("too_large",
// "too_long", "unsupported", "unreadable", "timeout", "source_failed",
// "busy"...); an error writing to w is returned as it is. Whatever was
// written to w is worthless when an error is returned. Its token lives for
// the call, at most ConvertTokenTTL. The call ends with "timeout" after
// ConvertTokenTTL, or when the stream stays silent for two minutes (a
// service that answered, then hung): its job and its slot are given back.
func (c *Client) Convert(ctx context.Context, g Grant, o ConvertOptions, w io.Writer) error {
	if c == nil {
		return ErrNotConfigured
	}
	lctx, cancel := context.WithTimeout(ctx, c.convertLimit)
	defer cancel()
	jctx, stop := context.WithCancelCause(lctx)
	defer stop(nil)
	req := request{Action: o.Action, MaxSide: o.MaxSide, MaxBytes: o.MaxBytes}
	err := c.job(jctx, g, "/v1/convert", req, ConvertTokenTTL, true, func(body io.Reader) error {
		idle := time.AfterFunc(c.convertIdle, func() { stop(errConvertIdle) })
		defer idle.Stop()
		r := &idleReader{r: body, t: idle, d: c.convertIdle}
		return readFrames(bufio.NewReaderSize(r, maxFrame), w, o.Progress)
	})
	if err != nil && ctx.Err() == nil {
		if cause := context.Cause(jctx); errors.Is(cause, errConvertIdle) || errors.Is(cause, context.DeadlineExceeded) {
			c.logger.Warn("tools: a conversion was stopped", "reason", cause.Error())
			return &Error{Status: http.StatusGatewayTimeout, Code: "timeout", Message: cause.Error()}
		}
	}
	return err
}

// errConvertIdle: the conversion's stream stayed silent too long.
var errConvertIdle = errors.New("the Tools service sent nothing for too long")

// idleReader pushes back t, by d, at every read that returns bytes.
type idleReader struct {
	r io.Reader
	t *time.Timer
	d time.Duration
}

func (i *idleReader) Read(p []byte) (int, error) {
	n, err := i.r.Read(p)
	if n > 0 {
		i.t.Reset(i.d)
	}
	return n, err
}

// readFrames reads a conversion's stream (see the top of this file).
func readFrames(r io.Reader, w io.Writer, progress func(float64)) error {
	var h [5]byte
	for {
		if _, err := io.ReadFull(r, h[:]); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return errStreamCut
			}
			return err
		}
		n := int64(binary.BigEndian.Uint32(h[1:]))
		if n > maxFrame {
			return fmt.Errorf("tools: a conversion frame of %d bytes", n)
		}
		switch h[0] {
		case frameData:
			if _, err := io.CopyN(w, r, n); err != nil {
				if errors.Is(err, io.EOF) {
					return errStreamCut
				}
				return err
			}
		case frameProgress:
			var b [8]byte
			if n != 8 {
				return errors.New("tools: a bad progress frame")
			}
			if _, err := io.ReadFull(r, b[:]); err != nil {
				return errStreamCut
			}
			f := math.Float64frombits(binary.BigEndian.Uint64(b[:]))
			if progress != nil && f >= 0 && f <= 1 {
				progress(f)
			}
		case frameError:
			var e struct{ Error, Message string }
			if err := json.NewDecoder(io.LimitReader(r, n)).Decode(&e); err != nil || e.Error == "" {
				return errors.New("tools: a bad error frame")
			}
			return &Error{Status: http.StatusUnprocessableEntity, Code: e.Error, Message: Redact(e.Message)}
		case frameDone:
			return nil
		default:
			return fmt.Errorf("tools: an unknown conversion frame %q", h[0])
		}
	}
}
