package archive

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"io"
	"math"
)

// readThrough is the longest gap a TAR listing reads through instead of
// seeking: on S3, each seek is a new GET, and the content of small files is
// cheaper to read than a request.
const readThrough = 1 << 20

// tar lists a TAR read from r, header by header: archive/tar skips each
// entry's content (with Seek when r has it), never hands it over.
func (l *lister) tar(r io.Reader) error {
	tr := tar.NewReader(r)
	for {
		if err := l.ctx.Err(); err != nil {
			return err
		}
		if len(l.out.Entries) >= l.lim.Entries {
			return errFull
		}
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		// Under GODEBUG=tarinsecurepath=0 a name with "../" comes with
		// ErrInsecurePath and its header: listing it is the point.
		if err != nil && (!errors.Is(err, tar.ErrInsecurePath) || h == nil) {
			return err
		}
		size := int64(0)
		switch h.Typeflag {
		case tar.TypeXGlobalHeader, tar.TypeGNULongName, tar.TypeGNULongLink, 'V':
			// Settings for what follows, or the volume's label: not entries.
			continue
		case tar.TypeReg, tar.TypeGNUSparse, tar.TypeCont:
			// Next turns the old TypeRegA into TypeReg (or TypeDir); links,
			// devices and FIFOs have no content of their own.
			size = h.Size
		}
		if err := l.add(h.Name, size, h.Typeflag == tar.TypeDir, h.ModTime, false); err != nil {
			return err
		}
	}
}

// tarGz lists a TAR.GZ as a stream: the budget counts the decompressed
// bytes, so a gzip bomb stops at Limits.Read.
func (l *lister) tarGz() error {
	zr, err := gzip.NewReader(l.src)
	if err != nil {
		return err
	}
	defer func() { _ = zr.Close() }()
	return l.tar(&budget{r: zr, left: l.lim.Read, src: l.src})
}

// budget stops a decompressed stream after left bytes.
type budget struct {
	r    io.Reader
	left int64
	src  *source // its over flag says the budget, not the archive, stopped
}

func (b *budget) Read(p []byte) (int, error) {
	if b.left <= 0 {
		b.src.over = true
		return 0, errFull
	}
	if int64(len(p)) > b.left {
		p = p[:b.left]
	}
	n, err := b.r.Read(p)
	b.left -= int64(n)
	return n, err
}

// skipper is a TAR source that seeks forward only past long gaps: a gap of
// up to readThrough bytes is read through (it is on the GET that is open
// already), a longer one costs one Seek. archive/tar asks Seek(0,
// io.SeekCurrent) first to learn whether seeking works.
type skipper struct {
	src *source
}

func (s *skipper) Read(p []byte) (int, error) { return s.src.Read(p) }

func (s *skipper) Seek(offset int64, whence int) (int64, error) {
	if whence != io.SeekCurrent || offset < 0 {
		return s.src.pos, errors.New("archive: tar: only forward seeks")
	}
	if offset > math.MaxInt64-s.src.pos {
		// A size no file has (a base-256 size field holds up to 2^63-1):
		// the archive is damaged, not the storage.
		return s.src.pos, io.ErrUnexpectedEOF
	}
	if offset <= readThrough {
		if _, err := io.CopyN(io.Discard, s.src, offset); err != nil {
			// archive/tar takes io.EOF from Seek for the archive's end.
			if errors.Is(err, io.EOF) {
				err = io.ErrUnexpectedEOF
			}
			return s.src.pos, err
		}
		return s.src.pos, nil
	}
	if err := s.src.seek(s.src.pos + offset); err != nil {
		return s.src.pos, err
	}
	return s.src.pos, nil
}
