package quota

import (
	"path"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The scopes, kinds and effects of a file type rule (00032, types.ts).
const (
	ScopeServer = "server"
	ScopeGroup  = "group"
	ScopeSpace  = "space"

	KindExtension = "extension"
	KindMime      = "mime"

	EffectAllow = "allow"
	EffectDeny  = "deny"
)

// Rule is one file type rule. GroupID is set for scope group only, SpaceID
// for scope space only.
type Rule struct {
	ID      int64
	Scope   string
	GroupID int64
	SpaceID int64
	Kind    string
	Pattern string
	Effect  string
}

// Place is where a file lands, as the rules see it (owner's decisions,
// 2026-11-25): a team space's own rules apply in it; the groups' rules only
// in a personal space, those of its owner's groups; a mounted space has the
// server's rules only (Team false, no GroupIDs).
type Place struct {
	SpaceID  int64
	Team     bool
	GroupIDs []int64
}

// FileTypeAllowed decides whether a file named name, of type mime (the type
// deduced from the name, MimeFromName), may land in place:
//  1. a matching deny of the narrow place (the team space's rules, or all
//     the counting groups' together) refuses, whatever it also allows;
//  2. a matching deny of the server refuses, unless the narrow place has an
//     allow of the same kind and exactly the same pattern;
//  3. else allowed.
//
// The refusing rule is returned with false.
func FileTypeAllowed(rules []Rule, name, mime string, place Place) (bool, *Rule) {
	lowered := NormalName(name)
	mime = strings.ToLower(mime)
	// An NTFS stream ("tool.exe::$DATA", "tool.exe:x") is the file before
	// the first colon: judge that name too, with its own type.
	streamless, mimeless := "", ""
	if i := strings.IndexByte(lowered, ':'); i > 0 {
		streamless = NormalName(lowered[:i])
		mimeless = typeOfExtension(path.Ext(streamless))
	}
	matches := func(r Rule, name, mime string) bool {
		if matchesName(r, name, mime) {
			return true
		}
		return streamless != "" && matchesName(r, streamless, mimeless)
	}
	var narrow []Rule
	for _, r := range rules {
		if inNarrow(r, place) {
			narrow = append(narrow, r)
		}
	}
	for i, r := range narrow {
		if r.Effect == EffectDeny && matches(r, lowered, mime) {
			return false, &narrow[i]
		}
	}
	for i, r := range rules {
		if r.Scope != ScopeServer || r.Effect != EffectDeny || !matches(r, lowered, mime) {
			continue
		}
		if !lifted(narrow, r) {
			return false, &rules[i]
		}
	}
	return true, nil
}

func inNarrow(r Rule, p Place) bool {
	switch r.Scope {
	case ScopeSpace:
		return p.Team && r.SpaceID == p.SpaceID
	case ScopeGroup:
		if p.Team {
			return false
		}
		for _, g := range p.GroupIDs {
			if g == r.GroupID {
				return true
			}
		}
	}
	return false
}

// lifted reports whether the narrow place allows exactly what deny refuses.
func lifted(narrow []Rule, deny Rule) bool {
	for _, r := range narrow {
		if r.Effect == EffectAllow && r.Kind == deny.Kind && r.Pattern == deny.Pattern {
			return true
		}
	}
	return false
}

// matchesName reports whether r names the file (name as NormalName gives it).
func matchesName(r Rule, name, mime string) bool {
	switch r.Kind {
	case KindExtension:
		return strings.HasSuffix(name, "."+r.Pattern)
	case KindMime:
		if mime == "" {
			return false
		}
		if family, ok := strings.CutSuffix(r.Pattern, "/*"); ok {
			return strings.HasPrefix(mime, family+"/")
		}
		return mime == r.Pattern
	}
	return false
}

// MimeFromName is the type Orrby deduces from a name (NormalName, then the
// built-in table, mimetable.go): never from the content, never from the
// machine's own table for a common extension.
func MimeFromName(name string) string {
	return typeOfExtension(path.Ext(NormalName(name)))
}

// NormalName is name as the file type rules read it, in lower case: without
// its format characters (zero width joiners and the like, anywhere), then
// without its trailing dots and spaces. "tool.exe.", "tool.exe " and
// "tool.EXE" all end in ".exe": Windows drops a trailing dot or space when
// it saves the file, and a joiner shows nothing (owner's decision,
// 2026-11-25).
func NormalName(name string) string {
	name = strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, name)
	name = strings.TrimRightFunc(name, func(r rune) bool { return r == '.' || unicode.IsSpace(r) })
	return strings.ToLower(name)
}

// The field codes of a refused pattern.
const (
	FieldInvalid = "invalid"
	FieldTooLong = "too_long"
)

// NormalPattern trims and lowers a pattern, then checks it: an extension
// (1 to 32 characters, no "/" nor "\", no space or control character, no
// dot at either end nor two in a row) or a MIME type ("type/subtype" or
// "type/*", at most 127 characters, letters, digits and !#$&^_.+-).
func NormalPattern(kind, pattern string) (string, string) {
	p := strings.ToLower(strings.TrimSpace(pattern))
	switch kind {
	case KindExtension:
		if p == "" || !utf8.ValidString(p) {
			return "", FieldInvalid
		}
		if utf8.RuneCountInString(p) > 32 {
			return "", FieldTooLong
		}
		if strings.HasPrefix(p, ".") || strings.HasSuffix(p, ".") || strings.Contains(p, "..") ||
			strings.ContainsAny(p, `/\`) || strings.IndexFunc(p, func(r rune) bool {
			return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
		}) >= 0 {
			return "", FieldInvalid
		}
		return p, ""
	case KindMime:
		if len(p) > 127 {
			return "", FieldTooLong
		}
		typ, sub, ok := strings.Cut(p, "/")
		if !ok || !mimeToken(typ) || (sub != "*" && !mimeToken(sub)) {
			return "", FieldInvalid
		}
		return p, ""
	}
	return "", FieldInvalid
}

func mimeToken(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && !strings.ContainsRune("!#$&^_.+-", r) {
			return false
		}
	}
	return true
}
