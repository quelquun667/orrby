package mapping

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The file Export-OrrbyRights.ps1 writes.
const (
	Format  = "orrby-ntfs-rights"
	Version = 1

	// MaxBytes and MaxRules bound an imported file: 10 MB, and 200,000
	// folders and rules together (a share of 20,000 folders with ten
	// explicit rules each).
	MaxBytes = 10 << 20
	MaxRules = 200_000

	maxPathBytes = 4096
	maxNameBytes = 256
)

// Export is a parsed file.
type Export struct {
	Root  string // the share as the script saw it, for display only
	Depth int
	// Complete: the script walked the whole share without an error, and
	// wrote every folder that cuts inheritance or has explicit rules at any
	// depth. Only a complete file can be applied (Refusals).
	Complete bool
	Folders  []Folder
	Errors   []ExportError // the folders the script could not read
}

// Folder is one folder of the share and its explicit rules.
type Folder struct {
	Path      string // relative, "/" separated, "" for the share itself
	Protected bool   // AreAccessRulesProtected: inheritance is cut
	Rules     []Rule
}

// Rule is one explicit access rule. A rule the parser could not read keeps
// its SID when it has one, and says why in Invalid.
type Rule struct {
	SID         string
	Name        string // the account name Windows gave, untrusted, for display
	Rights      Rights
	Type        ControlType
	Inheritance Inheritance
	Propagation Propagation
	Invalid     string
}

// ExportError is a folder the script could not read.
type ExportError struct {
	Path    string
	Message string
}

type rawExport struct {
	Format   string
	Version  int
	Root     string
	Depth    int
	Complete *bool
	Folders  []struct {
		Path                    string
		AreAccessRulesProtected *bool
		Rules                   []rawRule
	}
	Errors []ExportError
}

type rawRule struct {
	Sid               string
	Name              string
	FileSystemRights  json.RawMessage
	AccessControlType json.RawMessage
	InheritanceFlags  json.RawMessage
	PropagationFlags  json.RawMessage
	Error             string
}

// Parse reads a file written by Export-OrrbyRights.ps1. A file too large, of
// another format, or a folder with an unsafe path is refused as a whole; a
// rule it cannot read is kept with Invalid set, so that the plan can leave
// its SID out of that folder.
func Parse(r io.Reader) (*Export, error) {
	data, err := io.ReadAll(io.LimitReader(r, MaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxBytes {
		return nil, fmt.Errorf("the file is larger than %d MB", MaxBytes>>20)
	}
	if bytes.HasPrefix(data, []byte{0xFF, 0xFE}) || bytes.HasPrefix(data, []byte{0xFE, 0xFF}) {
		return nil, errors.New("the file is in UTF-16: save it in UTF-8")
	}
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})

	var raw rawExport
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("the file is not valid JSON: %w", err)
	}
	if raw.Format != Format || raw.Version != Version {
		return nil, fmt.Errorf("the file is not an export of Export-OrrbyRights.ps1 (format %q, version %d)", raw.Format, raw.Version)
	}
	count := len(raw.Folders)
	for _, f := range raw.Folders {
		count += len(f.Rules)
	}
	if count > MaxRules {
		return nil, fmt.Errorf("the file has more than %d folders and rules", MaxRules)
	}

	out := &Export{Root: clip(raw.Root), Depth: raw.Depth, Complete: raw.Complete != nil && *raw.Complete,
		Errors: raw.Errors}
	seen := make(map[string]bool, len(raw.Folders))
	for _, rf := range raw.Folders {
		p, err := CleanPath(rf.Path)
		if err != nil {
			return nil, err
		}
		if seen[strings.ToLower(p)] {
			return nil, fmt.Errorf("the folder %q appears twice", p)
		}
		seen[strings.ToLower(p)] = true
		if rf.AreAccessRulesProtected == nil {
			return nil, fmt.Errorf("the folder %q has no AreAccessRulesProtected", p)
		}
		f := Folder{Path: p, Protected: *rf.AreAccessRulesProtected}
		for _, rr := range rf.Rules {
			f.Rules = append(f.Rules, rr.parse())
		}
		out.Folders = append(out.Folders, f)
	}
	for i := range out.Errors {
		out.Errors[i].Path = clip(out.Errors[i].Path)
		out.Errors[i].Message = clip(out.Errors[i].Message)
	}
	return out, nil
}

func (rr rawRule) parse() Rule {
	r := Rule{Name: clip(rr.Name)}
	sid, ok := normalizeSID(rr.Sid)
	if ok {
		r.SID = sid
	}
	invalid := func(what string, err error) Rule {
		r.Invalid = what + ": " + err.Error()
		return r
	}
	switch {
	case rr.Error != "":
		r.Invalid = "the script could not read this rule: " + clip(rr.Error)
		return r
	case !ok:
		r.Invalid = fmt.Sprintf("%q is not a SID", clip(rr.Sid))
		return r
	}
	v, err := parseFlags(rr.FileSystemRights, rightNames32, ^uint32(0))
	if err != nil {
		return invalid("FileSystemRights", err)
	}
	r.Rights = Rights(v)
	if v, err = parseFlags(rr.AccessControlType, controlTypeNames, uint32(Deny)); err != nil {
		return invalid("AccessControlType", err)
	}
	r.Type = ControlType(v) // #nosec G115 -- bounded by parseFlags
	if v, err = parseFlags(rr.InheritanceFlags, inheritanceNames, uint32(ContainerInherit|ObjectInherit)); err != nil {
		return invalid("InheritanceFlags", err)
	}
	r.Inheritance = Inheritance(v) // #nosec G115 -- bounded by parseFlags
	if v, err = parseFlags(rr.PropagationFlags, propagationNames, uint32(NoPropagateInherit|InheritOnly)); err != nil {
		return invalid("PropagationFlags", err)
	}
	r.Propagation = Propagation(v) // #nosec G115 -- bounded by parseFlags
	return r
}

// CleanPath checks a folder's relative path and returns it with "/"
// separators. It refuses what could leave the share once the path is matched
// against a space: an absolute path, a drive or stream (":"), "." or "..",
// an empty segment, a control character.
func CleanPath(p string) (string, error) {
	if len(p) > maxPathBytes || !utf8.ValidString(p) {
		return "", fmt.Errorf("the folder path %q is too long or not UTF-8", clip(p))
	}
	p = strings.ReplaceAll(p, `\`, "/")
	if p == "" || p == "." {
		return "", nil
	}
	if strings.ContainsFunc(p, func(r rune) bool { return unicode.IsControl(r) || r == ':' }) {
		return "", fmt.Errorf("the folder path %q has a forbidden character", clip(p))
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", fmt.Errorf("the folder path %q is not a plain relative path", clip(p))
		}
	}
	return p, nil
}

// clip bounds a text from the file and makes it valid UTF-8: it is shown to
// an administrator, never acted on.
func clip(s string) string {
	s = strings.ToValidUTF8(s, "�")
	if len(s) <= maxNameBytes {
		return s
	}
	cut := maxNameBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}
