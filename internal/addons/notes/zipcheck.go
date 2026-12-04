package notes

import (
	"archive/zip"
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"math"
)

// The checks of a zip sent to an import, made before any entry is read
// (against zip bombs). Pure: they read only the zip they are given.

// The bounds of an imported zip.
const (
	// maxZipEntries: the notes of the ceiling and some room for the
	// folders and the files that are not notes.
	maxZipEntries = 20100
	// maxZipUnpacked bounds the sum of the sizes the entries declare.
	maxZipUnpacked = 256 << 20
	// maxEntry bounds one note's file: its text and its header.
	maxEntry = MaxBody + maxHeader
	// maxRatio bounds how much an entry of more than ratioFloor bytes
	// grows once unpacked: Markdown packs 3 to 10 times, a bomb 1 000.
	maxRatio   = 200
	ratioFloor = 64 << 10
	// The bounds of the central directory, checked on its own headers
	// before archive/zip allocates its names, extras and comments: an
	// entry's name, its extra field and its comment, and the directory
	// as a whole (20 100 entries of reasonable names fit well under it).
	maxZipName      = 1024
	maxZipExtra     = 4 << 10
	maxZipComment   = 4 << 10
	maxZipDirectory = 16 << 20
)

// Why a zip is refused.
var (
	errZipInvalid  = errors.New("notes: not a zip this import reads")
	errZipTooLarge = errors.New("notes: the zip holds too many entries or too many bytes")
	errZipBomb     = errors.New("notes: an entry of the zip grows too much once unpacked")
)

// openZip checks the zip of r (size bytes) and opens it. The central
// directory is walked first, by its own headers, so that the number of
// entries is known before archive/zip reads them into memory (it reads
// all of them, and checks their declared number on 16 bits only). Then the
// sizes each entry declares are checked: their sum, and the ratio of each.
// archive/zip refuses an entry that unpacks to more than it declares, and
// the import reads each with a limit too.
func openZip(r io.ReaderAt, size int64) (*zip.Reader, error) {
	if err := checkDirectory(r, size); err != nil {
		return nil, err
	}
	zr, err := zip.NewReader(r, size)
	if err != nil {
		return nil, errZipInvalid
	}
	if len(zr.File) > maxZipEntries {
		return nil, errZipTooLarge
	}
	var total uint64
	for _, f := range zr.File {
		total += f.UncompressedSize64
		if f.UncompressedSize64 > maxZipUnpacked || total > maxZipUnpacked {
			return nil, errZipTooLarge
		}
		if f.UncompressedSize64 > ratioFloor && f.UncompressedSize64 > maxRatio*f.CompressedSize64 {
			return nil, errZipBomb
		}
	}
	return zr, nil
}

// The records of a zip's end.
const (
	eocdLen          = 22 // end of central directory
	zip64LocatorLen  = 20
	zip64EndLen      = 56
	dirHeaderLen     = 46
	maxCommentLength = 0xffff
)

