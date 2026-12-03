// Package archive lists the entries of ZIP, TAR and TAR.GZ archives without
// extracting anything: it reads a ZIP's central directory, or a TAR's
// headers (decompressed on the fly for TAR.GZ), never an entry's content,
// and writes nothing anywhere. Every listing is bounded: entries, bytes of
// names, bytes read, and the deadline of its context.
package archive

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// Format is the kind of archive, as the API names it.
type Format string

// The formats Orrby lists.
const (
	ZIP   Format = "zip"
	TAR   Format = "tar"
	TARGZ Format = "tar.gz"
)

// Entry is one entry of an archive, as the API sends it.
type Entry struct {
	// Name is the path inside the archive, escaped for display (Escape),
	// without the "/" that ends a folder's name. Never used as a path.
	Name string `json:"name"`
	// Size is the size once extracted, as the archive says; 0 for a folder.
	Size  int64 `json:"size"`
	IsDir bool  `json:"isDir"`
	// ModifiedAt is RFC 3339 in UTC; nil when the archive does not say.
	ModifiedAt *string `json:"modifiedAt"`
	// Encrypted is a ZIP entry whose content is encrypted.
	Encrypted bool `json:"encrypted"`
}

// Listing is the answer of GET /nodes/{id}/archive.
type Listing struct {
	Format  Format  `json:"format"`
	Entries []Entry `json:"entries"`
	// Truncated says the entries stop early: a limit was reached (count,
	// names, bytes read, deadline) or the rest of the archive is damaged.
	Truncated bool `json:"truncated"`
	// Encrypted says at least one entry is.
	Encrypted bool `json:"encrypted"`
}

// Limits bound a listing. The deadline is the context's.
type Limits struct {
	// Entries is the most entries listed.
	Entries int
	// Names is the most bytes of names, once escaped and written in JSON:
	// 10,000 names of 64 KiB would otherwise make a 640 MiB answer.
	Names int
	// Read is the most bytes of a TAR read through, decompressed for a
	// TAR.GZ: a TAR's next header comes after the whole content before it.
	Read int64
	// Index is the largest ZIP central directory read; a larger one is
	// ErrTooLarge.
	Index int64
}

// DefaultLimits are the API's limits (types.ts, ArchiveListing).
var DefaultLimits = Limits{Entries: 10_000, Names: 4 << 20, Read: 512 << 20, Index: 64 << 20}

var (
	// ErrUnsupported is a file that is not a ZIP, TAR or TAR.GZ archive,
	// or one too damaged for a single entry to be read.
	ErrUnsupported = errors.New("archive: not a ZIP, TAR or TAR.GZ archive, or too damaged to be read")
	// ErrTooLarge is a ZIP whose central directory alone is over
	// Limits.Index: not even a part of it is read.
	ErrTooLarge = errors.New("archive: index over the listing limits")
)

// Detect says which format a file is listed as, from its detected media
// type (nodes.mime) and its name; the content then has to agree. A gzip
// file is a TAR.GZ only by its name (.tar.gz, .tgz): a lone .gz holds one
// file, not an archive. The web app's readerFor makes the same choice.
func Detect(name, mime string) (Format, bool) {
	t, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(mime)), ";")
	t = strings.TrimSpace(t)
	lower := strings.ToLower(name)
	tarGz := strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tgz")
	switch t {
	case "application/zip", "application/x-zip-compressed":
		return ZIP, true
	case "application/x-tar":
		return TAR, true
	case "application/gzip", "application/x-gzip":
		if tarGz {
			return TARGZ, true
		}
	case "", "application/octet-stream", "binary/octet-stream":
		switch {
		case tarGz:
			return TARGZ, true
		case strings.HasSuffix(lower, ".zip"):
			return ZIP, true
		case strings.HasSuffix(lower, ".tar"):
			return TAR, true
		}
	}
	return "", false
}

// List lists the archive read from r, of size bytes, as format f. Past a
// limit or the deadline of ctx, it returns the entries read so far with
// Truncated; damage after the first entry does the same. It returns
// ErrUnsupported when nothing could be read as f, ErrTooLarge for a ZIP
// index over the limits, and the error of r when reading the file failed
// (storage unavailable). r is read from where it is for a TAR and a
// TAR.GZ, and moved with Seek for a ZIP.
func List(ctx context.Context, r io.ReadSeeker, size int64, f Format, lim Limits) (Listing, error) {
	l := &lister{ctx: ctx, lim: lim, src: &source{ctx: ctx, r: r}}
	l.out.Format = f
	l.out.Entries = []Entry{}
	var err error
	switch f {
	case ZIP:
		err = l.zip(size)
	case TAR:
		l.src.budget = lim.Read
		err = l.tar(&skipper{src: l.src})
	case TARGZ:
		err = l.tarGz()
	default:
		return Listing{}, fmt.Errorf("archive: unknown format %q", f)
	}
	return l.settle(err)
}

// lister holds a listing being made.
type lister struct {
	ctx   context.Context //nolint:containedctx // the deadline of one listing, checked between entries
	lim   Limits
	src   *source
	names int // bytes of escaped names so far
	out   Listing
}

// errFull stops a listing at a limit: entries, names or bytes read.
var errFull = errors.New("archive: listing limit reached")

