package model3d

import (
	"bufio"
	"bytes"
	"compress/flate"
	"encoding/binary"
	"errors"
	"io"
	"strings"
)

// maxCentralDir bounds the central directory of a 3MF.
const maxCentralDir = 16 << 20

// zipDir is a zip file read by hand: the end record and the central
// directory are checked against Limits before anything else, and nothing is
// kept per entry. archive/zip is not used, since it keeps a structure per
// entry in memory and would read records past the announced count.
type zipDir struct {
	r            io.ReaderAt
	size         int64
	off, length  int64
	entries      int64
	inflatedLeft int64 // shared by every part: MaxInflated
}

type zipEntry struct {
	flags, method uint16
	comp, local   int64
}

func openZip(r io.ReaderAt, size int64, lim Limits) (*zipDir, error) {
	if size < 22 {
		return nil, corrupt("zip: too short")
	}
	tail := min(size, 22+65535)
	buf := make([]byte, tail)
	if err := readFull(r, buf, size-tail); err != nil {
		return nil, err
	}
	at := -1
	for i := len(buf) - 22; i >= 0; i-- {
		if binary.LittleEndian.Uint32(buf[i:]) == 0x06054b50 &&
			i+22+int(binary.LittleEndian.Uint16(buf[i+20:])) <= len(buf) {
			at = i
			break
		}
	}
	if at < 0 {
		return nil, corrupt("zip: no end record")
	}
	e := buf[at:]
	end := size - tail + int64(at)
	if binary.LittleEndian.Uint16(e[4:]) != 0 || binary.LittleEndian.Uint16(e[6:]) != 0 {
		return nil, corrupt("zip: several disks")
	}
	entries := uint64(binary.LittleEndian.Uint16(e[10:]))
	length := uint64(binary.LittleEndian.Uint32(e[12:]))
	off := uint64(binary.LittleEndian.Uint32(e[16:]))
	if entries == 0xffff || length == 0xffffffff || off == 0xffffffff {
		if end < 20 {
			return nil, corrupt("zip64: no locator")
		}
		var loc [20]byte
		if err := readFull(r, loc[:], end-20); err != nil {
			return nil, err
		}
		if binary.LittleEndian.Uint32(loc[:]) != 0x07064b50 {
			return nil, corrupt("zip64: no locator")
		}
		at := binary.LittleEndian.Uint64(loc[8:])
		if at > uint64(end-20) || uint64(end-20)-at < 56 {
			return nil, corrupt("zip64: end record out of the file")
		}
		var z [56]byte
		if err := readFull(r, z[:], int64(at)); err != nil { //nolint:gosec // at < end, checked above
			return nil, err
		}
		if binary.LittleEndian.Uint32(z[:]) != 0x06064b50 {
			return nil, corrupt("zip64: bad end record")
		}
		entries = binary.LittleEndian.Uint64(z[32:])
		length = binary.LittleEndian.Uint64(z[40:])
		off = binary.LittleEndian.Uint64(z[48:])
	}
	if entries > uint64(max(lim.MaxZipEntries, 0)) {
		return nil, tooLarge("zip: %d entries", entries)
	}
	if length > maxCentralDir {
		return nil, tooLarge("zip: central directory of %d bytes", length)
	}
	if off > uint64(end) || uint64(end)-off < length { //nolint:gosec // end ≥ 0, an offset in the file
		return nil, corrupt("zip: central directory out of the file")
	}
	return &zipDir{r: r, size: size, off: int64(off), length: int64(length), //nolint:gosec // both < size
		entries: int64(entries), inflatedLeft: lim.MaxInflated}, nil //nolint:gosec // ≤ MaxZipEntries
}

