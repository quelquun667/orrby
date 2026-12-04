package notes

import (
	"io"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// The Markdown files of an export and an import (issue #8): one file per
// note, a header between two "---" lines, then the text exactly as it is
// kept. Everything in this file is pure: no database, no HTTP.

// mdNote is a note as a Markdown file.
type mdNote struct {
	ID      string
	Title   string
	Tags    []string
	Pinned  bool
	Created time.Time
	Updated time.Time
	Body    string
}

// mdStamp is how the header writes a date: RFC 3339 in UTC, to the
// millisecond the notes keep.
const mdStamp = "2006-01-02T15:04:05.000Z07:00"

// writeMarkdown writes n as a Markdown file with its header. readMarkdown
// gives back every field exactly, the text included.
func writeMarkdown(w io.Writer, n mdNote) error {
	var b strings.Builder
	b.WriteString("---\n")
	b.WriteString("id: " + yamlQuote(n.ID) + "\n")
	b.WriteString("title: " + yamlQuote(n.Title) + "\n")
	b.WriteString("tags: [")
	for i, t := range n.Tags {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(yamlQuote(t))
	}
	b.WriteString("]\n")
	b.WriteString("pinned: " + strconv.FormatBool(n.Pinned) + "\n")
	b.WriteString("created: " + n.Created.UTC().Format(mdStamp) + "\n")
	b.WriteString("updated: " + n.Updated.UTC().Format(mdStamp) + "\n")
	b.WriteString("---\n")
	if _, err := io.WriteString(w, b.String()); err != nil {
		return err
	}
	_, err := io.WriteString(w, n.Body)
	return err
}

// yamlQuote writes s as a YAML (and JSON) double-quoted string: the
// backslash, the quote and every character YAML reads as a line break or
// a control are escaped; the rest stays as it is.
func yamlQuote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '\\' || r == '"':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\t':
			b.WriteString(`\t`)
		case r < 0x20 || r == 0x7f || r == 0x85 || r == 0x2028 || r == 0x2029 || r == 0xfeff:
			b.WriteString(`\u`)
			h := strconv.FormatInt(int64(r), 16)
			b.WriteString(strings.Repeat("0", 4-len(h)) + h)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// mdHeader is what readMarkdown understood of a header. A field another
// application writes in a form this reader does not know is left out, as
// if absent.
type mdHeader struct {
	// Found: the file starts with a header this reader could read.
	Found bool
	ID    string
	// HasTitle: the header names the title, maybe empty.
	HasTitle bool
	Title    string
	Tags     []string
	Pinned   bool
	Created  time.Time
	Updated  time.Time
}

// maxHeader bounds the header of a file, in bytes: a closing line further
// down means the file has no header (its first line is a rule).
const maxHeader = 64 << 10

// readMarkdown splits a Markdown file into its header and its text. The
// header is optional and minimal: the keys id, title, tags (or tag),
// pinned, created and updated, as strings with or without quotes, lists
// [a, b] or "- a" lines; other keys are skipped. A file whose first lines
// do not read as such a header is all text.
func readMarkdown(data string) (mdHeader, string) {
	data = strings.TrimPrefix(data, "\uFEFF")
	first, rest, ok := cutLine(data)
	if !ok || strings.TrimRight(first, " \t\r") != "---" {
		return mdHeader{}, data
	}
	var lines []string
	for {
		line, after, ok := cutLine(rest)
		if !ok || len(data)-len(after) > maxHeader {
			return mdHeader{}, data
		}
		if t := strings.TrimRight(line, " \t\r"); t == "---" || t == "..." {
			h, ok := parseHeader(lines)
			if !ok {
				return mdHeader{}, data
			}
			return h, after
		}
		lines, rest = append(lines, line), after
	}
}

// cutLine returns the first line of s without its "\n", and what follows
// it; ok is false when s holds no "\n".
func cutLine(s string) (line, rest string, ok bool) {
	i := strings.IndexByte(s, '\n')
	if i < 0 {
		return s, "", false
	}
	return s[:i], s[i+1:], true
}

// parseHeader reads the lines between the two "---".
func parseHeader(lines []string) (mdHeader, bool) {
	h := mdHeader{Found: true}
	key := "" // the key whose "- item" lines follow
	for _, raw := range lines {
		line := strings.TrimRight(raw, " \t\r")
		trimmed := strings.TrimSpace(line)
		switch {
		case trimmed == "" || strings.HasPrefix(trimmed, "#"):
			continue
		case line[0] == ' ' || line[0] == '\t' || line[0] == '-':
			// An item of a list, or a line of a value that goes on.
			if key == "tags" {
				if item, ok := strings.CutPrefix(trimmed, "-"); ok {
					if t := yamlScalar(item); t != "" {
						h.Tags = append(h.Tags, t)
					}
				}
			}
			continue
		}
		name, value, ok := strings.Cut(line, ":")
		if !ok || !isHeaderKey(name) || (value != "" && value[0] != ' ' && value[0] != '\t') {
			return mdHeader{}, false
		}
		key = strings.ToLower(name)
		value = strings.TrimSpace(value)
		switch key {
		case "id":
			h.ID = yamlScalar(value)
		case "title":
			h.Title, h.HasTitle = yamlScalar(value), true
		case "tag":
			key = "tags"
			fallthrough
		case "tags":
			h.Tags = append(h.Tags, yamlList(value)...)
		case "pinned":
			switch strings.ToLower(yamlScalar(value)) {
			case "true", "yes", "on":
				h.Pinned = true
			}
		case "created":
			h.Created = parseStamp(yamlScalar(value))
		case "updated":
			h.Updated = parseStamp(yamlScalar(value))
		}
	}
	return h, true
}

// isHeaderKey reports a key of a header line: letters, digits, "_", "-"
// and spaces inside ("date created").
func isHeaderKey(s string) bool {
	if s == "" || s[0] == ' ' || s[len(s)-1] == ' ' {
		return false
	}
	for _, r := range s {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '-' && r != ' ' {
			return false
		}
	}
	return true
}

// yamlScalar reads one value: double-quoted (with escapes), single-quoted
// (” for a quote) or plain (a " #" starts a comment).
func yamlScalar(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	switch v[0] {
	case '"':
		s, _ := doubleQuoted(v)
		return s
	case '\'':
		s, _ := singleQuoted(v)
		return s
	case '#':
		return ""
	}
	if i := strings.Index(v, " #"); i >= 0 {
		v = v[:i]
	}
	return strings.TrimSpace(v)
}

// doubleQuoted reads a "…" string at the start of v and returns it and the
// rest of v after the closing quote.
func doubleQuoted(v string) (string, string) {
	var b strings.Builder
	for i := 1; i < len(v); i++ {
		c := v[i]
		switch {
		case c == '"':
			return b.String(), v[i+1:]
		case c == '\\' && i+1 < len(v):
			i++
			switch e := v[i]; e {
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case 'r':
				b.WriteByte('\r')
			case '0':
				b.WriteByte(0)
			case 'x', 'u', 'U':
				n := map[byte]int{'x': 2, 'u': 4, 'U': 8}[e]
				if i+n < len(v) {
					code, err := strconv.ParseUint(v[i+1:i+1+n], 16, 32)
					if err == nil && code <= unicode.MaxRune {
						if r := rune(code); utf8.ValidRune(r) {
							b.WriteRune(r)
							i += n
							continue
						}
					}
				}
				b.WriteByte(e)
			default:
				b.WriteByte(e) // \" \\ \/ and the others: the character itself
			}
		default:
			b.WriteByte(c)
		}
	}
	return b.String(), "" // no closing quote: what was read
}

// singleQuoted reads a '…' string at the start of v.
func singleQuoted(v string) (string, string) {
	var b strings.Builder
	for i := 1; i < len(v); i++ {
		if v[i] == '\'' {
			if i+1 < len(v) && v[i+1] == '\'' {
				b.WriteByte('\'')
				i++
				continue
			}
			return b.String(), v[i+1:]
		}
		b.WriteByte(v[i])
	}
	return b.String(), ""
}

// yamlList reads a list value: [a, "b, c"], or a plain value with commas
// ("a, b"). An empty value is no item: "- a" lines may follow.
func yamlList(v string) []string {
	v = strings.TrimSpace(v)
	inner, ok := strings.CutPrefix(v, "[")
	if !ok {
		var out []string
		for item := range strings.SplitSeq(yamlScalar(v), ",") {
			if t := strings.TrimSpace(item); t != "" {
				out = append(out, t)
			}
		}
		return out
	}
	var out []string
	for {
		inner = strings.TrimLeft(inner, " \t,")
		if inner == "" || inner[0] == ']' {
			return out
		}
		var item string
		switch inner[0] {
		case '"':
			item, inner = doubleQuoted(inner)
		case '\'':
			item, inner = singleQuoted(inner)
		default:
			end := strings.IndexAny(inner, ",]")
			if end < 0 {
				end = len(inner)
			}
			item, inner = strings.TrimSpace(inner[:end]), inner[end:]
		}
		if item != "" {
			out = append(out, item)
		}
	}
}

// stampLayouts are the dates a header may hold: Orrby's, Joplin's
// ("2026-11-30 09:00:00Z"), and plain dates. A date without a zone is UTC.
var stampLayouts = []string{
	time.RFC3339Nano,
	"2006-01-02 15:04:05Z07:00",
	"2006-01-02T15:04:05",
	"2006-01-02 15:04:05",
	"2006-01-02T15:04",
	"2006-01-02 15:04",
	"2006-01-02",
}

// parseStamp reads a date of a header, the zero time when it is not one.
func parseStamp(s string) time.Time {
	for _, l := range stampLayouts {
		if t, err := time.Parse(l, s); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

// cleanText makes a title, a notebook or a tag that came from a file fit
// the rules of the API: no control and no invisible format character (they
// are dropped), no space at either end, at most max characters.
func cleanText(s string, max int) string {
	s = strings.ToValidUTF8(s, "")
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || isHiddenFormat(r) {
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > max {
		s = strings.TrimSpace(string([]rune(s)[:max]))
	}
	return s
}

// maxFileStem bounds the name of a file or folder of an export without its
// " (n)" and ".md", in bytes of UTF-8: far under the 255 bytes of the file
// systems, with room left for both.
const maxFileStem = 120

// windowsReserved are the names Windows refuses for a file, whatever the
// extension: COM and LPT with a digit from 0 to 9 or a superscript one,
// two or three (Windows counts them as digits there), and the console's
// CONIN$ and CONOUT$.
var windowsReserved = map[string]bool{"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"CONIN$": true, "CONOUT$": true,
	"COM0": true, "COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true, "COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"COM\u00b9": true, "COM\u00b2": true, "COM\u00b3": true,
	"LPT0": true, "LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true, "LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
	"LPT\u00b9": true, "LPT\u00b2": true, "LPT\u00b3": true}

// lookalikeSeparators are the characters Windows may turn into "/", "\"
// or "." when it writes a name in an ANSI code page (its "best fit"), so
// that a name holding them could climb out of its folder once unpacked:
// the fullwidth solidus, reverse solidus and full stop, the division
// slash, the fraction slash and the big solidus.
const lookalikeSeparators = "\uff0f\uff3c\uff0e\u2215\u2044\u29f8"

// safeFileName turns a title or a notebook name into a name every system
// takes (Windows, macOS, Linux): the characters they refuse, and those
// Windows may turn into a separator or a dot, become "_",
// no "." at the start (a hidden file, which an import skips), no "." or
// space at the end, no name Windows keeps for itself, at most maxFileStem
// bytes. It is never empty, never "." nor "..", and holds no separator.
func safeFileName(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case strings.ContainsRune(`<>:"/\|?*`+lookalikeSeparators, r), unicode.IsControl(r), isHiddenFormat(r), r == utf8.RuneError:
			return '_'
		}
		return r
	}, strings.ToValidUTF8(s, "_"))
	s = strings.TrimSpace(s)
	if len(s) > maxFileStem {
		cut := maxFileStem
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		s = s[:cut]
	}
	s = strings.TrimRight(s, ". ")
	if strings.HasPrefix(s, ".") {
		s = "_" + s[1:]
	}
	if s == "" {
		return "Untitled"
	}
	base, _, _ := strings.Cut(s, ".")
	if windowsReserved[strings.ToUpper(strings.TrimSpace(base))] {
		s = "_" + s
	}
	return s
}

// nameSet gives the names of one folder of an export, each once: a second
// "Title" becomes "Title (2)". Names are compared without case, as macOS
// and Windows do.
type nameSet map[string]bool

// unique returns stem, or stem (n) with the first n not yet given, and
// marks it given. ext is added to the name compared ("" for a folder).
func (s nameSet) unique(stem, ext string) string {
	name := stem
	for n := 2; s[strings.ToLower(name+ext)]; n++ {
		name = stem + " (" + strconv.Itoa(n) + ")"
	}
	s[strings.ToLower(name+ext)] = true
	return name
}

// folderOf reports whether folder is the name an export gives a notebook
// called notebook: its safe name, or that name with a " (n)".
func folderOf(folder, notebook string) bool {
	safe := safeFileName(notebook)
	if strings.EqualFold(folder, safe) {
		return true
	}
	rest, ok := strings.CutPrefix(strings.ToLower(folder), strings.ToLower(safe)+" (")
	if !ok {
		return false
	}
	num, ok := strings.CutSuffix(rest, ")")
	n, err := strconv.Atoi(num)
	return ok && err == nil && n >= 2
}

// zipPath is where an entry of an imported zip puts its note.
type zipPath struct {
	// Ignore: a folder, a hidden file or folder, or macOS's __MACOSX.
	Ignore bool
	// Bad: a name that climbs out (".."); listed as invalid.
	Bad bool
	// Folder is the first folder ("" at the root): the notebook.
	Folder string
	// Nested: the file is deeper than one folder.
	Nested bool
	// File is the file's own name.
	File string
}

// splitZipPath reads the name of a zip entry. Nothing is ever written to
// a disk from it: it only names a notebook and a title.
func splitZipPath(name string) zipPath {
	name = strings.ToValidUTF8(strings.ReplaceAll(name, `\`, "/"), "_")
	dir := strings.HasSuffix(name, "/")
	var parts []string
	for p := range strings.SplitSeq(name, "/") {
		switch p {
		case "", ".":
			continue
		case "..":
			return zipPath{Bad: true, File: name}
		}
		if strings.HasPrefix(p, ".") || p == "__MACOSX" {
			return zipPath{Ignore: true}
		}
		parts = append(parts, p)
	}
	if len(parts) == 0 || dir {
		return zipPath{Ignore: true}
	}
	z := zipPath{File: parts[len(parts)-1]}
	if len(parts) > 1 {
		z.Folder, z.Nested = parts[0], len(parts) > 2
	}
	return z
}

// markdownStem returns the name of a Markdown file without its ".md"
// (any case), and false for any other file.
func markdownStem(file string) (string, bool) {
	if len(file) > 3 && strings.EqualFold(file[len(file)-3:], ".md") {
		return file[:len(file)-3], true
	}
	return file, false
}
