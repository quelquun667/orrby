package preview

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"strings"
	"testing"
	"time"

	"golang.org/x/sync/semaphore"
)

// Real small files of each sort, made by the standard encoders.

func picture(w, h int, alpha uint8) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			// The left half red, the right half blue: an orientation shows.
			c := color.NRGBA{R: 220, B: 20, A: alpha}
			if x >= w/2 {
				c = color.NRGBA{R: 20, B: 220, A: alpha}
			}
			img.SetNRGBA(x, y, c)
		}
	}
	return img
}

func pngFile(t *testing.T, w, h int, alpha uint8) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, picture(w, h, alpha)); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func jpegFile(t *testing.T, w, h int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, picture(w, h, 0xff), nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func gifFile(t *testing.T) []byte {
	t.Helper()
	pal := color.Palette{color.Black, color.White}
	a := image.NewPaletted(image.Rect(0, 0, 40, 20), pal)
	b := image.NewPaletted(image.Rect(0, 0, 40, 20), pal)
	for i := range b.Pix {
		b.Pix[i] = 1
	}
	var out bytes.Buffer
	if err := gif.EncodeAll(&out, &gif.GIF{Image: []*image.Paletted{a, b}, Delay: []int{10, 10}}); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// webpLossless and webpLossy are 1 × 1 WebP files (the ones browsers'
// feature tests use).
var (
	webpLossless, _ = base64.StdEncoding.DecodeString("UklGRhoAAABXRUJQVlA4TA0AAAAvAAAAEAcQERGIiP4HAA==")
	webpLossy, _    = base64.StdEncoding.DecodeString("UklGRiIAAABXRUJQVlA4IBYAAAAwAQCdASoBAAEADsD+JaQAA3AAAAAA")
)

// withOrientation inserts an EXIF APP1 segment with the given orientation
// right after the SOI marker of a JPEG.
func withOrientation(j []byte, o uint16) []byte {
	var tiff bytes.Buffer
	tiff.WriteString("MM\x00\x2a\x00\x00\x00\x08")
	_ = binary.Write(&tiff, binary.BigEndian, uint16(1))                       // one entry
	_ = binary.Write(&tiff, binary.BigEndian, []uint16{0x0112, 3, 0, 1, o, 0}) // tag, SHORT, count 1, value
	_ = binary.Write(&tiff, binary.BigEndian, uint32(0))                       // no next IFD
	payload := append([]byte("Exif\x00\x00"), tiff.Bytes()...)
	seg := []byte{0xff, 0xe1, 0, 0}
	binary.BigEndian.PutUint16(seg[2:], uint16(len(payload)+2)) //nolint:gosec // a few bytes
	out := append([]byte{}, j[:2]...)
	out = append(out, seg...)
	out = append(out, payload...)
	return append(out, j[2:]...)
}

// pngBomb is a PNG whose header announces w × h pixels, followed by an
// IDAT of zeros that would inflate to gigabytes.
func pngBomb(w, h uint32) []byte {
	var b bytes.Buffer
	b.WriteString("\x89PNG\r\n\x1a\n")
	chunk := func(typ string, data []byte) {
		_ = binary.Write(&b, binary.BigEndian, uint32(len(data))) //nolint:gosec // small chunks
		b.WriteString(typ)
		b.Write(data)
		_ = binary.Write(&b, binary.BigEndian, crc32.ChecksumIEEE(append([]byte(typ), data...)))
	}
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:], w)
	binary.BigEndian.PutUint32(ihdr[4:], h)
	ihdr[8], ihdr[9] = 8, 6 // 8-bit RGBA
	chunk("IHDR", ihdr)
	chunk("IDAT", make([]byte, 64))
	chunk("IEND", nil)
	return b.Bytes()
}

