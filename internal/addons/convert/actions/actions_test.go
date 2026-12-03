package actions

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestCatalogue(t *testing.T) {
	var ids []string
	for _, a := range All() {
		ids = append(ids, a.ID)
		if !strings.HasPrefix(a.ID, string(a.Family)+".") || !strings.HasPrefix(a.Ext, ".") || a.MIME == "" {
			t.Errorf("%s: id, extension or type badly formed: %+v", a.ID, a)
		}
		if a.Stream != "video" && a.Stream != "audio" {
			t.Errorf("%s: stream %q", a.ID, a.Stream)
		}
		if strings.Contains(a.Demuxers, "image2,") || strings.HasSuffix(a.Demuxers, "image2") ||
			strings.Contains(a.Demuxers, "hls") || strings.Contains(a.Demuxers, "concat") {
			t.Errorf("%s: a demuxer that opens other files: %s", a.ID, a.Demuxers)
		}
		if a.Family != Image && a.MaxDuration <= 0 {
			t.Errorf("%s: no duration limit", a.ID)
		}
	}
	if want := []string{"audio.mp3", "image.jpg", "image.png", "image.webp", "video.mp4"}; !slices.Equal(ids, want) {
		t.Fatalf("catalogue %v, want %v", ids, want)
	}
}

func TestForOffersByDetectedType(t *testing.T) {
	ids := func(mime string) []string {
		var out []string
		for _, a := range For(mime) {
			out = append(out, a.ID)
		}
		return out
	}
	cases := map[string][]string{
		"image/jpeg":               {"image.jpg", "image.png", "image.webp"},
		"IMAGE/PNG; charset=x":     {"image.jpg", "image.png", "image.webp"},
		"video/quicktime":          {"video.mp4"},
		"audio/flac":               {"audio.mp3"},
		"audio/mpeg":               nil, // an MP3 to MP3 only loses quality
		"application/pdf":          nil,
		"text/plain":               nil,
		"image/svg+xml":            nil, // a script, not pixels
		"application/x-mpegurl":    nil, // a playlist that names other URLs
		"application/octet-stream": nil,
	}
	for mime, want := range cases {
		if got := ids(mime); !slices.Equal(got, want) {
			t.Errorf("For(%q) = %v, want %v", mime, got, want)
		}
	}
	if FamilyOf("video/webm") != Video || FamilyOf("audio/x-wav") != Audio || FamilyOf("image/gif") != Image || FamilyOf("text/html") != "" {
		t.Error("FamilyOf is wrong")
	}
}

func TestValidate(t *testing.T) {
	webp, _ := Lookup("image.webp")
	mp4, _ := Lookup("video.mp4")
	for _, c := range []struct {
		a    Action
		o    Options
		mime string
		ok   bool
	}{
		{webp, Options{}, "image/jpeg", true},
		{webp, Options{MaxSide: 1600}, "image/jpeg", true},
		{webp, Options{MaxSide: MinSide}, "", true},
		{webp, Options{MaxSide: MaxSide}, "", true},
		{webp, Options{MaxSide: MinSide - 1}, "", false},
		{webp, Options{MaxSide: MaxSide + 1}, "", false},
		{webp, Options{MaxSide: -5}, "", false},
		{webp, Options{}, "image/webp", false}, // WebP to WebP needs a size
		{webp, Options{MaxSide: 800}, "image/webp", true},
		{mp4, Options{MaxSide: 800}, "video/mp4", false}, // a video takes no size
		{mp4, Options{}, "video/mp4", true},
	} {
		err := c.a.Validate(c.o, c.mime)
		if (err == nil) != c.ok || (err != nil && !errors.Is(err, ErrBadOption)) {
			t.Errorf("%s %+v on %q: %v, want ok=%v", c.a.ID, c.o, c.mime, err, c.ok)
		}
	}
}