// find walks the central directory for name, compared as OPC part names:
// case-insensitive, without the leading slash.
func (z *zipDir) find(name string) (zipEntry, bool, error) {
	want := []byte(strings.TrimPrefix(name, "/"))
	br := bufio.NewReaderSize(io.NewSectionReader(z.r, z.off, z.length), 64<<10)
	var h [46]byte
	nameBuf := make([]byte, 0, 1<<10)
	for range z.entries {
		if _, err := io.ReadFull(br, h[:]); err != nil {
			return zipEntry{}, false, corrupt("zip: short central directory")
		}
		if binary.LittleEndian.Uint32(h[:]) != 0x02014b50 {
			return zipEntry{}, false, corrupt("zip: bad central record")
		}
		nl := int(binary.LittleEndian.Uint16(h[28:]))
		xl := int(binary.LittleEndian.Uint16(h[30:]))
		cl := int(binary.LittleEndian.Uint16(h[32:]))
		if nl != len(want) {
			if _, err := br.Discard(nl + xl + cl); err != nil {
				return zipEntry{}, false, corrupt("zip: short central directory")
			}
			continue
		}
		nameBuf = nameBuf[:nl]
		if _, err := io.ReadFull(br, nameBuf); err != nil {
			return zipEntry{}, false, corrupt("zip: short central directory")
		}
		if !bytes.EqualFold(nameBuf, want) {
			if _, err := br.Discard(xl + cl); err != nil {
				return zipEntry{}, false, corrupt("zip: short central directory")
			}
			continue
		}
		e := zipEntry{
			flags:  binary.LittleEndian.Uint16(h[8:]),
			method: binary.LittleEndian.Uint16(h[10:]),
			comp:   int64(binary.LittleEndian.Uint32(h[20:])),
			local:  int64(binary.LittleEndian.Uint32(h[42:])),
		}
		extra := make([]byte, xl)
		if _, err := io.ReadFull(br, extra); err != nil {
			return zipEntry{}, false, corrupt("zip: short central directory")
		}
		uncomp := binary.LittleEndian.Uint32(h[24:]) == 0xffffffff
		if uncomp || e.comp == 0xffffffff || e.local == 0xffffffff {
			if err := e.zip64(extra, uncomp); err != nil {
				return zipEntry{}, false, err
			}
		}
		return e, true, nil
	}
	return zipEntry{}, false, nil
}

// zip64 reads the sizes and offset the extended information field holds,
// in its order, only those whose 32-bit field is saturated.
func (e *zipEntry) zip64(extra []byte, uncomp bool) error {
	for len(extra) >= 4 {
		id := binary.LittleEndian.Uint16(extra)
		n := int(binary.LittleEndian.Uint16(extra[2:]))
		if 4+n > len(extra) {
			break
		}
		if id == 1 {
			f := extra[4 : 4+n]
			next := func() (int64, bool) {
				if len(f) < 8 {
					return 0, false
				}
				v := binary.LittleEndian.Uint64(f)
				f = f[8:]
				return int64(v), v <= 1<<62 //nolint:gosec // checked
			}
			ok := true
			if uncomp {
				_, ok = next()
			}
			if ok && e.comp == 0xffffffff {
				e.comp, ok = next()
			}
			if ok && e.local == 0xffffffff {
				e.local, ok = next()
			}
			if !ok {
				return corrupt("zip64: bad extra field")
			}
			return nil
		}
		extra = extra[4+n:]
	}
	return corrupt("zip64: no extra field")
}

// open streams the decompressed bytes of e, counted against MaxInflated
// with every other part. The sizes the zip announces never size a buffer.
func (z *zipDir) open(e zipEntry) (io.Reader, error) {
	if e.flags&1 != 0 {
		return nil, unsupported("zip: encrypted part")
	}
	var h [30]byte
	if e.local > z.size-30 {
		return nil, corrupt("zip: local header out of the file")
	}
	if err := readFull(z.r, h[:], e.local); err != nil {
		return nil, err
	}
	if binary.LittleEndian.Uint32(h[:]) != 0x04034b50 {
		return nil, corrupt("zip: bad local header")
	}
	data := e.local + 30 + int64(binary.LittleEndian.Uint16(h[26:])) + int64(binary.LittleEndian.Uint16(h[28:]))
	end, ok := add(data, e.comp)
	if !ok || end > z.size {
		return nil, corrupt("zip: part out of the file")
	}
	src := io.NewSectionReader(z.r, data, e.comp)
	var rd io.Reader
	switch e.method {
	case 0:
		rd = src
	case 8:
		rd = flate.NewReader(src)
	default:
		return nil, unsupported("zip: method %d", e.method)
	}
	return &inflated{r: rd, z: z}, nil
}

// errInflated stops a part once every part together passes MaxInflated.
var errInflated = tooLarge("3mf: more than its decompressed limit")

type inflated struct {
	r io.Reader
	z *zipDir
}

func (c *inflated) Read(p []byte) (int, error) {
	if c.z.inflatedLeft <= 0 {
		return 0, errInflated
	}
	p = p[:min(int64(len(p)), c.z.inflatedLeft)]
	n, err := c.r.Read(p)
	c.z.inflatedLeft -= int64(n)
	var ce flate.CorruptInputError
	if errors.As(err, &ce) || errors.Is(err, io.ErrUnexpectedEOF) {
		err = corrupt("zip: %v", err)
	}
	return n, err
}