func TestDetect(t *testing.T) {
	pdf := []byte("%PDF-1.7\n%\xe2\xe3\xcf\xd3\n1 0 obj\n<< /Type /Catalog >>\nendobj\n")
	heic := append([]byte("\x00\x00\x00\x18ftypheic\x00\x00\x00\x00mif1heic"), make([]byte, 16)...)
	avif := append([]byte("\x00\x00\x00\x1cftypavif\x00\x00\x00\x00avifmif1miaf"), make([]byte, 16)...)
	html := []byte("<!DOCTYPE html><html><body><script>alert(1)</script></body></html>")
	svg := []byte("<?xml version=\"1.0\"?>\n<!-- logo -->\n<svg xmlns=\"http://www.w3.org/2000/svg\" onload=\"alert(1)\"/>")
	tests := []struct {
		name string
		head []byte
		want string
	}{
		{"photo.png", pngFile(t, 4, 4, 0xff), PNG},
		{"photo.jpg", jpegFile(t, 4, 4), JPEG},
		{"anim.gif", gifFile(t), GIF},
		{"a.webp", webpLossless, WebP},
		{"b.webp", webpLossy, WebP},
		{"doc.pdf", pdf, PDF},
		{"IMG_1.HEIC", heic, HEIC},
		{"x.avif", avif, AVIF},
		{"logo.svg", svg, SVG},
		{"README.md", []byte("# Title\n\nSome *text*.\n"), MD},
		{"main.go", []byte("package main\n\nfunc main() {}\n"), "text/x-go"},
		{"data.json", []byte(`{"a": [1, 2]}`), JSON},
		{"notes.txt", []byte("plain words\n"), Text},
		{"page.html", html, HTML},
		// Disguises: the content wins over the name.
		{"cat.png", html, HTML},
		{"notes.txt", pngFile(t, 4, 4, 0xff), PNG},
		{"image.jpg", svg, SVG},
		{"report.pdf", []byte("just text, not a PDF\n"), Text},
		{"page.md", html, HTML},
		// Bytes nothing recognises: the extension names them, unless it
		// claims a type the viewer would show.
		{"blob.bin", []byte{0, 1, 2, 3, 0xfe, 0xff}, Octet},
		{"fake.png", []byte{0, 1, 2, 3, 0xfe, 0xff}, Octet},
		{"fake.pdf", []byte{0, 1, 2, 3, 0xfe, 0xff}, Octet},
		{"a.docx", []byte("PK\x03\x04\x14\x00\x06\x00\x08\x00\x00\x00!\x00"), "application/vnd.openxmlformats-officedocument.wordprocessingml.document"},
		// Empty files: only the name.
		{"empty.go", nil, "text/x-go"},
		{"empty.dat", nil, Octet},
	}
	for _, tt := range tests {
		if got := Detect(tt.name, tt.head); got != tt.want {
			t.Errorf("Detect(%q) = %q, want %q", tt.name, got, tt.want)
		}
	}
}

// ReadHead never reads more than HeadSize bytes, whatever the file's size.
func TestReadHeadReadsAtMostHeadSize(t *testing.T) {
	r := &countingReader{r: strings.NewReader(strings.Repeat("x", 10<<20))}
	head, err := ReadHead(r)
	if err != nil || len(head) != HeadSize {
		t.Fatalf("ReadHead() = %d bytes, %v", len(head), err)
	}
	if r.n > HeadSize {
		t.Errorf("read %d bytes, want at most %d", r.n, HeadSize)
	}
	short, err := ReadHead(strings.NewReader("abc"))
	if err != nil || string(short) != "abc" {
		t.Errorf("short file: %q, %v", short, err)
	}
}

type countingReader struct {
	r io.Reader
	n int
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}

func TestView(t *testing.T) {
	tests := []struct {
		mime, ctype string
		inline      bool
	}{
		{PNG, PNG, true}, {JPEG, JPEG, true}, {GIF, GIF, true}, {WebP, WebP, true}, {AVIF, AVIF, true}, {PDF, PDF, true},
		{HTML, "text/plain; charset=utf-8", true},
		{SVG, "text/plain; charset=utf-8", true},
		{"text/html; charset=utf-8", "text/plain; charset=utf-8", true},
		{"text/x-go", "text/plain; charset=utf-8", true},
		{JSON, "text/plain; charset=utf-8", true},
		{"application/xhtml+xml", "text/plain; charset=utf-8", true},
		{HEIC, Octet, false},
		{"application/zip", Octet, false},
		{Matroska, Octet, false},
		{"video/quicktime", Octet, false},
		{"", Octet, false},
	}
	for _, tt := range tests {
		ct, inline := View(tt.mime)
		if ct != tt.ctype || inline != tt.inline {
			t.Errorf("View(%q) = %q, %v; want %q, %v", tt.mime, ct, inline, tt.ctype, tt.inline)
		}
	}
}