// The arguments are fixed per action: only a validated number reaches
// them, they write to the pipe only, and they never read a second input.
func TestOutputArguments(t *testing.T) {
	webp, _ := Lookup("image.webp")
	args, err := webp.Output(Options{MaxSide: 1600}, Media{})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"-map", "0:v:0", "-frames:v", "1", "-an", "-sn", "-dn", "-threads", "1", "-filter_threads", "1",
		"-vf", "scale=w='min(1600,iw)':h='min(1600,ih)':force_original_aspect_ratio=decrease",
		"-c:v", "libwebp", "-quality", "82", "-f", "webp", "pipe:1"}
	if !slices.Equal(args, want) {
		t.Fatalf("webp args\n got %q\nwant %q", args, want)
	}
	if args, _ := webp.Output(Options{}, Media{}); slices.Contains(args, "-vf") {
		t.Fatalf("no size, no scale: %q", args)
	}
	if _, err := webp.Output(Options{MaxSide: 100000}, Media{}); !errors.Is(err, ErrBadOption) {
		t.Fatalf("size out of range: %v", err)
	}
	for _, a := range All() {
		args, err := a.Output(Options{MaxSide: map[bool]int{true: 640}[a.Resize]}, Media{})
		if err != nil {
			t.Fatalf("%s: %v", a.ID, err)
		}
		if args[len(args)-1] != "pipe:1" {
			t.Errorf("%s does not end on the pipe: %q", a.ID, args)
		}
		for _, x := range args {
			if x == "-i" || x == "-y" || strings.Contains(x, "file:") || strings.Contains(x, "movie=") ||
				strings.Contains(x, "amovie=") || strings.HasPrefix(x, "/") {
				t.Errorf("%s: argument %q could open or write a file", a.ID, x)
			}
		}
		// The output of a video or a sound stops at the action's limit,
		// whatever duration its header claims.
		if a.MaxDuration > 0 {
			i := slices.Index(args, "-t")
			if i < 0 || i+1 >= len(args) || args[i+1] != strconv.FormatFloat(a.MaxDuration, 'f', -1, 64) {
				t.Errorf("%s: no -t %v in %q", a.ID, a.MaxDuration, args)
			}
		} else if slices.Contains(args, "-t") {
			t.Errorf("%s: a picture has no -t: %q", a.ID, args)
		}
		if a.ID == "video.mp4" && !slices.Contains(args, "frag_keyframe+empty_moov+default_base_moof") {
			t.Errorf("video.mp4 must be fragmented to go through a pipe: %q", args)
		}
	}
}

// A picture's conversion has a pixel cap from the memory it may use; a
// JPEG made smaller is decoded smaller, never below the size asked.
func TestPictureMemory(t *testing.T) {
	webp, _ := Lookup("image.webp")
	mp4, _ := Lookup("video.mp4")
	const mem = 512 << 20
	plain, deep := webp.MaxPixels(mem, false), webp.MaxPixels(mem, true)
	if plain != (mem-PictureOverhead)/webpCost || deep != (mem-PictureOverhead)/webpDeepCost || deep >= plain {
		t.Fatalf("webp caps %d and %d", plain, deep)
	}
	// A 12 Mpixel phone photo converts at full size in the default 512 MiB.
	if plain < 4000*3000 {
		t.Errorf("a 12 Mpixel photo is refused: cap %d", plain)
	}
	if mp4.MaxPixels(mem, false) != 0 || webp.MaxPixels(PictureOverhead/2, false) != 0 {
		t.Error("a video has no picture cap, and less memory than the overhead takes nothing")
	}
	photo := Media{Width: 8000, Height: 6000, Codec: "mjpeg"}
	for _, c := range []struct {
		side   int
		m      Media
		lowres string
		pixels int64
	}{
		{0, photo, "", 48e6},
		{1600, photo, "2", 2000 * 1500},
		{1000, photo, "3", 1000 * 750},
		{4000, photo, "1", 4000 * 3000},
		{4001, photo, "", 48e6},
		{1600, Media{Width: 8000, Height: 6000, Codec: "png"}, "", 48e6},
		{1600, Media{Width: 4001, Height: 3001, Codec: "mjpeg"}, "1", 2001 * 1501},
	} {
		args := webp.Input(Options{MaxSide: c.side}, c.m)
		got := ""
		if len(args) == 2 && args[0] == "-lowres" {
			got = args[1]
		} else if len(args) != 0 {
			t.Errorf("%d %+v: input %q", c.side, c.m, args)
		}
		if got != c.lowres || webp.DecodedPixels(Options{MaxSide: c.side}, c.m) != c.pixels {
			t.Errorf("%d %+v: lowres %q, %d pixels; want %q, %d", c.side, c.m, got, webp.DecodedPixels(Options{MaxSide: c.side}, c.m), c.lowres, c.pixels)
		}
	}
	if args := mp4.Input(Options{}, Media{Width: 8000, Height: 6000, Codec: "mjpeg"}); args != nil {
		t.Errorf("a video is decoded whole: %q", args)
	}
}
