package tools

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addons/convert/actions"
)

func ptr[T any](v T) *T { return &v }

func TestCheckInput(t *testing.T) {
	jpg, _ := actions.Lookup("image.jpg")
	mp4, _ := actions.Lookup("video.mp4")
	mp3, _ := actions.Lookup("audio.mp3")
	pic := func(w, h int) Probe { return Probe{Streams: []Stream{{Type: "video", Width: w, Height: h}}} }
	cases := []struct {
		name string
		a    actions.Action
		p    Probe
		want error
	}{
		{"picture", jpg, pic(4000, 3000), nil},
		{"pixel bomb", jpg, pic(100000, 100000), errTooBig},
		{"no size", jpg, pic(0, 0), errUnreadble},
		{"sound as a picture", jpg, Probe{Streams: []Stream{{Type: "audio"}}}, errUnsupported},
		{"video", mp4, Probe{Duration: ptr(60.0), Streams: []Stream{{Type: "video", Width: 1280, Height: 720}, {Type: "audio"}}}, nil},
		{"too long", mp4, Probe{Duration: ptr(3 * 3600.0), Streams: []Stream{{Type: "video", Width: 64, Height: 48}}}, errTooLong},
		{"second stream huge", mp4, Probe{Streams: []Stream{{Type: "video", Width: 64, Height: 48}, {Type: "video", Width: 9000, Height: 9000}}}, errTooBig},
		{"sound", mp3, Probe{Duration: ptr(5.0), Streams: []Stream{{Type: "audio"}}}, nil},
		{"sound too long", mp3, Probe{Streams: []Stream{{Type: "audio", Duration: ptr(7 * 3600.0)}}}, errTooLong},
		{"video without sound to mp3", mp3, pic(64, 48), errUnsupported},
	}
	for _, c := range cases {
		if _, err := checkInput(c.a, actions.Options{}, c.p, 1<<40); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", c.name, err, c.want)
		}
	}
}

// A picture larger than its conversion holds in the service's memory is
// refused before ffmpeg runs, with the limit and how to raise it; a JPEG
// made smaller is measured as the decoder reads it.
func TestCheckInputMemory(t *testing.T) {
	webp, _ := actions.Lookup("image.webp")
	jpg, _ := actions.Lookup("image.jpg")
	photo := func(codec, pixFmt string) Probe {
		return Probe{Streams: []Stream{{Type: "video", Codec: codec, PixFmt: pixFmt, Width: 8000, Height: 6000}}}
	}
	const mem = DefaultConvertMemory
	_, err := checkInput(webp, actions.Options{}, photo("mjpeg", "yuvj420p"), mem)
	var ae *apiError
	if !errors.As(err, &ae) || ae.code != "too_large" || !strings.Contains(ae.msg, "48.0 megapixels") ||
		!strings.Contains(ae.msg, "512 MiB") || !strings.Contains(ae.msg, "mem_limit") {
		t.Fatalf("48 Mpixels to WebP in 512 MiB: %v", err)
	}
	if _, err := checkInput(webp, actions.Options{MaxSide: 1600}, photo("mjpeg", "yuvj420p"), mem); err != nil {
		t.Errorf("48 Mpixels JPEG to 1600 px, read at a quarter: %v", err)
	}
	if _, err := checkInput(webp, actions.Options{MaxSide: 1600}, photo("png", "rgb24"), mem); !errors.Is(err, errTooBig) && (!errors.As(err, &ae) || ae.code != "too_large") {
		t.Errorf("48 Mpixels PNG to 1600 px: %v", err)
	}
	if _, err := checkInput(webp, actions.Options{}, photo("mjpeg", "yuvj420p"), 4<<30); err != nil {
		t.Errorf("48 Mpixels with 4 GiB: %v", err)
	}
	twelve := Probe{Streams: []Stream{{Type: "video", Codec: "mjpeg", PixFmt: "yuvj420p", Width: 4000, Height: 3000}}}
	if _, err := checkInput(webp, actions.Options{}, twelve, mem); err != nil {
		t.Errorf("a 12 Mpixel photo to WebP: %v", err)
	}
	// The same size with an alpha channel needs more: deep.
	twelve.Streams[0].PixFmt, twelve.Streams[0].Codec = "rgba64be", "png"
	if _, err := checkInput(webp, actions.Options{}, twelve, mem); err == nil {
		t.Error("a 12 Mpixel 16-bit PNG with alpha to WebP was accepted in 512 MiB")
	}
	if _, err := checkInput(jpg, actions.Options{}, twelve, mem); err != nil {
		t.Errorf("the same to JPEG: %v", err)
	}
}

func TestCheckConversion(t *testing.T) {
	for _, c := range []struct {
		route string
		req   request
		ok    bool
	}{
		{"/v1/convert", request{Action: "image.webp", MaxSide: 1600}, true},
		{"/v1/convert", request{Action: "image.webp"}, true},
		{"/v1/convert", request{}, false},
		{"/v1/convert", request{Action: "../../bin/sh"}, false},
		{"/v1/convert", request{Action: "image.webp", MaxSide: 99999}, false},
		{"/v1/convert", request{Action: "video.mp4", MaxSide: 800}, false},
		{"/v1/convert", request{Action: "audio.mp3", MaxBytes: -1}, false},
		{"/v1/probe", request{}, true},
		{"/v1/probe", request{Action: "image.webp"}, false},
	} {
		if err := checkConversion(c.route, c.req); (err == nil) != c.ok {
			t.Errorf("%s %+v: %v, want ok=%v", c.route, c.req, err, c.ok)
		}
	}
}

