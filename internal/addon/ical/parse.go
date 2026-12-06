package ical

import (
	"bufio"
	"context"
	"errors"
	"io"
	"slices"
	"strings"
)

// MaxChildren bounds the components directly under the VCALENDAR that
// Parse reads: a calendar object holds one event or task, up to 1 000
// occurrences changed and 20 VTIMEZONEs (calobj), and a few X- components.
const MaxChildren = 1100

// Parse reads one whole VCALENDAR, its components and theirs, keeping
// every line as read (Prop.Raw), so that Encode gives the input back byte
// for byte. Anything that is not exactly one VCALENDAR, or that passes the
// limits of Decode (MaxLine, MaxDepth, MaxProps, MaxComponent, MaxParams,
// MaxParamValues, MaxName), or holds more than MaxChildren components under the
// VCALENDAR, is ErrInvalid: nothing is dropped as Decode's TooLarge. The
// caller bounds the size of r. ctx is looked at every 1 000 lines.
func Parse(ctx context.Context, r io.Reader) (*Component, error) {
	lr := &lineReader{r: bufio.NewReaderSize(r, 64<<10)}
	var cal *Component
	var stack []*Component
	used, calUsed, done := 0, 0, false
	for n := 1; ; n++ {
		if n%1000 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		line, raw, err := lr.next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if done {
			return nil, ErrInvalid // after the end of the VCALENDAR
		}
		p, values, err := readLine(line)
		if err != nil {
			return nil, ErrInvalid
		}
		cost := len(line) + paramCost*values
		if len(stack) >= 2 {
			if used += cost; used > MaxComponent {
				return nil, ErrInvalid
			}
		}
		switch p.Name {
		case "BEGIN":
			name := strings.ToUpper(p.Value)
			if name == "" || len(stack) >= MaxDepth {
				return nil, ErrInvalid
			}
			c := &Component{Name: name, begin: raw}
			if len(stack) == 0 {
				if name != "VCALENDAR" {
					return nil, ErrInvalid
				}
				cal = c
				stack = append(stack, c)
				continue
			}
			parent := stack[len(stack)-1]
			if len(stack) == 1 {
				if len(parent.Children) >= MaxChildren {
					return nil, ErrInvalid
				}
				used = cost
			}
			parent.Children = append(parent.Children, c)
			stack = append(stack, c)
		case "END":
			if len(stack) == 0 || strings.ToUpper(p.Value) != stack[len(stack)-1].Name {
				return nil, ErrInvalid
			}
			stack[len(stack)-1].end = raw
			stack = stack[:len(stack)-1]
			done = len(stack) == 0
		default:
			if len(stack) == 0 {
				return nil, ErrInvalid
			}
			if len(stack) == 1 {
				if calUsed += cost; calUsed > MaxComponent {
					return nil, ErrInvalid
				}
			}
			top := stack[len(stack)-1]
			if len(top.Props) >= MaxProps {
				return nil, ErrInvalid
			}
			p.Raw, p.gap = raw, len(top.Children)+1
			top.Props = append(top.Props, p)
		}
	}
	if !done {
		return nil, ErrInvalid
	}
	return cal, nil
}

// Encode writes cal, its components and theirs. A line read by Parse or
// Decode is written as read (Raw), a line built or changed by the code is
// written folded at 75 octets with CRLF, its parameters in the order read
// then by name. A property keeps its place among the children it was read
// between. What Parse read and nothing changed comes out byte for byte.
func Encode(w io.Writer, cal *Component) error {
	e := &encoder{w: bufio.NewWriter(w), ended: true}
	e.component(cal)
	if e.err != nil {
		return e.err
	}
	return e.w.Flush()
}

// encoder writes lines, and makes sure each starts on a line of its own:
// the last line of an input may end without a line break.
type encoder struct {
	w     *bufio.Writer
	ended bool
	err   error
}

func (e *encoder) write(s string) {
	if e.err != nil || s == "" {
		return
	}
	if !e.ended {
		_, e.err = e.w.WriteString("\r\n")
	}
	if e.err == nil {
		_, e.err = e.w.WriteString(s)
	}
	e.ended = strings.HasSuffix(s, "\n")
}

func (e *encoder) component(c *Component) {
	if c.begin != "" {
		e.write(c.begin)
	} else {
		e.write(Fold("BEGIN:" + c.Name))
	}
	next := 0
	for _, p := range c.Props {
		for p.gap > 0 && next < p.gap-1 && next < len(c.Children) {
			e.component(c.Children[next])
			next++
		}
		if p.Raw != "" {
			e.write(p.Raw)
		} else {
			e.write(Fold(p.line()))
		}
	}
	for ; next < len(c.Children); next++ {
		e.component(c.Children[next])
	}
	if c.end != "" {
		e.write(c.end)
	} else {
		e.write(Fold("END:" + c.Name))
	}
}

// line is the content line of p, unfolded: its parameters in the order
// read, then the others by name, each value quoted when it holds a colon,
// a semicolon or a comma.
func (p Prop) line() string {
	var b strings.Builder
	b.WriteString(p.Name)
	names := make([]string, 0, len(p.Params))
	for _, n := range p.order {
		if _, ok := p.Params[n]; ok && !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	var rest []string
	for n := range p.Params {
		if !slices.Contains(names, n) {
			rest = append(rest, n)
		}
	}
	slices.Sort(rest)
	for _, n := range append(names, rest...) {
		b.WriteByte(';')
		b.WriteString(n)
		b.WriteByte('=')
		for i, v := range p.Params[n] {
			if i > 0 {
				b.WriteByte(',')
			}
			v = strings.Map(func(r rune) rune {
				if r == '"' || r < 0x20 && r != '\t' || r == 0x7f {
					return -1
				}
				return r
			}, v)
			if strings.ContainsAny(v, ":;,") {
				v = `"` + v + `"`
			}
			b.WriteString(v)
		}
	}
	b.WriteByte(':')
	b.WriteString(p.Value)
	return b.String()
}