// checkDirectory finds the zip's central directory by its end records and
// walks its entries: at most maxZipEntries, declared and counted, each
// with a name, an extra field and a comment under their bounds, in a
// directory of at most maxZipDirectory bytes; and the directory must end where the end records start (nothing archive/zip
// would read as more entries).
func checkDirectory(r io.ReaderAt, size int64) error {
	if size < eocdLen {
		return errZipInvalid
	}
	tail := min(size, eocdLen+maxCommentLength)
	buf := make([]byte, tail)
	if _, err := r.ReadAt(buf, size-tail); err != nil && !errors.Is(err, io.EOF) {
		return errZipInvalid
	}
	at := -1
	for i := len(buf) - eocdLen; i >= 0; i-- {
		if bytes.Equal(buf[i:i+4], []byte("PK\x05\x06")) &&
			i+eocdLen+int(binary.LittleEndian.Uint16(buf[i+20:])) <= len(buf) {
			at = i
			break
		}
	}
	if at < 0 {
		return errZipInvalid
	}
	end := buf[at : at+eocdLen]
	if binary.LittleEndian.Uint16(end[20:]) > maxZipComment {
		return errZipInvalid
	}
	eocdAt := size - tail + int64(at)
	records := uint64(binary.LittleEndian.Uint16(end[10:]))
	dirSize := int64(binary.LittleEndian.Uint32(end[12:]))
	dirOffset := int64(binary.LittleEndian.Uint32(end[16:]))
	dirEnd := eocdAt
	if records == 0xffff || dirSize == 0xffffffff || dirOffset == 0xffffffff {
		// Zip64: the locator just before the end record names the zip64
		// end record, which holds the real figures.
		var loc [zip64LocatorLen]byte
		if eocdAt < zip64LocatorLen {
			return errZipInvalid
		}
		if _, err := r.ReadAt(loc[:], eocdAt-zip64LocatorLen); err != nil || !bytes.Equal(loc[:4], []byte("PK\x06\x07")) {
			return errZipInvalid
		}
		off, err := zipFigure(binary.LittleEndian.Uint64(loc[8:]))
		if err != nil {
			return err
		}
		var rec [zip64EndLen]byte
		if off > size-zip64EndLen {
			return errZipInvalid
		}
		if _, err := r.ReadAt(rec[:], off); err != nil || !bytes.Equal(rec[:4], []byte("PK\x06\x06")) {
			return errZipInvalid
		}
		records = binary.LittleEndian.Uint64(rec[32:])
		if dirSize, err = zipFigure(binary.LittleEndian.Uint64(rec[40:])); err != nil {
			return err
		}
		if dirOffset, err = zipFigure(binary.LittleEndian.Uint64(rec[48:])); err != nil {
			return err
		}
		dirEnd = off
	}
	if records > maxZipEntries {
		return errZipTooLarge
	}
	if dirOffset > dirEnd || dirSize != dirEnd-dirOffset {
		return errZipInvalid
	}
	if dirSize > maxZipDirectory {
		return errZipInvalid
	}
	br := bufio.NewReader(io.NewSectionReader(r, dirOffset, dirSize))
	var h [dirHeaderLen]byte
	for n := 0; ; n++ {
		if _, err := io.ReadFull(br, h[:]); errors.Is(err, io.EOF) {
			if uint64(n) != records {
				return errZipInvalid
			}
			return nil
		} else if err != nil || !bytes.Equal(h[:4], []byte("PK\x01\x02")) {
			return errZipInvalid
		}
		if n+1 > maxZipEntries {
			return errZipTooLarge
		}
		nameLen := int64(binary.LittleEndian.Uint16(h[28:]))
		extraLen := int64(binary.LittleEndian.Uint16(h[30:]))
		commentLen := int64(binary.LittleEndian.Uint16(h[32:]))
		if nameLen > maxZipName || extraLen > maxZipExtra || commentLen > maxZipComment {
			return errZipInvalid
		}
		skip := nameLen + extraLen + commentLen
		if k, err := br.Discard(int(skip)); err != nil || int64(k) != skip {
			return errZipInvalid
		}
	}
}

// readEntry reads an entry of at most limit bytes: errEntryTooLarge past
// it, whatever the entry declared, and without reading further.
func readEntry(f *zip.File, limit int64) ([]byte, error) {
	if n, err := zipFigure(f.UncompressedSize64); err != nil || n > limit {
		return nil, errEntryTooLarge
	}
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()
	data, err := io.ReadAll(io.LimitReader(rc, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errEntryTooLarge
	}
	return data, nil
}

// zipFigure reads a size or an offset a zip declares as an int64. Past
// math.MaxInt64 (no zip is that long) the zip is refused as too large,
// rather than read at a negative offset.
func zipFigure(v uint64) (int64, error) {
	if v > math.MaxInt64 {
		return 0, errZipTooLarge
	}
	return int64(v), nil
}

// errEntryTooLarge: an entry over its limit.
var errEntryTooLarge = errors.New("notes: entry too large")