func TestInitialState(t *testing.T) {
	for mime, want := range map[string]string{
		PNG: StatePending, JPEG: StatePending, GIF: StatePending, WebP: StatePending,
		HEIC: StateFailed, AVIF: StateFailed, SVG: StateFailed,
		PDF: StateNone, Text: StateNone, "": StateNone,
	} {
		if got := InitialState(mime); got != want {
			t.Errorf("InitialState(%q) = %q, want %q", mime, got, want)
		}
	}
}

func makeThumbs(t *testing.T, data []byte, mime string) ([]Thumb, error) {
	t.Helper()
	return Make(t.Context(), bytes.NewReader(data), mime, DefaultLimits, nil, 0)
}

func decoded(t *testing.T, th Thumb) image.Image {
	t.Helper()
	img, _, err := image.Decode(bytes.NewReader(th.Data))
	if err != nil {
		t.Fatalf("thumbnail %d does not decode: %v", th.Size, err)
	}
	return img
}

func TestMakeSizesAndFormats(t *testing.T) {
	// A large opaque PNG: 256 and 1024, as JPEG.
	ths, err := makeThumbs(t, pngFile(t, 2000, 1000, 0xff), PNG)
	if err != nil || len(ths) != 2 {
		t.Fatalf("Make(2000×1000) = %d thumbs, %v", len(ths), err)
	}
	for i, want := range [][3]int{{256, 256, 128}, {1024, 1024, 512}} {
		th := ths[i]
		if th.Size != want[0] || th.Width != want[1] || th.Height != want[2] || th.ContentType != JPEG {
			t.Errorf("thumb %d = %d %d×%d %s, want %v JPEG", i, th.Size, th.Width, th.Height, th.ContentType, want)
		}
		if b := decoded(t, th).Bounds(); b.Dx() != want[1] || b.Dy() != want[2] {
			t.Errorf("thumb %d decodes as %v", i, b)
		}
	}
	// Transparency: PNG.
	ths, err = makeThumbs(t, pngFile(t, 300, 300, 0x80), PNG)
	if err != nil || len(ths) != 2 || ths[0].ContentType != PNG || ths[1].ContentType != PNG {
		t.Fatalf("transparent PNG: %+v, %v", ths, err)
	}
	// Small image: only the 256 one, never enlarged.
	ths, err = makeThumbs(t, jpegFile(t, 100, 60), JPEG)
	if err != nil || len(ths) != 1 || ths[0].Size != 256 || ths[0].Width != 100 || ths[0].Height != 60 {
		t.Fatalf("small JPEG: %+v, %v", ths, err)
	}
	// GIF: the first frame (black), not the second (white).
	ths, err = makeThumbs(t, gifFile(t), GIF)
	if err != nil || len(ths) != 1 {
		t.Fatalf("GIF: %+v, %v", ths, err)
	}
	if r, _, _, _ := decoded(t, ths[0]).At(5, 5).RGBA(); r > 0x2000 {
		t.Errorf("GIF thumbnail is not the first frame (red %#x)", r)
	}
	// WebP, lossless and lossy.
	for _, w := range [][]byte{webpLossless, webpLossy} {
		ths, err = makeThumbs(t, w, WebP)
		if err != nil || len(ths) != 1 || ths[0].Width != 1 {
			t.Errorf("WebP: %+v, %v", ths, err)
		}
	}
}

// EXIF orientation 6 (turn 90° clockwise): a 40 × 20 photo is shown 20 × 40,
// its left half (red) on top.
func TestMakeOrientation(t *testing.T) {
	ths, err := makeThumbs(t, withOrientation(jpegFile(t, 40, 20), 6), JPEG)
	if err != nil || len(ths) != 1 {
		t.Fatalf("Make() = %+v, %v", ths, err)
	}
	img := decoded(t, ths[0])
	if b := img.Bounds(); b.Dx() != 20 || b.Dy() != 40 {
		t.Fatalf("oriented thumbnail is %v, want 20×40", b)
	}
	r, _, bl, _ := img.At(10, 5).RGBA()
	if r < bl {
		t.Errorf("top of the oriented thumbnail is not red: r=%#x b=%#x", r, bl)
	}
}

