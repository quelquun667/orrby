// Package ical reads and writes iCalendar (RFC 5545): the .ics files that
// calendar and task applications exchange. It is pure: no database, no
// HTTP, no dependency besides the standard library.
//
// The reader unfolds lines, reads parameters (quoted or not) and hands each
// component found directly under VCALENDAR to a callback once it is
// complete, so a large file never sits in memory as a whole tree. The
// writer folds lines at 75 octets without cutting a UTF-8 character and
// escapes text. Helpers read DATE and DATE-TIME values, durations, simple
// repeat rules (RRULE) and time zone names, those of Windows included, and
// write a VTIMEZONE from Go's time zone database.
package ical

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"strings"
)

// ErrInvalid: the input is not an iCalendar file this reader can read.
var ErrInvalid = errors.New("ical: not a readable iCalendar file")

// The limits of the reader, so a hostile file costs bounded memory
// whatever its size. A longer line, a deeper nesting or a component with
// more properties is refused (ErrInvalid). A component under VCALENDAR
// whose lines, its children's included, weigh more than MaxComponent, or
// that holds a line with more than MaxParams parameters, more than
// MaxParamValues values for one of them or a name longer than MaxName, is
// handed over TooLarge, without its content; the same in the VCALENDAR's
// own properties is ErrInvalid.
const (
	MaxLine        = 256 << 10 // bytes of one unfolded line
	MaxDepth       = 6         // VCALENDAR > VEVENT > VALARM nests 3
	MaxProps       = 2000      // properties of one component
	MaxComponent   = 1 << 20   // bytes of one component under VCALENDAR
	MaxParams      = 32        // parameters of one line
	MaxParamValues = 64        // values of one parameter
	MaxName        = 255       // bytes of a property or parameter name
)

// paramCost is what one parameter value weighs against MaxComponent
// besides its bytes: an empty value takes one comma of the file but a
// string header in memory.
const paramCost = 16

// errLineTooLarge: a line over MaxParams, MaxParamValues or MaxName.
var errLineTooLarge = errors.New("ical: line over the limits")

// Prop is one content line: "DTSTART;TZID=Europe/Paris:20261204T090000".
type Prop struct {
	// Name is upper case.
	Name string
	// Params are by upper-case name, their values unquoted.
	Params map[string][]string
	// Value is as written, unfolded: a TEXT value is still escaped (Text).
	Value string
	// Raw is the line as read: its bytes in the input, folds, line ends
	// and the empty lines after it included; "" for a line built by the
	// code. Encode writes Raw when set: clear it when you change the line.
	Raw string

	gap   int      // 1 + the children of its component read before it; 0 when built
	order []string // the names of Params in the order read
}

// Param is the first value of the parameter name, "" when absent.
func (p Prop) Param(name string) string {
	if v := p.Params[name]; len(v) > 0 {
		return v[0]
	}
	return ""
}

// Text is the value read as TEXT: its escapes undone.
func (p Prop) Text() string { return Unescape(p.Value) }

// Component is a BEGIN:NAME ... END:NAME block.
type Component struct {
	// Name is upper case: VEVENT, VTODO, VTIMEZONE, VALARM...
	Name     string
	Props    []Prop
	Children []*Component
	// TooLarge is a component under VCALENDAR over the limits of the
	// reader: it keeps only its first SUMMARY, to name it, and no child.
	// The caller skips it (too_large).
	TooLarge bool

	begin, end string // the BEGIN and END lines as read
}

// Get returns the first property name.
func (c *Component) Get(name string) (Prop, bool) {
	for _, p := range c.Props {
		if p.Name == name {
			return p, true
		}
	}
	return Prop{}, false
}

// All returns every property name, in order.
func (c *Component) All(name string) []Prop {
	var out []Prop
	for _, p := range c.Props {
		if p.Name == name {
			out = append(out, p)
		}
	}
	return out
}

// Has reports a property name.
func (c *Component) Has(name string) bool {
	_, ok := c.Get(name)
	return ok
}

// Text is the TEXT value of the first property name, "" when absent.
func (c *Component) Text(name string) string {
	p, _ := c.Get(name)
	return p.Text()
}

