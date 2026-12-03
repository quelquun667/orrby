package videopreviews

import (
	"bytes"
	"image"
	"image/jpeg"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
)

// uniformJPEG is a valid baseline gray JPEG of side x side pixels, all 128:
// every 8x8 block is "DC diff 0" (2 bits) + "EOB" (4 bits) with the standard
// tables Go's encoder writes, so 6 bits per block. A huge picture is a few
// kilobytes of it.
func uniformJPEG(t *testing.T, side int) []byte {
	t.Helper()
	small := image.NewGray(image.Rect(0, 0, 8, 8))
	for i := range small.Pix {
		small.Pix[i] = 128
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, small, &jpeg.Options{Quality: 82}); err != nil {
		t.Fatal(err)
	}
	b := buf.Bytes()
	sof := bytes.Index(b, []byte{0xff, 0xc0})
	sos := bytes.Index(b, []byte{0xff, 0xda})
	if sof < 0 || sos < 0 {
		t.Fatal("markers not found")
	}
	out := append([]byte{}, b[:sos]...)
	hi, lo := byte(side>>8&0xff), byte(side&0xff)
	out[sof+5], out[sof+6] = hi, lo // height
	out[sof+7], out[sof+8] = hi, lo // width
	sosLen := int(b[sos+2])<<8 | int(b[sos+3])
	out = append(out, b[sos:sos+2+sosLen]...)
	blocks := (side / 8) * (side / 8)
	if blocks%4 != 0 {
		t.Fatal("side must make a multiple of 4 blocks")
	}
	out = append(out, bytes.Repeat([]byte{0x28, 0xa2, 0x8a}, blocks/4)...)
	return append(out, 0xff, 0xd9)
}

// withComment inserts a COM segment (metadata) right after the SOI marker.
func withComment(jpg []byte, comment string) []byte {
	n := len(comment) + 2
	out := append([]byte{}, jpg[:2]...)
	out = append(out, 0xff, 0xfe, byte(n>>8&0xff), byte(n&0xff))
	out = append(out, comment...)
	return append(out, jpg[2:]...)
}

// A poster that declares a huge picture is refused from its header, before
// anything is decoded: it must not make Orrby allocate memory in proportion
// to the declared size (8192x8192 took 390 MiB and 2 s, 16384x16384 about
// 1 GiB, from 3 MB of JPEG).
func TestThumbnailsRefuseAPosterBombWithoutAllocatingIt(t *testing.T) {
	for _, side := range []int{8192, 16384, 2064} {
		bomb := uniformJPEG(t, side)
		var before, after runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&before)
		thumbs, err := thumbnails(bomb)
		runtime.ReadMemStats(&after)
		if err == nil || thumbs != nil {
			t.Fatalf("%dx%d poster: accepted (%d thumbnails)", side, side, len(thumbs))
		}
		if !strings.Contains(err.Error(), "too large") {
			t.Errorf("%dx%d poster: refused for another reason: %v", side, side, err)
		}
		if alloc := after.TotalAlloc - before.TotalAlloc; alloc > 4<<20 {
			t.Errorf("%dx%d poster (%d bytes): %d KiB allocated before the refusal", side, side, len(bomb), alloc>>10)
		}
	}
}

// The largest poster that is accepted is still decoded and scaled down.
func TestThumbnailsAcceptThePosterLimit(t *testing.T) {
	thumbs, err := thumbnails(uniformJPEG(t, maxPosterSide))
	if err != nil {
		t.Fatal(err)
	}
	if len(thumbs) != 2 || thumbs[0].Size != smallSize || thumbs[1].Size != largeSize {
		t.Fatalf("thumbnails: %+v", thumbs)
	}
}

// The bytes of the Tools service are never kept: a poster that is already
// small enough is encoded again too, so what it carries besides the picture
// (metadata, trailing bytes) never reaches the thumbnails.
func TestThumbnailsAreAlwaysEncodedAgain(t *testing.T) {
	const marker = "TOOLS-METADATA"
	for _, side := range []int{128, 256, 512, 1024} {
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, image.NewGray(image.Rect(0, 0, side, side)), nil); err != nil {
			t.Fatal(err)
		}
		in := append(withComment(buf.Bytes(), marker), "trailing"...)
		thumbs, err := thumbnails(in)
		if err != nil {
			t.Fatalf("%d px: %v", side, err)
		}
		for _, th := range thumbs {
			if bytes.Equal(th.Data, in) || bytes.Contains(th.Data, []byte(marker)) || bytes.Contains(th.Data, []byte("trailing")) {
				t.Errorf("%d px poster, %d thumbnail: the received bytes were kept", side, th.Size)
			}
			cfg, err := jpeg.DecodeConfig(bytes.NewReader(th.Data))
			if err != nil || max(cfg.Width, cfg.Height) > th.Size {
				t.Errorf("%d px poster, %d thumbnail: %+v, %v", side, th.Size, cfg, err)
			}
		}
		want := 1
		if side > smallSize {
			want = 2
		}
		if len(thumbs) != want {
			t.Errorf("%d px poster: %d thumbnails, want %d", side, len(thumbs), want)
		}
	}
}

// A refused poster is a counted try of that video (it is the file's fault,
// or the service's): the Tools service is not taken as down, and after
// maxAttempts the video is given up, and the other videos go on.
func TestAPosterBombIsACountedTry(t *testing.T) {
	e := newEnv(t, true)
	bad, good := e.video("a-bomb", 640, 360, 10), e.video("b-good", 640, 360, 10)
	e.tools.posterData = map[string][]byte{"a-bomb": uniformJPEG(t, 8192)}
	e.change(bad, addon.ChangeCreated)
	e.change(good, addon.ChangeCreated)
	e.tick()
	if got := e.count(`SELECT attempts FROM a_videopreviews_jobs WHERE node_id = 'a-bomb'`); got != 1 {
		t.Fatalf("attempts after the first tick: %d", got)
	}
	if e.media("b-good").State != stateReady {
		t.Fatalf("the other video: %+v", e.media("b-good"))
	}
	for range maxAttempts {
		e.later(time.Hour)
		e.tick()
	}
	if m := e.media("a-bomb"); m.State != stateFailed {
		t.Fatalf("after %d tries: %+v", maxAttempts, m)
	}
}
