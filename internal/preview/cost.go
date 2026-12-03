package preview

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"math"
)

// header is what the first bytes of an image say of the memory its
// decoding takes, beyond its size.
type header struct {
	t string
	// JPEG: progressive, and the samples of one pixel, all components
	// together: 3 for 4:4:4 colour, 1.5 for 4:2:0, 1 for grey.
	progressive bool
	samples     float64
	// PNG: 16 bits per channel, and interlaced (Adam7).
	deep, interlaced bool
	// WebP: lossless (VP8L, or an extended file that may hold one).
	lossless bool
}

// Memory per pixel, in bytes, checked by TestMemoryNeedCoversDecoding: all
// that Make allocates (the garbage included, so more than the peak of the
// heap) stays within memoryNeed. Measured on 3000 × 2000 images (bytes a
// pixel, peak of the heap / all allocations): baseline JPEG 4:2:0 6.9 / 8.2,
// grey 5.4 / 7.7; progressive JPEG 4:4:4 19.0 / 21.7, 4:2:0 7.5 / 14.2,
// grey 5.4 / 11.7; PNG 8 bits 5.4 / 6.7, 16 bits 10.2 / 12.2, interlaced
// 7.0 / 10.5 and 14.0 / 18.5; GIF 2.4 / 3.7; lossless WebP 5.4 / 6.4.
//
//   - JPEG: Go's decoder keeps the image as Y, Cb, Cr planes (one byte a
//     sample); a progressive one also keeps every coefficient of every block
//     while the scans refine them, 4 bytes a sample. Then a rotated copy
//     (EXIF orientation, 4 bytes a pixel) and the resizing.
//   - PNG: the decoded image (4 bytes a pixel, 8 at 16 bits) and, for an
//     interlaced one, each of the 7 passes before they are merged.
//   - GIF: one byte a pixel (the first frame), and the resizing.
//   - WebP: 4:2:0 planes and alpha for a lossy one; 4 bytes a pixel, twice
//     over for the transforms, for a lossless one.
const (
	jpegSampleCost              = 1     // decoded planes, per sample
	jpegCoefficientCost         = 4     // progressive: coefficients, per sample
	jpegRest                    = 8     // the rotated copy and the resizing, per pixel
	pngPixel, pngDeep           = 4, 10 // 16 bits: 8, and its wider rows
	pngRest                     = 4
	gifCost                     = 6
	webpLossyCost, webpVP8LCost = 8, 12
	memoryOutput                = 5 << 20 // the 1024 thumbnail (4 MiB) and its encoding
	jpegHeaderMaxSamples        = 4
)

// memoryNeed is the memory, in bytes, that making the thumbnails of an
// image of px pixels described by h takes.
func memoryNeed(h header, px int64) int64 {
	var per float64
	switch h.t {
	case JPEG:
		s := h.samples
		if s <= 0 || s > jpegHeaderMaxSamples {
			s = jpegHeaderMaxSamples
		}
		per = jpegSampleCost*s + jpegRest
		if h.progressive {
			per += jpegCoefficientCost * s
		}
	case PNG:
		p := float64(pngPixel)
		if h.deep {
			p = pngDeep
		}
		if h.interlaced {
			p *= 2
		}
		per = p + pngRest
	case GIF:
		per = gifCost
	case WebP:
		per = webpLossyCost
		if h.lossless {
			per = webpVP8LCost
		}
	default:
		per = webpVP8LCost
	}
	need := int64(math.Ceil(per * float64(px)))
	if px > largeImage {
		// The 1024 thumbnail is a fixed cost; below, the rest per pixel
		// covers it (the image is copied, not shrunk).
		need += memoryOutput
	}
	return need
}

// largeImage is the size, in pixels, past which the 1024 thumbnail is
// counted on its own.
const largeImage = 1 << 20

var errHeader = errors.New("preview: cannot read the header")

// readHeader reads what memoryNeed needs from the start of an image of
// type t (the JPEG markers up to the frame header, a few bytes otherwise).
func readHeader(r io.Reader, t string) (header, error) {
	h := header{t: t}
	switch t {
	case JPEG:
		s := &jpegScanner{r: r}
		buf := make([]byte, 4<<10)
		for s.frame == nil {
			if _, err := s.Read(buf); err != nil {
				return h, errors.Join(ErrCorrupt, errHeader, err)
			}
		}
		h.progressive, h.samples = s.frame.progressive, s.frame.samples
	case PNG:
		var b [29]byte
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return h, errors.Join(ErrCorrupt, errHeader, err)
		}
		h.deep, h.interlaced = b[24] == 16, b[28] == 1
	case WebP:
		var b [16]byte
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return h, errors.Join(ErrCorrupt, errHeader, err)
		}
		h.lossless = !bytes.Equal(b[12:16], []byte("VP8 "))
	}
	return h, nil
}

