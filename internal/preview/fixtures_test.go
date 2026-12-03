package preview

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"hash/crc32"
	"math/bits"
)

// Images the standard library cannot write: progressive JPEGs, interlaced
// PNGs and lossless WebPs, written by hand. Their pictures are flat (one
// grey), so that a large one is a small file; the decoders do the same work
// as for a photograph of that size.

// msbWriter writes the entropy-coded data of a JPEG: bits from the high
// end, 0xFF followed by 0x00, padded with ones.
type msbWriter struct {
	out []byte
	acc byte
	n   uint
}

func (w *msbWriter) put(v uint32, n uint) {
	for i := n; i > 0; i-- {
		w.acc = w.acc<<1 | byte(v>>(i-1)&1)
		if w.n++; w.n == 8 {
			w.out = append(w.out, w.acc)
			if w.acc == 0xff {
				w.out = append(w.out, 0)
			}
			w.acc, w.n = 0, 0
		}
	}
}

func (w *msbWriter) flush() []byte {
	for w.n != 0 {
		w.put(1, 1)
	}
	return w.out
}

func segment(b *bytes.Buffer, marker byte, data []byte) {
	b.Write([]byte{0xff, marker})
	_ = binary.Write(b, binary.BigEndian, uint16(len(data)+2)) //nolint:gosec // small segments
	b.Write(data)
}

// progressiveJPEG is a flat grey progressive JPEG of w × h: grey (nf 1) or
// colour (nf 3, 4:4:4, or 4:2:0 when sub), with one DC scan then scans-1 AC
// scans that each send nothing but end-of-band runs (a few bytes each, the
// cheap scans of a scan bomb).
func progressiveJPEG(w, h, nf int, sub bool, scans int) []byte {
	var b bytes.Buffer
	b.Write([]byte{0xff, 0xd8})
	segment(&b, 0xdb, append([]byte{0}, bytes.Repeat([]byte{1}, 64)...))
	hv := make([]int, nf)
	sof := []byte{8, byte(h >> 8), byte(h), byte(w >> 8), byte(w), byte(nf)} //nolint:gosec // test sizes
	hmax := 1
	for i := range nf {
		hv[i] = 1
		if sub && i == 0 {
			hv[i], hmax = 2, 2
		}
		sof = append(sof, byte(i+1), byte(hv[i]<<4|hv[i]), 0) //nolint:gosec // test sizes
	}
	segment(&b, 0xc2, sof)
	segment(&b, 0xc4, append(append([]byte{0x00, 1}, make([]byte, 15)...), 0))
	ac := []byte{0x10, 0, 0, 0, 15, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}
	for r := range 15 {
		ac = append(ac, byte(r<<4))
	}
	segment(&b, 0xc4, ac)

	// The DC scan: every block's difference is 0, the one-bit code "0".
	sos := []byte{byte(nf)} //nolint:gosec // test sizes
	for i := range nf {
		sos = append(sos, byte(i+1), 0)
	}
	segment(&b, 0xda, append(sos, 0, 0, 0))
	var dc msbWriter
	blocks := 0
	if nf == 1 {
		blocks = (w + 7) / 8 * ((h + 7) / 8)
	} else {
		perMCU := 0
		for _, f := range hv {
			perMCU += f * f
		}
		blocks = (w + 8*hmax - 1) / (8 * hmax) * ((h + 8*hmax - 1) / (8 * hmax)) * perMCU
	}
	dc.put(0, uint(blocks)%8)
	for range blocks / 8 {
		dc.put(0, 8)
	}
	b.Write(dc.flush())

	for i := range scans - 1 {
		c := i % nf
		cw, ch := (w*hv[c]+hmax-1)/hmax, (h*hv[c]+hmax-1)/hmax
		left := (cw + 7) / 8 * ((ch + 7) / 8)
		segment(&b, 0xda, []byte{1, byte(c + 1), 0, 1, 63, 0}) //nolint:gosec // c < 4 components
		var e msbWriter
		for left > 0 {
			v := min(left, 32767)
			r := bits.Len(uint(v)) - 1
			e.put(uint32(r), 4)            //nolint:gosec // r < 15
			e.put(uint32(v-1<<r), uint(r)) //nolint:gosec // v < 32768
			left -= v
		}
		b.Write(e.flush())
	}
	b.Write([]byte{0xff, 0xd9})
	return b.Bytes()
}