// A decompression bomb: a PNG announcing 50 000 × 50 000 pixels is refused
// from its header, at once, without decoding (which would allocate 10 GB).
func TestMakeRefusesBombFromHeader(t *testing.T) {
	bomb := pngBomb(50_000, 50_000)
	start := time.Now()
	_, err := makeThumbs(t, bomb, PNG)
	if !errors.Is(err, ErrTooLarge) {
		t.Fatalf("Make(bomb) error = %v, want ErrTooLarge", err)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("refusing the bomb took %v", d)
	}
	// Under the pixel cap but over the memory budget: refused too.
	mem := semaphore.NewWeighted(1 << 20)
	_, err = Make(t.Context(), bytes.NewReader(pngFile(t, 400, 400, 0xff)), PNG, DefaultLimits, mem, 1<<20)
	if !errors.Is(err, ErrTooLarge) {
		t.Errorf("over the memory budget: error = %v, want ErrTooLarge", err)
	}
	// Within both: made, and the budget is given back.
	if _, err := Make(t.Context(), bytes.NewReader(pngFile(t, 100, 100, 0xff)), PNG, DefaultLimits, mem, 1<<20); err != nil {
		t.Fatal(err)
	}
	if !mem.TryAcquire(1 << 20) {
		t.Error("the memory budget was not given back")
	}
}

// The memory budget is shared: a second image waits for the first, and
// gives up when its context ends.
func TestMakeWaitsForMemory(t *testing.T) {
	mem := semaphore.NewWeighted(1 << 20)
	if !mem.TryAcquire(500_000) { // 300 × 300 needs 720 000 of the rest
		t.Fatal("acquire")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	_, err := Make(ctx, bytes.NewReader(pngFile(t, 300, 300, 0xff)), PNG, DefaultLimits, mem, 1<<20)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("error = %v, want the context's", err)
	}
}

func TestMakeCorrupt(t *testing.T) {
	full := pngFile(t, 300, 200, 0xff)
	j := jpegFile(t, 300, 200)
	for name, data := range map[string][]byte{
		"truncated PNG":  full[:len(full)/2],
		"truncated JPEG": j[:len(j)/3],
		"header only":    full[:40],
		"damaged PNG":    append(append([]byte{}, full[:60]...), bytes.Repeat([]byte{0x55}, len(full)-60)...),
		"not an image":   []byte("hello"),
		"empty":          nil,
	} {
		if _, err := makeThumbs(t, data, PNG); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: error = %v, want ErrCorrupt", name, err)
		}
	}
	if _, err := makeThumbs(t, []byte("whatever"), HEIC); !errors.Is(err, ErrUnsupported) {
		t.Errorf("HEIC: error = %v, want ErrUnsupported", err)
	}
}

// A file larger than MaxSourceBytes is never read past it: a source that
// fails after the limit is not reached, and the image is refused as corrupt
// (cut). This is also the case where the size in the index lies (the file
// grew after the scan).
func TestMakeReadsAtMostMaxSourceBytes(t *testing.T) {
	data := pngFile(t, 600, 600, 0xff)
	lim := Limits{MaxPixels: DefaultLimits.MaxPixels, MaxSourceBytes: int64(len(data) / 2)}
	src := &guardedSeeker{ReadSeeker: bytes.NewReader(data), limit: lim.MaxSourceBytes}
	_, err := Make(t.Context(), src, PNG, lim, nil, 0)
	if !errors.Is(err, ErrCorrupt) {
		t.Errorf("error = %v, want ErrCorrupt", err)
	}
	if src.overread {
		t.Error("Make read past MaxSourceBytes")
	}
}

type guardedSeeker struct {
	io.ReadSeeker
	limit    int64
	pos      int64
	overread bool
}

func (g *guardedSeeker) Read(p []byte) (int, error) {
	n, err := g.ReadSeeker.Read(p)
	g.pos += int64(n)
	if g.pos > g.limit {
		g.overread = true
	}
	return n, err
}

func (g *guardedSeeker) Seek(off int64, whence int) (int64, error) {
	p, err := g.ReadSeeker.Seek(off, whence)
	g.pos = p
	return p, err
}