// HasChild reports a child component name (a VALARM in a VEVENT).
func (c *Component) HasChild(name string) bool {
	for _, k := range c.Children {
		if k.Name == name {
			return true
		}
	}
	return false
}

// Decode reads the VCALENDAR objects of r. Each component directly under a
// VCALENDAR (VEVENT, VTODO, VTIMEZONE...) is handed to fn once complete,
// with its own children and the calendar read so far (its properties
// before the component: X-WR-TIMEZONE), and not kept; an error from fn
// stops the reading
// and is returned as is. The VCALENDAR's own properties (X-WR-TIMEZONE,
// PRODID...) are returned, those of several VCALENDARs one after the
// other. Anything that is not iCalendar is ErrInvalid.
func Decode(r io.Reader, fn func(cal, c *Component) error) (*Component, error) {
	lr := &lineReader{r: bufio.NewReaderSize(r, 64<<10)}
	cal := &Component{Name: "VCALENDAR"}
	var stack []*Component
	seen := false
	// used is what the lines of the component under VCALENDAR being read
	// weigh, its children's included; calUsed is the same for the
	// VCALENDAR's own properties.
	used, calUsed := 0, 0
	for {
		line, raw, err := lr.next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		p, values, err := readLine(line)
		cost := len(line) + paramCost*values
		if errors.Is(err, errLineTooLarge) && len(stack) >= 2 && p.Name != "BEGIN" && p.Name != "END" {
			stack[1].drop()
			continue
		}
		if err != nil {
			return nil, ErrInvalid
		}
		switch p.Name {
		case "BEGIN":
			name := strings.ToUpper(p.Value)
			if name == "" || len(stack) >= MaxDepth {
				return nil, ErrInvalid
			}
			if len(stack) == 0 {
				if name != "VCALENDAR" {
					return nil, ErrInvalid
				}
				if !seen {
					cal.begin = raw
				}
				seen = true
				stack = append(stack, cal)
				continue
			}
			if len(stack) == 1 {
				used = 0
			}
			if used += cost; used > MaxComponent && len(stack) >= 2 {
				stack[1].drop()
			}
			stack = append(stack, &Component{Name: name, begin: raw})
		case "END":
			if len(stack) == 0 || strings.ToUpper(p.Value) != stack[len(stack)-1].Name {
				return nil, ErrInvalid
			}
			done := stack[len(stack)-1]
			done.end = raw
			stack = stack[:len(stack)-1]
			switch len(stack) {
			case 0: // the end of a VCALENDAR
			case 1:
				if err := fn(cal, done); err != nil {
					return nil, err
				}
			default:
				if parent := stack[len(stack)-1]; !stack[1].TooLarge {
					parent.Children = append(parent.Children, done)
				}
			}
		default:
			switch len(stack) {
			case 0:
				return nil, ErrInvalid
			case 1:
				if calUsed += cost; calUsed > MaxComponent {
					return nil, ErrInvalid
				}
			default:
				if used += cost; used > MaxComponent {
					stack[1].drop()
				}
			}
			top := stack[len(stack)-1]
			if stack[len(stack)-1] != cal && stack[1].TooLarge {
				if top == stack[1] && p.Name == "SUMMARY" && !top.Has("SUMMARY") {
					top.Props = append(top.Props, p)
				}
				continue
			}
			if len(top.Props) >= MaxProps {
				return nil, ErrInvalid
			}
			p.Raw, p.gap = raw, len(top.Children)+1
			top.Props = append(top.Props, p)
		}
	}
	if !seen || len(stack) > 0 {
		return nil, ErrInvalid
	}
	return cal, nil
}

// drop marks c TooLarge and lets go of its content but its first SUMMARY.
func (c *Component) drop() {
	if c.TooLarge {
		return
	}
	c.TooLarge = true
	summary, ok := c.Get("SUMMARY")
	c.Props, c.Children = nil, nil
	if ok {
		c.Props = []Prop{summary}
	}
}

