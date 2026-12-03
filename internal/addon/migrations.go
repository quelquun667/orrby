package addon

import (
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// The checks below read an addon's goose SQL files with a small lexer: no
// SQL parser is shipped for them, and the rules only need to find the
// object a statement creates, changes or writes, and the target of each
// REFERENCES clause. Comments and string literals are skipped, quoted
// identifiers are never keywords, and names compare without case as in
// SQLite.

var migrationName = regexp.MustCompile(`^([0-9]+)_[^/]+\.sql$`)

// token is one lexical unit of SQL.
type token struct {
	text   string // lowercased for unquoted words, as written when quoted
	quoted bool   // a "quoted", `quoted` or [quoted] identifier
	punct  bool   // one punctuation character
	str    bool   // a string or blob literal (text is empty)
	val    string // the content of a string literal, quotes unescaped; empty for a blob
}

func (t token) is(word string) bool { return !t.quoted && !t.punct && !t.str && t.text == word }

func (t token) ident() bool { return !t.punct && !t.str && t.text != "" }

// lex splits SQL into tokens.
func lex(sql string) []token {
	var toks []token
	for i := 0; i < len(sql); {
		c := sql[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v':
			i++
		case c == '-' && i+1 < len(sql) && sql[i+1] == '-':
			for i < len(sql) && sql[i] != '\n' {
				i++
			}
		case c == '/' && i+1 < len(sql) && sql[i+1] == '*':
			end := strings.Index(sql[i+2:], "*/")
			if end < 0 {
				return toks
			}
			i += end + 4
		case c == '\'':
			end := closeQuote(sql, i, '\'')
			val := strings.ReplaceAll(sql[i+1:max(i+1, end-1)], "''", "'")
			toks = append(toks, token{str: true, val: val})
			i = end
		case c == '"' || c == '`':
			end := closeQuote(sql, i, c)
			text := strings.ReplaceAll(sql[i+1:max(i+1, end-1)], string([]byte{c, c}), string(c))
			toks = append(toks, token{text: text, quoted: true})
			i = end
		case c == '[':
			end := strings.IndexByte(sql[i:], ']')
			if end < 0 {
				end = len(sql) - i - 1
			}
			toks = append(toks, token{text: sql[i+1 : i+end], quoted: true})
			i += end + 1
		case isWordByte(c):
			j := i
			for j < len(sql) && isWordByte(sql[j]) {
				j++
			}
			word := strings.ToLower(sql[i:j])
			if word == "x" && j < len(sql) && sql[j] == '\'' { // blob literal
				j = closeQuote(sql, j, '\'')
				toks = append(toks, token{str: true})
			} else {
				toks = append(toks, token{text: word})
			}
			i = j
		default:
			toks = append(toks, token{text: string(c), punct: true})
			i++
		}
	}
	return toks
}

// closeQuote returns the index just after the quote that closes the one at
// i, where a doubled quote stands for itself.
func closeQuote(s string, i int, q byte) int {
	for j := i + 1; j < len(s); j++ {
		if s[j] == q {
			if j+1 < len(s) && s[j+1] == q {
				j++
				continue
			}
			return j + 1
		}
	}
	return len(s)
}

func isWordByte(c byte) bool {
	return c == '_' || c == '$' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}

// gooseSections splits a goose SQL file into its Up and Down parts.
func gooseSections(src string) (up, down string) {
	var b strings.Builder
	var upPart string
	inDown := false
	for line := range strings.SplitAfterSeq(src, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "--") {
			fields := strings.Fields(strings.TrimSpace(strings.TrimPrefix(t, "--")))
			if len(fields) >= 2 && fields[0] == "+goose" {
				switch strings.ToLower(fields[1]) {
				case "up":
					continue
				case "down":
					if !inDown {
						upPart, inDown = b.String(), true
						b.Reset()
					}
					continue
				}
			}
		}
		b.WriteString(line)
	}
	if !inDown {
		return b.String(), ""
	}
	return upPart, b.String()
}

// schemaCheck walks the statements of one migration section.
type schemaCheck struct {
	id      string
	prefix  string
	file    string
	section string
	created map[string]string // table -> module; nil for a Down section
	scratch map[string]bool   // tables this section created, which it may drop again
	errs    []error
}

func (c *schemaCheck) bad(format string, args ...any) {
	where := fmt.Sprintf("%s (%s): ", c.file, c.section)
	c.errs = append(c.errs, fmt.Errorf("%w: "+where+format, append([]any{ErrInvalidManifest}, args...)...))
}

// own reports whether name is an object the addon may create or write.
func (c *schemaCheck) own(name string) bool {
	name = strings.ToLower(name)
	return strings.HasPrefix(name, c.prefix) && name != VersionTable(c.id)
}

