package archive

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"io"
	"math"
	"strings"
	"time"
	"unicode/utf8"
)

// The ZIP records read here (APPNOTE.TXT, sections 4.3.12 to 4.3.16).
const (
	eocdSig     = 0x06054b50 // end of central directory
	eocdLen     = 22
	loc64Sig    = 0x07064b50 // ZIP64 end of central directory locator
	loc64Len    = 20
	eocd64Sig   = 0x06064b50 // ZIP64 end of central directory record
	eocd64Len   = 56
	cdHeaderSig = 0x02014b50 // central directory file header
	cdHeaderLen = 46

	// tailLen is what one read of the file's end takes: the end record with
	// the longest comment, and the ZIP64 locator and record before it.
	tailLen = eocd64Len + loc64Len + eocdLen + math.MaxUint16

	// cdBuffer is the read size through the central directory: on S3, one
	// GET streams it all, the buffer only sets the size of each read.
	cdBuffer = 64 << 10

	// Bit 0 of the flags: encrypted; bit 11: the name is UTF-8.
	flagEncrypted = 0x1
	flagUTF8      = 0x800

	// Extra fields.
	extraZip64       = 0x0001
	extraNTFS        = 0x000a
	extraExtTime     = 0x5455
	extraUnicodePath = 0x7075
)

var le = binary.LittleEndian

// errZipFormat is a ZIP whose records do not hold together.
var errZipFormat = errors.New("archive: not a valid ZIP")

// zip lists a ZIP from its central directory, without seeking around: one
// read of the tail (end record and ZIP64 records), then the directory in
// one stream, or nothing more when the tail already holds it. On S3 that is
// two GETs (three for a ZIP with data in front whose offsets disagree).
func (l *lister) zip(size int64) error {
	if size < eocdLen {
		return errZipFormat
	}
	tail := make([]byte, min(size, tailLen))
	tailStart := size - int64(len(tail))
	if err := l.src.readAt(tail, tailStart); err != nil {
		return err
	}
	at := findEnd(tail)
	if at < 0 {
		return errZipFormat
	}
	end := tail[at:]
	records := uint64(le.Uint16(end[10:]))
	cdSize := uint64(le.Uint32(end[12:]))
	cdOff := uint64(le.Uint32(end[16:]))
	dirEnd := tailStart + int64(at)

	if records == math.MaxUint16 || cdSize == math.MaxUint32 || cdOff == math.MaxUint32 {
		// Maybe ZIP64: its locator sits right before the end record.
		if at >= loc64Len && le.Uint32(tail[at-loc64Len:]) == loc64Sig {
			rec, recAt, err := l.zip64Record(tail, tailStart, at)
			if err != nil {
				return err
			}
			records, cdSize, cdOff = le.Uint64(rec[32:]), le.Uint64(rec[40:]), le.Uint64(rec[48:])
			dirEnd = recAt
		}
	}
	index := uint64(max(l.lim.Index, 0)) //nolint:gosec // not negative
	if cdSize > index {
		return ErrTooLarge
	}
	// The directory ends where the end records start; offsets that say
	// otherwise come from data in front of the archive (a self-extracting
	// file), so the directory is found from its end.
	cdStart := dirEnd - int64(cdSize)          //nolint:gosec // at most Limits.Index
	if cdStart < 0 || cdOff > uint64(dirEnd) { //nolint:gosec // an offset in the file, not negative
		return errZipFormat
	}
	if base := cdStart - int64(cdOff); base > 0 { //nolint:gosec // at most dirEnd
		// As archive/zip: some writers get the size wrong, not the offset;
		// a directory where the offset says wins.
		if ok, err := l.isHeaderAt(tail, tailStart, int64(cdOff)); err != nil { //nolint:gosec // at most dirEnd
			return err
		} else if ok {
			cdStart = int64(cdOff)            //nolint:gosec // at most dirEnd
			cdSize = uint64(dirEnd - cdStart) //nolint:gosec // cdStart is at most dirEnd
			if cdSize > index {
				return ErrTooLarge
			}
		}
	}

	var dir io.Reader
	if cdStart >= tailStart {
		dir = bytes.NewReader(tail[cdStart-tailStart : cdStart-tailStart+int64(cdSize)]) //nolint:gosec // inside the tail
	} else {
		if err := l.src.seek(cdStart); err != nil {
			return err
		}
		dir = bufio.NewReaderSize(io.LimitReader(l.src, int64(cdSize)), cdBuffer) //nolint:gosec // at most Limits.Index
	}
	return l.zipEntries(dir, records)
}