// lineReader reads unfolded lines: a line that starts with a space or a tab
// goes on the one before it. CRLF and LF both end a line. Each line comes
// with its bytes as read: its folds and line ends, the empty lines after
// it, and for the first one the empty lines and the byte order mark before
// it, so that writing them back gives the input again.
type lineReader struct {
	r       *bufio.Reader
	pending []byte
	raw     []byte // the bytes of pending as read
	lead    []byte // what was read before the first line
	have    bool
	eof     bool
	first   bool
}

// maxRaw bounds the bytes of one line as read: folds every few bytes or
// empty lines after it cost more than the line itself.
const maxRaw = 4 * MaxLine

// physical reads one line as written, without its end and the byte order
// mark of the file, at most MaxLine bytes; raw is it as read.
func (l *lineReader) physical() (out, raw []byte, err error) {
	for {
		chunk, err := l.r.ReadSlice('\n')
		if len(raw)+len(chunk) > MaxLine+2 {
			return nil, nil, ErrInvalid
		}
		raw = append(raw, chunk...)
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, nil, err
		}
		if errors.Is(err, io.EOF) && len(raw) == 0 {
			return nil, nil, io.EOF
		}
		out = bytes.TrimSuffix(raw, []byte("\n"))
		out = bytes.TrimSuffix(out, []byte("\r"))
		if !l.first {
			l.first = true
			out = bytes.TrimPrefix(out, []byte("\xEF\xBB\xBF"))
		}
		return out, raw, nil
	}
}

// next returns the next unfolded line that is not empty, and its bytes as
// read.
func (l *lineReader) next() (line, raw string, err error) {
	for {
		if l.eof {
			if l.have {
				l.have = false
				return string(l.pending), string(l.raw), nil
			}
			return "", "", io.EOF
		}
		b, r, err := l.physical()
		if errors.Is(err, io.EOF) {
			l.eof = true
			continue
		}
		if err != nil {
			return "", "", err
		}
		if len(b) > 0 && (b[0] == ' ' || b[0] == '\t') {
			if !l.have {
				return "", "", ErrInvalid
			}
			if len(l.pending)+len(b)-1 > MaxLine || len(l.raw)+len(r) > maxRaw {
				return "", "", ErrInvalid
			}
			l.pending = append(l.pending, b[1:]...)
			l.raw = append(l.raw, r...)
			continue
		}
		if len(bytes.TrimSpace(b)) == 0 {
			if !l.have {
				l.lead = append(l.lead, r...)
				if len(l.lead) > maxRaw {
					return "", "", ErrInvalid
				}
				continue
			}
			if l.raw = append(l.raw, r...); len(l.raw) > maxRaw {
				return "", "", ErrInvalid
			}
			continue
		}
		if l.have {
			out, outRaw := string(l.pending), string(l.raw)
			l.pending = append(l.pending[:0], b...)
			l.raw = append(l.raw[:0], r...)
			return out, outRaw, nil
		}
		l.pending, l.have = append(l.pending[:0], b...), true
		l.raw = append(append(l.raw[:0], l.lead...), r...)
		l.lead = nil
	}
}

// isNameByte reports a byte of a property or parameter name.
func isNameByte(c byte) bool {
	return c == '-' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9'
}

// parseLine reads "NAME;P=a,"b:c";Q=d:value".
func parseLine(line string) (Prop, error) {
	p, _, err := readLine(line)
	return p, err
}