// The frames written by the server are read back by the client: data in
// order, progress, and the last frame decides.
func TestFramesRoundTrip(t *testing.T) {
	httpController := func(w http.ResponseWriter) *http.ResponseController { return http.NewResponseController(w) }
	rec := httptest.NewRecorder()
	payload := bytes.Repeat([]byte("orrby"), 30000) // over one frame
	d := &dataWriter{fw: &frameWriter{w: rec, rc: httpController(rec)}}
	if _, err := d.Write(payload); err != nil {
		t.Fatal(err)
	}
	d.fw.progress(0.5)
	_ = d.fw.frame(frameDone, nil)
	var out bytes.Buffer
	var got []float64
	if err := readFrames(bytes.NewReader(rec.Body.Bytes()), &out, func(f float64) { got = append(got, f) }); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out.Bytes(), payload) || len(got) != 1 || got[0] != 0.5 {
		t.Fatalf("read %d bytes, progress %v", out.Len(), got)
	}
	// Cut before the last frame: a failure, whatever came before.
	cut := rec.Body.Bytes()[:rec.Body.Len()-5]
	if err := readFrames(bytes.NewReader(cut), &bytes.Buffer{}, nil); !errors.Is(err, errStreamCut) {
		t.Fatalf("cut stream: %v", err)
	}
	// An error frame becomes an *Error with its code.
	rec2 := httptest.NewRecorder()
	fw2 := &frameWriter{w: rec2, rc: httpController(rec2)}
	_ = fw2.frame(frameError, []byte(`{"error":"too_long","message":"x"}`))
	var te *Error
	if err := readFrames(bytes.NewReader(rec2.Body.Bytes()), &bytes.Buffer{}, nil); !errors.As(err, &te) || te.Code != "too_long" {
		t.Fatalf("error frame: %v", err)
	}
	// A frame that claims more than the cap is refused at its header, not
	// read until the stream ends.
	huge := append([]byte{frameData, 0, 0x10, 0, 1}, bytes.Repeat([]byte("x"), 2*maxFrame)...)
	var got2 bytes.Buffer
	if err := readFrames(bytes.NewReader(huge), &got2, nil); err == nil || errors.Is(err, errStreamCut) || got2.Len() != 0 {
		t.Fatalf("a huge frame: %v, %d bytes read", err, got2.Len())
	}
}

func TestProgressWriter(t *testing.T) {
	var rest bytes.Buffer
	var got []float64
	p := &progressWriter{rest: &rest, duration: 10, send: func(f float64) { got = append(got, f) }}
	_, _ = p.Write([]byte("frame=10\nout_time_us=2500000\nprogress=continue\n[mp4 @ 0x1] a real error line\nout_time_us=99000000\n"))
	if len(got) != 2 || got[0] != 0.25 || got[1] != 1 {
		t.Fatalf("progress %v", got)
	}
	if !strings.Contains(rest.String(), "a real error line") || strings.Contains(rest.String(), "out_time") {
		t.Fatalf("stderr kept %q", rest.String())
	}
}

// A file without a duration still sends a progress frame for each line of
// ffmpeg's progress: a long encode between two keyframes is not silence.
func TestProgressWriterWithoutDuration(t *testing.T) {
	var got []float64
	p := &progressWriter{rest: io.Discard, send: func(f float64) { got = append(got, f) }}
	_, _ = p.Write([]byte("out_time_us=2500000\nout_time_us=-9223372036854775807\nout_time_us=abc\nout_time_us=5000000\n"))
	if len(got) != 2 || got[0] != 0 || got[1] != 0 {
		t.Fatalf("progress %v, want two heartbeats of 0", got)
	}
}

// A service that answers 200, then stays silent, gives the job back: the
// call ends with "timeout" once the stream is silent for convertIdle, and
// once it lasts longer than convertLimit even when frames keep coming.
func TestConvertStopsAStuckService(t *testing.T) {
	for _, c := range []struct {
		name      string
		chatty    bool
		idle, max time.Duration
	}{
		{"silent after the header", false, 100 * time.Millisecond, time.Hour},
		{"progress forever", true, time.Hour, 300 * time.Millisecond},
	} {
		t.Run(c.name, func(t *testing.T) {
			left := make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				defer close(left)
				w.Header().Set("Content-Type", ConvertContentType)
				w.WriteHeader(http.StatusOK)
				fw := &frameWriter{w: w, rc: http.NewResponseController(w)}
				_ = fw.rc.Flush()
				for {
					select {
					case <-r.Context().Done():
						return
					case <-time.After(20 * time.Millisecond):
						if c.chatty {
							fw.last = time.Time{}
							fw.progress(0.1)
						}
					}
				}
			}))
			defer srv.Close()
			cl, err := NewClient(ClientConfig{ServiceURL: srv.URL, BlobBase: "http://127.0.0.1:1"})
			if err != nil {
				t.Fatal(err)
			}
			cl.convertIdle, cl.convertLimit = c.idle, c.max
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			ended := make(chan error, 1)
			go func() {
				ended <- cl.Convert(ctx, Grant{Sample: true}, ConvertOptions{Action: "image.webp"}, io.Discard)
			}()
			select {
			case err = <-ended:
			case <-time.After(5 * time.Second):
				t.Fatal("the conversion still runs after 5 s")
			}
			var te *Error
			if !errors.As(err, &te) || te.Code != "timeout" {
				t.Fatalf("err %v, want a timeout", err)
			}
			select {
			case <-left: // the service saw the call end
			case <-time.After(5 * time.Second):
				t.Fatal("the service's request was not cancelled")
			}
		})
	}
}