// findEnd is the offset of the end of central directory record in tail,
// the last one whose comment fits in the file; -1 when there is none.
func findEnd(tail []byte) int {
	for i := len(tail) - eocdLen; i >= 0; i-- {
		if le.Uint32(tail[i:]) == eocdSig && i+eocdLen+int(le.Uint16(tail[i+20:])) <= len(tail) {
			return i
		}
	}
	return -1
}

// zip64Record reads the ZIP64 end record: right before its locator (where
// writers put it, and where it is even with data in front of the archive),
// or else where the locator says, which may cost one more read.
func (l *lister) zip64Record(tail []byte, tailStart int64, at int) ([]byte, int64, error) {
	if before := at - loc64Len - eocd64Len; before >= 0 && le.Uint32(tail[before:]) == eocd64Sig {
		return tail[before : before+eocd64Len], tailStart + int64(before), nil
	}
	off := le.Uint64(tail[at-loc64Len+8:])
	if off > uint64(tailStart)+uint64(at) { //nolint:gosec // offsets in the file, not negative
		return nil, 0, errZipFormat
	}
	rec := make([]byte, eocd64Len)
	if err := l.src.readAt(rec, int64(off)); err != nil { //nolint:gosec // checked above
		return nil, 0, err
	}
	if le.Uint32(rec) != eocd64Sig {
		return nil, 0, errZipFormat
	}
	return rec, int64(off), nil //nolint:gosec // checked above
}

// isHeaderAt reports whether a central directory header starts at off.
func (l *lister) isHeaderAt(tail []byte, tailStart, off int64) (bool, error) {
	if off >= tailStart && off+4 <= tailStart+int64(len(tail)) {
		return le.Uint32(tail[off-tailStart:]) == cdHeaderSig, nil
	}
	var sig [4]byte
	if err := l.src.readAt(sig[:], off); err != nil {
		if l.src.err != nil || l.ctx.Err() != nil {
			return false, err
		}
		return false, nil
	}
	return le.Uint32(sig[:]) == cdHeaderSig, nil
}

// zipEntries reads the central directory headers from dir until its end,
// a limit, or damage. records is how many the end record announced: fewer
// headers than that is damage.
func (l *lister) zipEntries(dir io.Reader, records uint64) error {
	var h [cdHeaderLen]byte
	var seen uint64
	for {
		if err := l.ctx.Err(); err != nil {
			return err
		}
		if _, err := io.ReadFull(dir, h[:]); err != nil {
			if errors.Is(err, io.EOF) && seen >= records {
				return nil
			}
			return errors.Join(errZipFormat, err)
		}
		if le.Uint32(h[:]) != cdHeaderSig {
			if seen >= records {
				return nil // records past the directory's end, not entries
			}
			return errZipFormat
		}
		seen++
		var (
			madeBy     = le.Uint16(h[4:]) >> 8
			flags      = le.Uint16(h[8:])
			modTime    = le.Uint16(h[12:])
			modDate    = le.Uint16(h[14:])
			size       = uint64(le.Uint32(h[24:]))
			nameLen    = int(le.Uint16(h[28:]))
			extraLen   = int(le.Uint16(h[30:]))
			commentLen = int(le.Uint16(h[32:]))
			attrs      = le.Uint32(h[38:])
		)
		buf := make([]byte, nameLen+extraLen)
		if _, err := io.ReadFull(dir, buf); err != nil {
			return errors.Join(errZipFormat, err)
		}
		if _, err := io.CopyN(io.Discard, dir, int64(commentLen)); err != nil {
			return errors.Join(errZipFormat, err)
		}
		rawName, extra := buf[:nameLen], buf[nameLen:]
		name := zipName(rawName, flags&flagUTF8 != 0)
		mod := dosTime(modDate, modTime)
		var exactMod time.Time
		for id, data := range extraFields(extra) {
			switch id {
			case extraZip64:
				if size == math.MaxUint32 && len(data) >= 8 {
					size = le.Uint64(data)
				}
			case extraExtTime:
				// Flags, then the modification time in Unix seconds.
				if len(data) >= 5 && data[0]&1 != 0 {
					exactMod = time.Unix(int64(int32(le.Uint32(data[1:]))), 0) //nolint:gosec // a signed field
				}
			case extraNTFS:
				if t, ok := ntfsTime(data); ok && exactMod.IsZero() {
					exactMod = t
				}
			case extraUnicodePath:
				// Version 1, the CRC-32 of the header's name, the UTF-8 name:
				// valid only while the header's name is the one it was made for.
				if len(data) > 5 && data[0] == 1 && le.Uint32(data[1:]) == crc32.ChecksumIEEE(rawName) && utf8.Valid(data[5:]) {
					name = string(data[5:])
				}
			}
		}
		if !exactMod.IsZero() {
			mod = exactMod
		}
		isDir := strings.HasSuffix(name, "/") || zipDirAttr(madeBy, attrs)
		if err := l.add(name, int64(min(size, math.MaxInt64)), isDir, mod, flags&flagEncrypted != 0); err != nil { //nolint:gosec // capped
			return err
		}
	}
}

