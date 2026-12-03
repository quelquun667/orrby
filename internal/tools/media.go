package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
)

// demuxers are the only container formats ffmpeg may open. A crafted file
// that names another format (an HLS playlist, a concat script, anything that
// makes ffmpeg open further URLs or files) is refused before it is parsed.
const demuxers = "mov,mp4,m4a,3gp,3g2,mj2,matroska,webm,avi,asf,flv,mpegts,mpeg,mpegvideo,ogg,ogv,ogm,wav,mp3,flac,m4v,h264,hevc,gif,ivf,nut,swf,dv,mxf,rm,yuv4mpegpipe"

// The input options come before -i: plain http and tcp only (no file, no pipe, no
// hls), the formats above, and short read timeouts and probe sizes, so a
// server that stalls or a file with no header stops early. Reads go through
// the job's proxy, which the program finds in its environment (runJob).
//
// inputOptionsFor returns them with the container formats of a job.
func inputOptionsFor(formats string) []string {
	return []string{
		"-v", "error", "-hide_banner",
		"-protocol_whitelist", "http,tcp",
		"-format_whitelist", formats,
		"-rw_timeout", "10000000", // microseconds
		"-probesize", "5000000",
		"-analyzeduration", "5000000",
	}
}

// Stream is one stream of a probed file: the subset the clients read.
type Stream struct {
	Index     int      `json:"index"`
	Type      string   `json:"type"` // video, audio, subtitle, ...
	Codec     string   `json:"codec,omitempty"`
	Width     int      `json:"width,omitempty"`
	Height    int      `json:"height,omitempty"`
	PixFmt    string   `json:"pix_fmt,omitempty"`
	Duration  *float64 `json:"duration,omitempty"` // seconds
	BitRate   *int64   `json:"bit_rate,omitempty"`
	FrameRate *float64 `json:"frame_rate,omitempty"`
	Rotation  *int     `json:"rotation,omitempty"` // degrees, as ffprobe reports it
	Channels  int      `json:"channels,omitempty"`
	SampleHz  *int     `json:"sample_rate,omitempty"`
}

// Probe is the answer of /v1/probe.
type Probe struct {
	Format   string   `json:"format"`
	Duration *float64 `json:"duration,omitempty"` // seconds
	Size     *int64   `json:"size,omitempty"`     // bytes
	BitRate  *int64   `json:"bit_rate,omitempty"`
	Streams  []Stream `json:"streams"`
	// Truncated is true when the file had more than maxStreams streams.
	Truncated bool `json:"truncated,omitempty"`
}

// rawProbe is the part of ffprobe's JSON that is read. ffprobe writes
// numbers as strings, and "N/A" for what it does not know.
type rawProbe struct {
	Format struct {
		FormatName string `json:"format_name"`
		Duration   string `json:"duration"`
		Size       string `json:"size"`
		BitRate    string `json:"bit_rate"`
	} `json:"format"`
	Streams []struct {
		Index        int    `json:"index"`
		CodecType    string `json:"codec_type"`
		CodecName    string `json:"codec_name"`
		Width        int    `json:"width"`
		Height       int    `json:"height"`
		PixFmt       string `json:"pix_fmt"`
		Duration     string `json:"duration"`
		BitRate      string `json:"bit_rate"`
		AvgFrameRate string `json:"avg_frame_rate"`
		SampleRate   string `json:"sample_rate"`
		Channels     int    `json:"channels"`
		SideData     []struct {
			Rotation *float64 `json:"rotation"`
		} `json:"side_data_list"`
	} `json:"streams"`
}

func num(s string) *float64 {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 {
		return nil
	}
	return &f
}

func whole(s string) *int64 {
	i, err := strconv.ParseInt(s, 10, 64)
	if err != nil || i < 0 {
		return nil
	}
	return &i
}

// frameRate reads "30000/1001"; "0/0" is unknown.
func frameRate(s string) *float64 {
	var a, b float64
	if _, err := fmt.Sscanf(s, "%f/%f", &a, &b); err != nil || b == 0 || a <= 0 {
		return nil
	}
	f := math.Round(a/b*1000) / 1000
	return &f
}