// jpegFrame is the frame header of a JPEG.
type jpegFrame struct {
	progressive bool
	samples     float64
}

// jpegScanner passes a JPEG through and follows its markers: it reads the
// frame header and counts the scans, and fails the read that brings the
// scan after maxScans (tooMany). Bytes inside a segment (an EXIF block, a
// comment) and the entropy-coded data of a scan (where 0xFF is followed by
// 0x00, or is a restart marker) never count as markers.
type jpegScanner struct {
	r        io.Reader
	maxScans int

	state  int
	marker byte
	lenHi  byte
	left   int // bytes left in the segment
	seg    []byte
	scans  int
	frame  *jpegFrame
	// tooMany: the file has more than maxScans scans.
	tooMany bool
}

const (
	jsData  = iota // between segments, or in the data of a scan
	jsFF           // after 0xFF
	jsLenHi        // the length of a segment
	jsLenLo
	jsSeg // inside a segment
)

var errTooManyScans = errors.New("preview: too many scans")

func (s *jpegScanner) Read(p []byte) (int, error) {
	if s.tooMany {
		return 0, errTooManyScans
	}
	n, err := s.r.Read(p)
	s.feed(p[:n])
	if s.tooMany {
		return 0, errTooManyScans
	}
	return n, err
}

func (s *jpegScanner) feed(b []byte) {
	for len(b) > 0 && !s.tooMany {
		switch s.state {
		case jsData:
			i := bytes.IndexByte(b, 0xff)
			if i < 0 {
				return
			}
			b, s.state = b[i+1:], jsFF
			continue
		case jsFF:
			c := b[0]
			switch {
			case c == 0xff: // fill byte
			case c == 0x00, c >= 0xd0 && c <= 0xd9, c == 0x01:
				// Stuffed 0xFF, restart, start or end of image: no segment.
				s.state = jsData
			default:
				s.marker, s.state = c, jsLenHi
			}
		case jsLenHi:
			s.lenHi, s.state = b[0], jsLenLo
		case jsLenLo:
			s.left = int(binary.BigEndian.Uint16([]byte{s.lenHi, b[0]})) - 2
			s.seg, s.state = s.seg[:0], jsSeg
			if s.left <= 0 {
				s.endSegment()
			}
		case jsSeg:
			k := min(s.left, len(b))
			if isSOF(s.marker) && len(s.seg) < 6+3*255 {
				s.seg = append(s.seg, b[:min(k, 6+3*255-len(s.seg))]...)
			}
			s.left -= k
			b = b[k:]
			if s.left == 0 {
				s.endSegment()
			}
			continue
		}
		b = b[1:]
	}
}

func (s *jpegScanner) endSegment() {
	s.state = jsData
	switch {
	case isSOF(s.marker):
		s.frame = parseFrame(s.marker, s.seg)
	case s.marker == 0xda:
		s.scans++
		if s.maxScans > 0 && s.scans > s.maxScans {
			s.tooMany = true
		}
	}
}

// isSOF reports whether m starts a frame (SOF0 to SOF15, but DHT, JPG and
// DAC).
func isSOF(m byte) bool {
	return m >= 0xc0 && m <= 0xcf && m != 0xc4 && m != 0xc8 && m != 0xcc
}

// parseFrame reads a frame header: P, Y, X, Nf, then Nf × (id, H<<4|V, Tq).
func parseFrame(m byte, seg []byte) *jpegFrame {
	f := &jpegFrame{progressive: m == 0xc2 || m == 0xc6 || m == 0xca || m == 0xce, samples: jpegHeaderMaxSamples}
	if len(seg) < 6 {
		return f
	}
	nf := int(seg[5])
	if nf == 0 || len(seg) < 6+3*nf {
		return f
	}
	var hmax, vmax, sum int
	for i := range nf {
		hv := seg[6+3*i+1]
		h, v := int(hv>>4), int(hv&0x0f)
		hmax, vmax, sum = max(hmax, h), max(vmax, v), sum+h*v
	}
	if hmax == 0 || vmax == 0 {
		return f
	}
	f.samples = min(float64(sum)/float64(hmax*vmax), jpegHeaderMaxSamples)
	return f
}