// extraFields walks the extra field blocks: id, then data. A block that
// runs past the end stops the walk.
func extraFields(extra []byte) func(yield func(uint16, []byte) bool) {
	return func(yield func(uint16, []byte) bool) {
		for len(extra) >= 4 {
			id, n := le.Uint16(extra), int(le.Uint16(extra[2:]))
			if 4+n > len(extra) {
				return
			}
			if !yield(id, extra[4:4+n]) {
				return
			}
			extra = extra[4+n:]
		}
	}
}

// ntfsTime reads the modification time of an NTFS extra field: 4 reserved
// bytes, then attributes; attribute 1 holds three 64-bit times in 100 ns
// since 1601, modification first.
func ntfsTime(data []byte) (time.Time, bool) {
	if len(data) < 4 {
		return time.Time{}, false
	}
	data = data[4:]
	for len(data) >= 4 {
		tag, n := le.Uint16(data), int(le.Uint16(data[2:]))
		if 4+n > len(data) {
			break
		}
		if tag == 1 && n >= 8 {
			const epochDiff = 116444736000000000 // 1601 to 1970, in 100 ns
			ticks := le.Uint64(data[4:])
			if ticks < epochDiff || ticks > math.MaxInt64 {
				return time.Time{}, false
			}
			d := int64(ticks - epochDiff) //nolint:gosec // checked above
			return time.Unix(d/1e7, (d%1e7)*100), true
		}
		data = data[4+n:]
	}
	return time.Time{}, false
}

// dosTime is an MS-DOS date and time, which has no time zone: it is read as
// UTC, as archive/zip does. Zero or impossible values are unknown.
func dosTime(d, t uint16) time.Time {
	if d == 0 && t == 0 {
		return time.Time{}
	}
	year, month, day := 1980+int(d>>9), int(d>>5&0xf), int(d&0x1f)
	hour, minute, sec := int(t>>11), int(t>>5&0x3f), int(t&0x1f)*2
	if month < 1 || month > 12 || day < 1 || day > 31 || hour > 23 || minute > 59 || sec > 59 {
		return time.Time{}
	}
	return time.Date(year, time.Month(month), day, hour, minute, sec, 0, time.UTC)
}

// zipDirAttr reads the folder bit of the external attributes, for the hosts
// whose attributes are known: MS-DOS, NTFS and VFAT (attribute 0x10), Unix
// and macOS (the mode in the high 16 bits).
func zipDirAttr(madeBy uint16, attrs uint32) bool {
	switch madeBy {
	case 0, 11, 14:
		return attrs&0x10 != 0
	case 3, 19:
		return attrs>>16&0xf000 == 0x4000
	}
	return false
}

// zipName is a header's name as text: UTF-8 when flagged or valid, else
// code page 437, the encoding APPNOTE gives to names without the flag.
func zipName(b []byte, flagged bool) string {
	if flagged || utf8.Valid(b) {
		return string(b)
	}
	var s strings.Builder
	s.Grow(len(b) * 2)
	for _, c := range b {
		if c < 0x80 {
			s.WriteByte(c)
		} else {
			s.WriteRune(cp437[c-0x80])
		}
	}
	return s.String()
}

// cp437 is the upper half of code page 437.
var cp437 = []rune("ÇüéâäàåçêëèïîìÄÅÉæÆôöòûùÿÖÜ¢£¥₧ƒáíóúñÑªº¿⌐¬½¼¡«»" +
	"░▒▓│┤╡╢╖╕╣║╗╝╜╛┐└┴┬├─┼╞╟╚╔╩╦╠═╬╧╨╤╥╙╘╒╓╫╪┘┌█▄▌▐▀" +
	"αßΓπΣσµτΦΘΩδ∞φε∩≡±≥≤⌠⌡÷≈°∙·√ⁿ²■ ")