// name reads a possibly schema-qualified name at i. It returns the name
// and the index after it, or "" when there is no name.
func (c *schemaCheck) name(toks []token, i int) (string, int) {
	if i >= len(toks) || !toks[i].ident() {
		return "", i
	}
	if i+2 < len(toks) && toks[i+1].punct && toks[i+1].text == "." && toks[i+2].ident() {
		if schema := strings.ToLower(toks[i].text); schema != "main" {
			c.bad("object %q is in schema %q; addons only use main", toks[i+2].text, toks[i].text)
		}
		return strings.ToLower(toks[i+2].text), i + 3
	}
	return strings.ToLower(toks[i].text), i + 1
}

// skip advances i past the words given, in order, when they are all there.
func skip(toks []token, i int, words ...string) int {
	for k, w := range words {
		if i+k >= len(toks) || !toks[i+k].is(w) {
			return i
		}
	}
	return i + len(words)
}

func (c *schemaCheck) need(name, what string) {
	switch {
	case name == "":
		c.bad("cannot read the name of a %s", what)
	case !c.own(name):
		c.bad("%s %q is not named %s<name>", what, name, c.prefix)
	}
}

func (c *schemaCheck) run(toks []token) {
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		switch {
		case t.is("create"):
			c.create(toks, i+1)
		case t.is("drop"):
			j := i + 1
			if j < len(toks) && (toks[j].is("table") || toks[j].is("index") || toks[j].is("trigger") || toks[j].is("view")) {
				kind := toks[j].text
				name, _ := c.name(toks, skip(toks, j+1, "if", "exists"))
				c.need(name, kind)
				if kind == "table" && c.created != nil {
					if !c.scratch[name] {
						c.bad("table %q is dropped; an Up section only drops a scratch table it created itself, since migrations only add", name)
					}
					delete(c.created, name)
					delete(c.scratch, name)
				}
			}
		case t.is("alter") && i+1 < len(toks) && toks[i+1].is("table"):
			name, j := c.name(toks, i+2)
			c.need(name, "table")
			if c.created != nil && j < len(toks) && toks[j].is("drop") {
				c.bad("table %q loses a column; migrations only add", name)
			}
			if k := skip(toks, j, "rename", "to"); k != j {
				to, _ := c.name(toks, k)
				c.need(to, "table")
				if module, ok := c.created[name]; ok && c.created != nil {
					delete(c.created, name)
					c.created[to] = module
					if c.scratch[name] {
						delete(c.scratch, name)
						c.scratch[to] = true
					}
				}
			}
		case t.is("insert") || t.is("replace") && (i == 0 || !toks[i-1].is("or")):
			j := i + 1
			if t.is("insert") && j < len(toks) && toks[j].is("or") {
				j += 2
			}
			if j < len(toks) && toks[j].is("into") {
				name, _ := c.name(toks, j+1)
				c.need(name, "written table")
			}
		case t.is("delete") && i+1 < len(toks) && toks[i+1].is("from"):
			name, _ := c.name(toks, i+2)
			c.need(name, "written table")
		case t.is("update"):
			if i > 0 && (toks[i-1].is("on") || toks[i-1].is("do")) {
				continue // ON UPDATE action of a foreign key, or an upsert
			}
			j := i + 1
			if j < len(toks) && (toks[j].is("of") || toks[j].is("on")) {
				continue // trigger event
			}
			if j < len(toks) && toks[j].is("or") {
				j += 2
			}
			name, _ := c.name(toks, j)
			c.need(name, "written table")
		case t.is("references"):
			c.references(toks, i+1)
		case t.is("pragma") || t.is("attach") || t.is("detach") || t.is("vacuum"):
			c.bad("%s is not allowed in an addon migration", strings.ToUpper(t.text))
		}
	}
}

func (c *schemaCheck) create(toks []token, i int) {
	i = skip(toks, i, "temp")
	i = skip(toks, i, "temporary")
	i = skip(toks, i, "unique")
	if i >= len(toks) {
		return
	}
	switch {
	case toks[i].is("table"):
		name, _ := c.name(toks, skip(toks, i+1, "if", "not", "exists"))
		c.need(name, "table")
		if c.created != nil && c.own(name) {
			c.created[name] = ""
			c.scratch[name] = true
		}
	case toks[i].is("virtual") && i+1 < len(toks) && toks[i+1].is("table"):
		name, j := c.name(toks, skip(toks, i+2, "if", "not", "exists"))
		c.need(name, "table")
		module := ""
		if j+1 < len(toks) && toks[j].is("using") && toks[j+1].ident() {
			module = strings.ToLower(toks[j+1].text)
		}
		if shadowSuffixes[module] == nil {
			c.bad("virtual table %q uses module %q; addons use fts5, fts4 or rtree", name, module)
		}
		c.contentTable(toks[j:], name)
		if c.created != nil && c.own(name) {
			c.created[name] = module
			c.scratch[name] = true
		}
	case toks[i].is("index") || toks[i].is("trigger"):
		kind := toks[i].text
		name, j := c.name(toks, skip(toks, i+1, "if", "not", "exists"))
		c.need(name, kind)
		for ; j < len(toks); j++ {
			if toks[j].is("on") {
				table, _ := c.name(toks, j+1)
				c.need(table, kind+" target table")
				return
			}
		}
		c.bad("cannot find the table of %s %q", kind, name)
	case toks[i].is("view"):
		// A view is not in Tables, so erasing the addon would leave it
		// behind, and it can read any core table.
		name, _ := c.name(toks, skip(toks, i+1, "if", "not", "exists"))
		c.bad("view %q: addons do not create views", name)
	}
}