func (r rawProbe) subset() Probe {
	p := Probe{
		Format:   r.Format.FormatName,
		Duration: num(r.Format.Duration),
		Size:     whole(r.Format.Size),
		BitRate:  whole(r.Format.BitRate),
		Streams:  []Stream{},
	}
	for _, s := range r.Streams {
		if len(p.Streams) == maxStreams {
			p.Truncated = true
			break
		}
		st := Stream{
			Index: s.Index, Type: s.CodecType, Codec: s.CodecName,
			Width: s.Width, Height: s.Height, PixFmt: s.PixFmt, Channels: s.Channels,
			Duration: num(s.Duration), BitRate: whole(s.BitRate),
			FrameRate: frameRate(s.AvgFrameRate),
		}
		if hz := whole(s.SampleRate); hz != nil {
			v := int(*hz)
			st.SampleHz = &v
		}
		for _, sd := range s.SideData {
			if sd.Rotation != nil {
				v := int(*sd.Rotation)
				st.Rotation = &v
			}
		}
		p.Streams = append(p.Streams, st)
	}
	return p
}

// runJob runs bin on target through a proxy of its own: the input options
// and before, then -i and the job's input URL, then after. The program's
// arguments hold neither the target's token nor the proxy's credential; the
// credential is in its environment (proxy.go).
func (s *Server) runJob(ctx context.Context, bin, target string, before, after []string, maxOut int64) (runResult, error) {
	var out bytes.Buffer
	res, err := s.runJobTo(ctx, jobSpec{bin: bin, target: target, before: before, after: after,
		formats: demuxers, maxOut: maxOut, out: &out, limits: s.cfg.Limits})
	res.Stdout = out.Bytes()
	return res, err
}

// jobSpec is one run of a program on a job's file.
type jobSpec struct {
	bin, target   string
	before, after []string
	// formats are the container formats the program may open.
	formats string
	maxOut  int64
	// out receives the program's stdout; errTo, when set, its stderr
	// (runTo).
	out    io.Writer
	errTo  func(tail io.Writer) io.Writer
	limits Limits
}

// runJobTo is runJob with the output streamed to js.out.
func (s *Server) runJobTo(ctx context.Context, js jobSpec) (runResult, error) {
	input, err := jobInput(js.target)
	if err != nil {
		return runResult{}, fmt.Errorf("tools: input: %w", err)
	}
	gate := make(chan struct{})
	j := &jobProxy{input: input, target: js.target, gate: gate}
	proxyURL, stop, err := s.startJobProxy(ctx, j)
	if err != nil {
		return runResult{}, fmt.Errorf("tools: proxy: %w", err)
	}
	defer stop()
	args := append(inputOptionsFor(js.formats), js.before...)
	args = append(args, "-i", input)
	args = append(args, js.after...)
	res, err := runTo(ctx, js.bin, args, []string{"http_proxy=" + proxyURL}, js.out, js.errTo, js.maxOut, s.started(gate, js.limits))
	// Read once the program has ended: the proxy records a failure of the
	// source before it hands anything of it to the program.
	res.SourceFailed = j.sourceFailed.Load()
	return res, err
}

// probeURL runs ffprobe on target.
func (s *Server) probeURL(ctx context.Context, target string) (Probe, error) {
	return s.probeFormats(ctx, target, demuxers)
}

// probeFormats runs ffprobe on target, opening only the given formats.
func (s *Server) probeFormats(ctx context.Context, target, formats string) (Probe, error) {
	var out bytes.Buffer
	res, err := s.runJobTo(ctx, jobSpec{bin: s.cfg.FFprobe, target: target, formats: formats, maxOut: maxProbeBytes,
		out: &out, limits: s.cfg.Limits, before: []string{
			"-print_format", "json",
			"-show_entries", "format=format_name,duration,size,bit_rate:" +
				"stream=index,codec_type,codec_name,width,height,pix_fmt,duration,bit_rate,avg_frame_rate,sample_rate,channels:" +
				"stream_side_data=rotation",
		}})
	res.Stdout = out.Bytes()
	if err != nil {
		return Probe{}, s.failed("ffprobe", res, err)
	}
	var raw rawProbe
	if err := json.Unmarshal(res.Stdout, &raw); err != nil || raw.Format.FormatName == "" {
		if res.SourceFailed {
			return Probe{}, errSourceFailed
		}
		return Probe{}, errUnreadble
	}
	return raw.subset(), nil
}