// add appends an entry, unless a limit is reached: then it returns errFull.
func (l *lister) add(raw string, size int64, isDir bool, mod time.Time, encrypted bool) error {
	if len(l.out.Entries) >= l.lim.Entries {
		return errFull
	}
	name := Escape(strings.TrimSuffix(raw, "/"))
	n := jsonLen(name)
	if l.names+n > l.lim.Names {
		return errFull
	}
	l.names += n
	if isDir {
		size = 0
	}
	l.out.Entries = append(l.out.Entries, Entry{
		Name: name, Size: max(size, 0), IsDir: isDir, ModifiedAt: stamp(mod), Encrypted: encrypted,
	})
	l.out.Encrypted = l.out.Encrypted || encrypted
	return nil
}

// jsonLen is the length of an escaped name in the JSON answer, quotes
// aside: encoding/json writes '"' and '\' with a backslash, and '<', '>'
// and '&' as < and so on, so 4 MiB of "<" would make a 24 MiB answer
// (and 150 MiB of allocations to encode it). Escape leaves no control
// character, U+2028 or U+2029 for it to escape.
func jsonLen(name string) int {
	n := len(name)
	for i := range len(name) {
		switch name[i] {
		case '"', '\\':
			n++
		case '<', '>', '&':
			n += 5
		}
	}
	return n
}

// settle turns the end of a listing into its answer.
func (l *lister) settle(err error) (Listing, error) {
	switch {
	case err == nil:
		return l.out, nil
	case errors.Is(err, errFull), l.src.over, l.ctx.Err() != nil:
		// A limit or the deadline: what was read so far.
		l.out.Truncated = true
		return l.out, nil
	case l.src.err != nil:
		// The storage failed, not the archive.
		return Listing{}, fmt.Errorf("archive: read: %w", l.src.err)
	case errors.Is(err, ErrTooLarge):
		return Listing{}, ErrTooLarge
	case len(l.out.Entries) == 0:
		return Listing{}, fmt.Errorf("%w: %w", ErrUnsupported, err)
	default:
		// Damaged after the first entries: those, flagged as incomplete.
		l.out.Truncated = true
		return l.out, nil
	}
}

// source reads the archive file. It stops at the deadline, counts what it
// reads against budget (0: none), and keeps the file's own error apart
// from the format's, so a storage failure is not called a bad archive.
type source struct {
	ctx    context.Context //nolint:containedctx // Read has no context of its own
	r      io.ReadSeeker
	pos    int64
	read   int64
	budget int64
	over   bool  // the budget stopped a read
	err    error // the first error of r, io.EOF aside
}

func (s *source) Read(p []byte) (int, error) {
	if err := s.ctx.Err(); err != nil {
		return 0, err
	}
	if s.budget > 0 {
		left := s.budget - s.read
		if left <= 0 {
			s.over = true
			return 0, errFull
		}
		if int64(len(p)) > left {
			p = p[:left]
		}
	}
	n, err := s.r.Read(p)
	s.read += int64(n)
	s.pos += int64(n)
	if err != nil && !errors.Is(err, io.EOF) && s.err == nil && s.ctx.Err() == nil {
		s.err = err
	}
	return n, err
}

// seek moves to the absolute offset off.
func (s *source) seek(off int64) error {
	if err := s.ctx.Err(); err != nil {
		return err
	}
	if off == s.pos {
		return nil
	}
	if _, err := s.r.Seek(off, io.SeekStart); err != nil {
		if s.err == nil {
			s.err = err
		}
		return err
	}
	s.pos = off
	return nil
}

// readAt reads len(p) bytes at off: one ranged read on S3.
func (s *source) readAt(p []byte, off int64) error {
	if err := s.seek(off); err != nil {
		return err
	}
	_, err := io.ReadFull(s, p)
	return err
}

// Escape makes an entry name safe to show as text: invalid UTF-8 becomes
// U+FFFD, and the control characters (U+0000-U+001F, U+007F-U+009F), the
// line and paragraph separators (U+2028, U+2029) and the invisible format
// characters (Unicode Cf: bidi controls such as U+202E, zero-width ones
// such as U+200B and U+FEFF, the soft hyphen, tags) become a backslash,
// "u" and 4 lower-case hexadecimal digits, as types.ts says; one past
// U+FFFF takes two, its UTF-16 surrogates. The joiners U+200C and U+200D
// stay, as in Orrby's own names (files.ValidName): emoji and scripts need
// them.
func Escape(name string) string {
	if utf8.ValidString(name) && strings.IndexFunc(name, escaped) < 0 {
		return name
	}
	var b strings.Builder
	b.Grow(len(name) + 8)
	for _, r := range strings.ToValidUTF8(name, "\uFFFD") {
		switch {
		case !escaped(r):
			b.WriteRune(r)
		case r > 0xffff:
			hi, lo := utf16.EncodeRune(r)
			fmt.Fprintf(&b, `\u%04x\u%04x`, hi, lo)
		default:
			fmt.Fprintf(&b, `\u%04x`, r)
		}
	}
	return b.String()
}

// escaped reports whether Escape writes r as \uXXXX.
func escaped(r rune) bool {
	switch {
	case unicode.IsControl(r), r == '\u2028', r == '\u2029':
		return true
	case r == '\u200c', r == '\u200d':
		return false
	}
	return unicode.Is(unicode.Cf, r)
}

// stamp is a date as the API writes it, nil when unknown or outside the
// years RFC 3339 can write.
func stamp(t time.Time) *string {
	if t.IsZero() || t.Year() < 1 || t.Year() > 9999 {
		return nil
	}
	s := t.UTC().Format(time.RFC3339)
	return &s
}