// readLine is parseLine that also counts the values of the parameters.
// Past MaxName, MaxParams or MaxParamValues it stops with errLineTooLarge,
// the name read when it got that far.
func readLine(line string) (p Prop, values int, err error) {
	i := 0
	for i < len(line) && isNameByte(line[i]) {
		i++
	}
	if i == 0 || i == len(line) {
		return Prop{}, 0, ErrInvalid
	}
	if i > MaxName {
		return Prop{}, 0, errLineTooLarge
	}
	p = Prop{Name: strings.ToUpper(line[:i])}
	params := 0
	for line[i] == ';' {
		if params++; params > MaxParams {
			return Prop{Name: p.Name}, values, errLineTooLarge
		}
		i++
		j := i
		for j < len(line) && isNameByte(line[j]) {
			j++
		}
		if j == i || j == len(line) || line[j] != '=' {
			return Prop{}, 0, ErrInvalid
		}
		if j-i > MaxName {
			return Prop{Name: p.Name}, values, errLineTooLarge
		}
		name := strings.ToUpper(line[i:j])
		i = j + 1
		for n := 1; ; n++ {
			if n > MaxParamValues {
				return Prop{Name: p.Name}, values, errLineTooLarge
			}
			var v string
			if i < len(line) && line[i] == '"' {
				end := strings.IndexByte(line[i+1:], '"')
				if end < 0 {
					return Prop{}, 0, ErrInvalid
				}
				v, i = line[i+1:i+1+end], i+end+2
			} else {
				j := i
				for j < len(line) && line[j] != ',' && line[j] != ';' && line[j] != ':' {
					j++
				}
				v, i = line[i:j], j
			}
			if p.Params == nil {
				p.Params = map[string][]string{}
			}
			if _, ok := p.Params[name]; !ok {
				p.order = append(p.order, name)
			}
			p.Params[name] = append(p.Params[name], v)
			values++
			if i < len(line) && line[i] == ',' {
				i++
				continue
			}
			break
		}
		if i >= len(line) {
			return Prop{}, 0, ErrInvalid
		}
	}
	if line[i] != ':' {
		return Prop{}, 0, ErrInvalid
	}
	p.Value = line[i+1:]
	return p, values, nil
}

// Escape writes s as a TEXT value: backslash, semicolon, comma and line
// breaks escaped.
func Escape(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case '\\', ';', ',':
			b.WriteByte('\\')
			b.WriteByte(c)
		case '\r':
			if i+1 < len(s) && s[i+1] == '\n' {
				i++
			}
			b.WriteString(`\n`)
		case '\n':
			b.WriteString(`\n`)
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// Unescape reads a TEXT value: "\n" and "\N" are line breaks, "\x" is x.
func Unescape(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != '\\' || i+1 == len(s) {
			b.WriteByte(c)
			continue
		}
		i++
		switch s[i] {
		case 'n', 'N':
			b.WriteByte('\n')
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// Param is one parameter to write.
type Param struct{ Name, Value string }

// Writer writes content lines, folded, with CRLF.
type Writer struct {
	w   *bufio.Writer
	err error
}

// NewWriter writes to w; call Flush at the end.
func NewWriter(w io.Writer) *Writer { return &Writer{w: bufio.NewWriter(w)} }

// Begin opens a component.
func (w *Writer) Begin(name string) { w.Line("BEGIN", name) }

// End closes a component.
func (w *Writer) End(name string) { w.Line("END", name) }

// Line writes "name;params:value", value as given (already escaped when
// TEXT).
func (w *Writer) Line(name, value string, params ...Param) {
	var b strings.Builder
	b.WriteString(name)
	for _, p := range params {
		b.WriteByte(';')
		b.WriteString(p.Name)
		b.WriteByte('=')
		v := strings.ReplaceAll(p.Value, `"`, "")
		if strings.ContainsAny(v, ":;,") {
			v = `"` + v + `"`
		}
		b.WriteString(v)
	}
	b.WriteByte(':')
	b.WriteString(value)
	w.write(Fold(b.String()))
}

// Text writes a TEXT property, escaped; nothing when s is "".
func (w *Writer) Text(name, s string, params ...Param) {
	if s != "" {
		w.Line(name, Escape(s), params...)
	}
}

func (w *Writer) write(s string) {
	if w.err == nil {
		_, w.err = w.w.WriteString(s)
	}
}

// Flush writes what is buffered and returns the first error met.
func (w *Writer) Flush() error {
	if w.err != nil {
		return w.err
	}
	return w.w.Flush()
}

// Fold cuts a content line into lines of at most 75 octets, never inside a
// UTF-8 character, each one after the first starting with a space, and
// ends it with CRLF.
func Fold(line string) string {
	var b strings.Builder
	limit := 75
	for len(line) > limit {
		cut := limit
		for cut > 0 && line[cut]&0xC0 == 0x80 {
			cut--
		}
		b.WriteString(line[:cut])
		b.WriteString("\r\n ")
		line = line[cut:]
		limit = 74 // the space counts
	}
	b.WriteString(line)
	b.WriteString("\r\n")
	return b.String()
}