// started is run's callback for a job: the resource limits, then the gate
// of the job's proxy opens. The limits are applied with zero Limits too
// (the Tools container): a program never writes a file or a core dump.
func (s *Server) started(gate chan struct{}, l Limits) func(pid int) error {
	return func(pid int) error {
		if err := applyLimits(pid, l); err != nil {
			return err
		}
		close(gate)
		return nil
	}
}

// failed turns a run error into the error the client sees. What the child
// wrote on stderr goes to the log, never to the client. A program that
// failed while Orrby refused or cut its file says nothing of the file:
// that comes first.
func (s *Server) failed(what string, res runResult, err error) error {
	// The deadline and the output cap come first: a download that stalls
	// is cut when the job's time is up, which also cuts the source.
	switch {
	case errors.Is(err, errTimeout):
		s.cfg.Logger.Warn("tools job timed out", "program", what)
		return errTimedOut
	case errors.Is(err, errOutputTooLarge):
		s.cfg.Logger.Warn("tools job output over the cap", "program", what)
		return errTooBig
	case res.SourceFailed:
		s.cfg.Logger.Info("tools job: the file's URL refused the job or stopped", "program", what, "error", Redact(err.Error()))
		return errSourceFailed
	}
	// ffmpeg names its input in its errors: the URL's token is redacted.
	s.cfg.Logger.Info("tools job refused by the program", "program", what, "error", Redact(err.Error()), "stderr", Redact(res.Stderr))
	return errUnreadble
}

// probe is POST /v1/probe.
func (s *Server) probe(ctx context.Context, w http.ResponseWriter, _ request, target string) error {
	p, err := s.probeURL(ctx, target)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, p)
	return nil
}

// poster is POST /v1/poster: one JPEG frame of the first video stream.
func (s *Server) poster(ctx context.Context, w http.ResponseWriter, req request, target string) error {
	p, err := s.probeURL(ctx, target)
	if err != nil {
		return err
	}
	var video *Stream
	for i := range p.Streams {
		if p.Streams[i].Type != "video" {
			continue
		}
		// Every video stream is measured, not only the one that is decoded.
		if int64(p.Streams[i].Width)*int64(p.Streams[i].Height) > maxPixels {
			return errTooBig
		}
		if video == nil {
			video = &p.Streams[i]
		}
	}
	if video == nil {
		return errUnreadble
	}
	if video.Width <= 0 || video.Height <= 0 {
		return errTooBig
	}
	duration := 0.0
	if p.Duration != nil {
		duration = *p.Duration
	} else if video.Duration != nil {
		duration = *video.Duration
	}
	at := duration / 10
	if req.At != nil {
		at = *req.At
	}
	if duration > 0 && at >= duration {
		at = 0
	}
	wide := req.Width
	if wide == 0 {
		wide = defaultWide
	}
	img, err := s.frame(ctx, target, at, wide)
	if err == nil && len(img) == 0 && at > 0 {
		// A seek that lands past the last frame writes nothing: the first frame.
		img, err = s.frame(ctx, target, 0, wide)
	}
	if err != nil {
		return err
	}
	if len(img) == 0 {
		return errUnreadble
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(img) //nolint:gosec // a JPEG ffmpeg made, served as image/jpeg
	return nil
}

// frame runs ffmpeg for one frame at `at` seconds, scaled down to at most
// wide pixels (never up) and encoded as JPEG on stdout.
func (s *Server) frame(ctx context.Context, target string, at float64, wide int) ([]byte, error) {
	res, err := s.runJob(ctx, s.cfg.FFmpeg, target, []string{
		"-nostdin", "-threads", "1",
		"-ss", strconv.FormatFloat(at, 'f', 3, 64),
	}, []string{
		// The stream decoded is the first video stream, the one that was
		// measured (ffmpeg would pick the largest by default).
		"-map", "0:v:0",
		"-an", "-sn", "-dn",
		"-frames:v", "1",
		"-filter_threads", "1",
		"-vf", fmt.Sprintf("scale=w='min(%d,iw)':h=-2", wide),
		"-q:v", "4",
		"-f", "image2pipe", "-c:v", "mjpeg", "pipe:1",
	}, maxPosterBytes)
	if err != nil {
		return nil, s.failed("ffmpeg", res, err)
	}
	if len(res.Stdout) == 0 && res.SourceFailed {
		// ffmpeg may end without an error and without a frame on a cut input.
		return nil, errSourceFailed
	}
	return res.Stdout, nil
}
