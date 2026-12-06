package model3d

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
)

func corrupt(format string, a ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrCorrupt}, a...)...)
}

func tooLarge(format string, a ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrTooLarge}, a...)...)
}

func unsupported(format string, a ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrUnsupported}, a...)...)
}

// recorder keeps the first failure of r other than its end: Read returns it
// as is, so that an abandoned source (a cancelled thumbnail) is not taken
// for a broken file. It also stops the reader once ctx is done: at every
// read, and at every haltEvery steps of a loop that does not read.
type recorder struct {
	r     io.ReaderAt
	err   error
	ctx   context.Context
	steps int
}

// haltEvery is how many steps (an XML token, a node visit, an instance)
// a reader takes between two looks at its context.
const haltEvery = 1 << 10

// step is one step of a loop; an error once the context is done.
func (c *recorder) step() error {
	if c.steps++; c.steps < haltEvery {
		return nil
	}
	c.steps = 0
	return c.ctx.Err()
}

func (c *recorder) ReadAt(p []byte, off int64) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := c.r.ReadAt(p, off)
	if err != nil && !errors.Is(err, io.EOF) && c.err == nil {
		c.err = err
	}
	return n, err
}

// readFull reads len(p) bytes at off; a short file is corrupt.
func readFull(r io.ReaderAt, p []byte, off int64) error {
	n, err := r.ReadAt(p, off)
	if n == len(p) {
		return nil
	}
	if err == nil || errors.Is(err, io.EOF) {
		return corrupt("truncated at %d", off)
	}
	return err
}

// budget is the share of MemoryNeed a reader may still allocate: the part
// that follows the file, and readerBytes of the fixed part. The formats
// whose memory a size alone does not bound (3MF instances, glTF nodes)
// charge each allocation before making it, and a file that needs more is
// ErrTooLarge.
type budget struct{ left int64 }

func newBudget(f Format, size int64, lim Limits) *budget {
	return &budget{left: MemoryNeed(f, size, lim) - fixedBytes + readerBytes}
}

func (b *budget) take(n int64) error {
	if n < 0 || n > b.left {
		return tooLarge("needs more memory than its share")
	}
	b.left -= n
	return nil
}

// add and mul are int64 arithmetic on non-negative values; ok is false on
// a negative operand or an overflow.
func add(a, b int64) (int64, bool) {
	if a < 0 || b < 0 || a > math.MaxInt64-b {
		return 0, false
	}
	return a + b, true
}

func mul(a, b int64) (int64, bool) {
	if a < 0 || b < 0 || (a != 0 && b > math.MaxInt64/a) {
		return 0, false
	}
	return a * b, true
}

// f32 narrows v; beyond the range of a float32 it is infinite, so the
// triangle is dropped.
func f32(v float64) float32 {
	switch {
	case v > math.MaxFloat32:
		return float32(math.Inf(1))
	case v < -math.MaxFloat32:
		return float32(math.Inf(-1))
	}
	return float32(v)
}

// zUp appends a Z-up point (STL, 3MF) to pos, turned Y-up: (x, y, z) →
// (x, z, −y).
func zUp(pos []float32, x, y, z float64) []float32 {
	return append(pos, f32(x), f32(z), f32(-y))
}

// finish leaves out each triangle that has a non-finite coordinate, counts
// it in Dropped, and fails when no triangle is left.
func (m *Mesh) finish() (*Mesh, error) {
	out := m.Indices[:0]
	var v [3][3]float64
	for t := 0; t+2 < len(m.Indices); t += 3 {
		if m.triangle(t, &v) {
			out = append(out, m.Indices[t], m.Indices[t+1], m.Indices[t+2])
		} else {
			m.Dropped++
		}
	}
	m.Indices = out
	if len(out) == 0 {
		return nil, corrupt("no finite triangle")
	}
	return m, nil
}

// maxLine is the longest line of a text format.
const maxLine = 64 << 10

// lines reads a text file line by line, without allocating per line.
type lines struct{ br *bufio.Reader }

func newLines(r io.ReaderAt, size int64) *lines {
	return &lines{br: bufio.NewReaderSize(io.NewSectionReader(r, 0, size), maxLine+1)}
}

// next is the next line, without its end of line; io.EOF after the last.
func (l *lines) next() ([]byte, error) {
	line, err := l.br.ReadSlice('\n')
	if errors.Is(err, bufio.ErrBufferFull) {
		return nil, corrupt("line longer than 64 KiB")
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if len(line) == 0 && err != nil {
		return nil, io.EOF
	}
	for len(line) > 0 && (line[len(line)-1] == '\n' || line[len(line)-1] == '\r') {
		line = line[:len(line)-1]
	}
	return line, nil
}

// isSpace is the blank of the text formats, the same in the viewer's
// readers (web/src/lib/preview/model3d/mesh.ts): space, tab, CR, VT, FF.
// Byte 0xA0 is not one.
func isSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\r' || c == '\v' || c == '\f'
}

// field splits the first field off b.
func field(b []byte) (tok, rest []byte) {
	i := 0
	for i < len(b) && isSpace(b[i]) {
		i++
	}
	j := i
	for j < len(b) && !isSpace(b[j]) {
		j++
	}
	return b[i:j], b[j:]
}

// number reads a decimal number, [+-]?(\d+\.?\d*|\.\d+)([eE][+-]?\d+)?,
// the grammar the viewer's readers share: hexadecimal, digit separators,
// NaN and infinities make the file corrupt. A well-formed number out of
// range is an infinity, and its triangle is dropped later.
func number(tok []byte) (float64, error) {
	if !isDecimal(tok) {
		return 0, corrupt("bad number")
	}
	v, err := strconv.ParseFloat(string(tok), 64)
	if err != nil && !errors.Is(err, strconv.ErrRange) {
		return 0, corrupt("bad number")
	}
	return v, nil
}

// isDecimal tells whether b is a whole decimal number (see number).
func isDecimal(b []byte) bool {
	i := 0
	digits := func() int {
		n := 0
		for i < len(b) && b[i] >= '0' && b[i] <= '9' {
			i++
			n++
		}
		return n
	}
	if i < len(b) && (b[i] == '+' || b[i] == '-') {
		i++
	}
	whole, frac := digits(), 0
	if i < len(b) && b[i] == '.' {
		i++
		frac = digits()
	}
	if whole == 0 && frac == 0 {
		return false
	}
	if i < len(b) && (b[i] == 'e' || b[i] == 'E') {
		i++
		if i < len(b) && (b[i] == '+' || b[i] == '-') {
			i++
		}
		if digits() == 0 {
			return false
		}
	}
	return i == len(b)
}

// numbers3 reads three numbers off b.
func numbers3(b []byte) (x, y, z float64, err error) {
	var v [3]float64
	for i := range v {
		var tok []byte
		tok, b = field(b)
		if len(tok) == 0 {
			return 0, 0, 0, corrupt("missing coordinate")
		}
		if v[i], err = number(tok); err != nil {
			return 0, 0, 0, err
		}
	}
	return v[0], v[1], v[2], nil
}