// interlacedPNG is a flat RGBA PNG of w × h, Adam7-interlaced, 8 or 16 bits.
func interlacedPNG(w, h, depth int) []byte {
	var b bytes.Buffer
	b.WriteString("\x89PNG\r\n\x1a\n")
	chunk := func(typ string, data []byte) {
		_ = binary.Write(&b, binary.BigEndian, uint32(len(data))) //nolint:gosec // test data
		b.WriteString(typ)
		b.Write(data)
		_ = binary.Write(&b, binary.BigEndian, crc32.ChecksumIEEE(append([]byte(typ), data...)))
	}
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:], uint32(w)) //nolint:gosec // test sizes
	binary.BigEndian.PutUint32(ihdr[4:], uint32(h)) //nolint:gosec // test sizes
	ihdr[8], ihdr[9], ihdr[12] = byte(depth), 6, 1  //nolint:gosec // depth is 8 or 16
	chunk("IHDR", ihdr)
	var z bytes.Buffer
	zw, _ := zlib.NewWriterLevel(&z, zlib.BestSpeed)
	px := 4 * depth / 8
	for _, p := range [][4]int{{0, 0, 8, 8}, {4, 0, 8, 8}, {0, 4, 4, 8}, {2, 0, 4, 4}, {0, 2, 2, 4}, {1, 0, 2, 2}, {0, 1, 1, 2}} {
		pw, ph := (w-p[0]+p[2]-1)/p[2], (h-p[1]+p[3]-1)/p[3]
		if pw <= 0 || ph <= 0 {
			continue
		}
		row := make([]byte, 1+pw*px)
		for range ph {
			_, _ = zw.Write(row)
		}
	}
	_ = zw.Close()
	chunk("IDAT", z.Bytes())
	chunk("IEND", nil)
	return b.Bytes()
}

// lsbWriter writes a VP8L bit stream: bits from the low end.
type lsbWriter struct {
	out []byte
	acc uint64
	n   uint
}

func (w *lsbWriter) put(v uint64, n uint) {
	w.acc |= v << w.n
	w.n += n
	for w.n >= 8 {
		w.out = append(w.out, byte(w.acc)) //nolint:gosec // the low byte
		w.acc >>= 8
		w.n -= 8
	}
}

// losslessWebP is a lossless WebP of w × h whose five prefix codes each
// have one symbol: every pixel costs no bit, so any size is a few bytes.
func losslessWebP(w, h int) []byte {
	var bw lsbWriter
	bw.put(0x2f, 8)
	bw.put(uint64(w-1), 14) //nolint:gosec // test sizes
	bw.put(uint64(h-1), 14) //nolint:gosec // test sizes
	bw.put(1, 1)            // alpha used
	bw.put(0, 3)            // version
	bw.put(0, 1)            // no transform
	bw.put(0, 1)            // no colour cache
	bw.put(0, 1)            // no meta prefix codes
	for range 5 {
		bw.put(1, 1) // simple code
		bw.put(0, 1) // one symbol
		bw.put(0, 1) // of one bit
		bw.put(0, 1) // symbol 0
	}
	bw.put(0, 7)
	data := bw.out
	if len(data)%2 == 1 {
		data = append(data, 0)
	}
	var b bytes.Buffer
	b.WriteString("RIFF")
	_ = binary.Write(&b, binary.LittleEndian, uint32(4+8+len(data))) //nolint:gosec // small
	b.WriteString("WEBPVP8L")
	_ = binary.Write(&b, binary.LittleEndian, uint32(len(data))) //nolint:gosec // small
	b.Write(data)
	return b.Bytes()
}
