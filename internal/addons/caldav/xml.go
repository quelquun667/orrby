package caldav

import (
	"bufio"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// The namespaces.
const (
	nsDAV    = "DAV:"
	nsCalDAV = "urn:ietf:params:xml:ns:caldav"
	nsCS     = "http://calendarserver.org/ns/"
	nsApple  = "http://apple.com/ns/ical/"
	nsOrrby  = "urn:orrby:caldav" // Orrby's codes
)

// The limits of a request's XML (PROPFIND, PROPPATCH, REPORT).
const (
	maxXMLBody    = 256 << 10
	maxXMLDepth   = 24
	maxXMLNodes   = 5000
	maxXMLText    = 8 << 10 // bytes of text in one element
	xmlCtxEvery   = 500     // tokens between two looks at the context
	xmlHeader     = `<?xml version="1.0" encoding="utf-8"?>` + "\n"
	multistatusNS = ` xmlns:D="DAV:" xmlns:C="` + nsCalDAV + `" xmlns:CS="` + nsCS + `" xmlns:A="` + nsApple + `"`
)

// node is one element of a request's XML.
type node struct {
	name     xml.Name
	attrs    []xml.Attr
	children []*node
	text     string
}

func (n *node) is(ns, local string) bool {
	return n != nil && n.name.Space == ns && n.name.Local == local
}

// child returns the first child named ns:local, nil when there is none.
func (n *node) child(ns, local string) *node {
	if n == nil {
		return nil
	}
	for _, c := range n.children {
		if c.is(ns, local) {
			return c
		}
	}
	return nil
}

// attr returns the attribute local (without a namespace).
func (n *node) attr(local string) (string, bool) {
	for _, a := range n.attrs {
		if a.Name.Space == "" && a.Name.Local == local {
			return a.Value, true
		}
	}
	return "", false
}

// readXML reads a request's body: nil for an empty one. encoding/xml in
// strict mode, without entities: a directive (DOCTYPE, ENTITY) is refused,
// an unknown entity is an error, and nothing external is ever read. The
// depth, the number of elements and the text of each are bounded; ctx is
// looked at every xmlCtxEvery tokens.
func readXML(ctx context.Context, r io.Reader) (*node, error) {
	d := xml.NewDecoder(r)
	d.Strict = true
	var (
		root  *node
		stack []*node
		count int
	)
	for tokens := 1; ; tokens++ {
		if tokens%xmlCtxEvery == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			var tooBig *http.MaxBytesError
			if errors.As(err, &tooBig) {
				return nil, errBodyTooLarge
			}
			return nil, errBadXML
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if count++; count > maxXMLNodes || len(stack) >= maxXMLDepth {
				return nil, errXMLTooComplex
			}
			n := &node{name: t.Name, attrs: t.Copy().Attr}
			if len(stack) == 0 {
				if root != nil {
					return nil, errBadXML
				}
				root = n
			} else {
				parent := stack[len(stack)-1]
				parent.children = append(parent.children, n)
			}
			stack = append(stack, n)
		case xml.EndElement:
			stack = stack[:len(stack)-1]
		case xml.CharData:
			if len(stack) == 0 {
				if len(bytes.TrimSpace(t)) > 0 {
					return nil, errBadXML
				}
				continue
			}
			top := stack[len(stack)-1]
			// The indentation between elements is not text: a client that
			// writes 1,000 hrefs one per line is not refused for it.
			if len(top.children) > 0 && len(bytes.TrimSpace(t)) == 0 {
				continue
			}
			if len(top.text)+len(t) > maxXMLText {
				return nil, errXMLTooComplex
			}
			top.text += string(t)
		case xml.Directive:
			return nil, errBadXML
		case xml.ProcInst:
			if t.Target != "xml" || root != nil {
				return nil, errBadXML
			}
		}
	}
	return root, nil
}