// contentTable checks the external content table of a virtual table
// (fts5 and fts4 "content=<table>"): it must be the addon's own, or the
// full-text index would be built from a core table. toks starts at USING.
func (c *schemaCheck) contentTable(toks []token, vtable string) {
	for k := 0; k+2 < len(toks) && (!toks[k].punct || toks[k].text != ";"); k++ {
		if !toks[k].is("content") || !toks[k+1].punct || toks[k+1].text != "=" {
			continue
		}
		v := toks[k+2]
		name := strings.ToLower(v.val)
		if !v.str {
			name = strings.ToLower(v.text)
		}
		if name != "" && !c.own(name) {
			c.bad("virtual table %q takes its content from %q, which is not named %s<name>", vtable, name, c.prefix)
		}
	}
}

// references checks the target of a REFERENCES clause: one of the addon's
// own tables, or users(id) with ON DELETE CASCADE. Nothing else of the core:
// files are reached through node_links.
func (c *schemaCheck) references(toks []token, i int) {
	name, j := c.name(toks, i)
	switch {
	case name == "":
		c.bad("cannot read the table of a REFERENCES clause")
	case c.own(name):
	case name == "users":
		namesID := j+2 < len(toks) && toks[j].punct && toks[j].text == "(" &&
			strings.EqualFold(toks[j+1].text, "id") && toks[j+2].punct && toks[j+2].text == ")"
		if !namesID {
			c.bad("a foreign key to users must name users(id)")
			return
		}
		for k := j + 3; k+2 < len(toks); k++ {
			if toks[k].punct && (toks[k].text == "," || toks[k].text == ")" || toks[k].text == ";") {
				break
			}
			if toks[k].is("on") && toks[k+1].is("delete") {
				if toks[k+2].is("cascade") {
					return
				}
				break
			}
		}
		c.bad("a foreign key to users(id) must be ON DELETE CASCADE")
	default:
		c.bad("foreign key to core table %q: addons may only reference users(id)", name)
	}
}

// checkMigrations applies the rules to every goose file of fsys, in version
// order, and returns the tables the Up sections leave (name -> module).
func checkMigrations(id string, fsys fs.FS) (map[string]string, []error) {
	var errs []error
	bad := func(format string, args ...any) {
		errs = append(errs, fmt.Errorf("%w: "+format, append([]any{ErrInvalidManifest}, args...)...))
	}
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		bad("cannot read migrations: %v", err)
		return nil, errs
	}
	type file struct {
		version int64
		name    string
	}
	var files []file
	versions := map[int64]string{}
	for _, e := range entries {
		m := migrationName.FindStringSubmatch(e.Name())
		if e.IsDir() || m == nil {
			bad("migrations hold only goose SQL files named NNN_name.sql, not %q", e.Name())
			continue
		}
		v, err := strconv.ParseInt(m[1], 10, 64)
		if err != nil || v < 1 {
			bad("migration %q has an invalid version", e.Name())
			continue
		}
		if other, dup := versions[v]; dup {
			bad("migrations %q and %q share version %d", other, e.Name(), v)
			continue
		}
		versions[v] = e.Name()
		files = append(files, file{v, e.Name()})
	}
	slices.SortFunc(files, func(a, b file) int { return int(min(max(a.version-b.version, -1), 1)) })

	created := map[string]string{}
	for _, f := range files {
		src, err := fs.ReadFile(fsys, path.Clean(f.name))
		if err != nil {
			bad("cannot read migration %q: %v", f.name, err)
			continue
		}
		up, down := gooseSections(string(src))
		for _, s := range []struct {
			name, sql string
			created   map[string]string
		}{{"up", up, created}, {"down", down, nil}} {
			c := &schemaCheck{id: id, prefix: TablePrefix(id), file: f.name, section: s.name, created: s.created, scratch: map[string]bool{}}
			c.run(lex(s.sql))
			errs = append(errs, c.errs...)
		}
	}
	return created, errs
}