// esc escapes s for XML text or an attribute.
func esc(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// prefixes are the namespaces the answers declare once.
var prefixes = map[string]string{nsDAV: "D", nsCalDAV: "C", nsCS: "CS", nsApple: "A"}

// qname is the name to write for ns:local, and the declaration it needs
// when its namespace is not one of prefixes. Pure.
func qname(ns, local string) (name, decl string) {
	if p, ok := prefixes[ns]; ok {
		return p + ":" + local, ""
	}
	if ns == "" {
		return local, ` xmlns=""`
	}
	return "X:" + local, ` xmlns:X="` + esc(ns) + `"`
}

// propOut is one property of an answer: its value is XML, already written.
type propOut struct {
	name  pname
	value string
}

// propstat is the properties of one status.
type propstat struct {
	status int
	props  []propOut
}

// multistatus writes a 207 answer as it goes: nothing is sent before the
// first response, so that a refusal found first is still answered as one.
type multistatus struct {
	w       http.ResponseWriter
	bw      *bufio.Writer
	started bool
	sent    int       // bytes put since the last push of the deadline
	until   time.Time // the latest write deadline the answer may push to
}

// The write deadline of an answer that streams: the server's WriteTimeout
// (60 s from the request) would cut a first sync of 32 MiB on a link under
// 0.55 MB/s, and the client would start again forever. The deadline is
// pushed writeGrace ahead when the answer starts and at each writeStep
// bytes, never beyond writeCap after the start. Variables for the tests.
var (
	writeGrace = 60 * time.Second
	writeCap   = 30 * time.Minute
)

const writeStep = 1 << 20

func newMultistatus(w http.ResponseWriter) *multistatus { return &multistatus{w: w} }

func (m *multistatus) start() {
	if m.started {
		return
	}
	m.started = true
	m.until = time.Now().Add(writeCap)
	m.push()
	m.w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	m.w.WriteHeader(http.StatusMultiStatus)
	m.bw = bufio.NewWriterSize(m.w, 32<<10)
	m.put(xmlHeader + "<D:multistatus" + multistatusNS + ">")
}

func statusLine(code int) string {
	return "HTTP/1.1 " + strconv.Itoa(code) + " " + http.StatusText(code)
}

// response writes the properties of href.
func (m *multistatus) response(href string, stats []propstat) {
	m.start()
	m.put("<D:response><D:href>" + esc(href) + "</D:href>")
	for _, ps := range stats {
		if len(ps.props) == 0 {
			continue
		}
		m.put("<D:propstat><D:prop>")
		for _, p := range ps.props {
			name, decl := qname(p.name.ns, p.name.local)
			if p.value == "" {
				m.put("<" + name + decl + "/>")
			} else {
				m.put("<" + name + decl + ">" + p.value + "</" + name + ">")
			}
		}
		m.put("</D:prop><D:status>" + statusLine(ps.status) + "</D:status></D:propstat>")
	}
	m.put("</D:response>")
}

// status writes href with a status and no property (a 404 of a multiget, a
// deletion of a sync-collection).
func (m *multistatus) status(href string, code int) {
	m.start()
	m.put("<D:response><D:href>" + esc(href) + "</D:href><D:status>" + statusLine(code) + "</D:status></D:response>")
}

// finish closes the answer, after extra (XML, already written).
func (m *multistatus) finish(extra string) {
	m.start()
	m.put(extra + "</D:multistatus>")
	if err := m.bw.Flush(); err != nil {
		panic(http.ErrAbortHandler)
	}
}

// put writes s. The first error of the connection (the client gone, the
// deadline passed) stops the answer: nothing more is generated for no one.
func (m *multistatus) put(s string) {
	if m.sent += len(s); m.sent >= writeStep {
		m.sent = 0
		m.push()
	}
	if _, err := m.bw.WriteString(s); err != nil {
		panic(http.ErrAbortHandler)
	}
}

// push moves the write deadline writeGrace ahead, up to m.until. A writer
// that cannot (a test's recorder) keeps the server's.
func (m *multistatus) push() {
	d := time.Now().Add(writeGrace)
	if d.After(m.until) {
		d = m.until
	}
	_ = http.NewResponseController(m.w).SetWriteDeadline(d)
}
