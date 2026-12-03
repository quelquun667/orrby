package convert

import (
	"strings"
	"unicode/utf8"

	"github.com/quelquun667/orrby/internal/addons/convert/actions"
)

// The decisions of the addon, pure: what the "Convert" menu offers for a
// file, and whether a conversion may start. The routes and the task only
// gather the facts (Subject) and apply them.

// Codes a refusal or a failure is shown with (the web app translates them).
const (
	CodeToolsMissing = "tools_missing" // no Tools service, or it does not answer
	CodeUnsupported  = "unsupported"   // not a file this conversion reads
	CodeTooLarge     = "too_large"     // the file or its result is over the limits
	CodeTooLong      = "too_long"      // the media lasts longer than the limit
	CodeQuota        = "quota"         // the result would not fit in the quota
	CodeDiskFull     = "disk_full"     // the disk of the data is full
	CodeNotFound     = "not_found"     // the file is gone, or was changed while it was read
	CodeForbidden    = "forbidden"     // no right to read the file or to add one next to it
	CodeUnreadable   = "unreadable"    // ffmpeg could not read it (damaged, truncated)
	CodeTimeout      = "timeout"       // the conversion took longer than its limit
	CodeBadOption    = "bad_option"    // an option out of range, or a size needed
	CodeMixed        = "mixed"         // a selection of files of different kinds
)

// Subject is what is known of a file and of the person who would convert it.
type Subject struct {
	// Tools is whether conversions can run now.
	Tools bool
	// CanRead: the person may open the file; CanWrite: they may add a file
	// to its folder.
	CanRead, CanWrite bool
	IsDir             bool
	// MIME is the type Orrby detected from the content at upload.
	MIME string
	Size int64
}

// Offer is one entry of the "Convert" menu.
type Offer struct {
	ID     string         `json:"id"`
	Family actions.Family `json:"family"`
	Ext    string         `json:"ext"`
	// Resize: the action takes a size; NeedsSize: on this file only with a
	// size (it keeps its format).
	Resize    bool `json:"resize"`
	NeedsSize bool `json:"needsSize"`
}

// Offers returns the menu for s: nothing without the Tools service, for a
// folder, without the rights, or for a file no action reads or that is
// over every limit.
func Offers(s Subject) []Offer {
	out := []Offer{}
	if !s.Tools || s.IsDir || !s.CanRead || !s.CanWrite {
		return out
	}
	for _, a := range actions.For(s.MIME) {
		if s.Size > a.MaxInput {
			continue
		}
		out = append(out, Offer{ID: a.ID, Family: a.Family, Ext: a.Ext, Resize: a.Resize, NeedsSize: a.NeedsResize(s.MIME)})
	}
	return out
}

// Decide says whether the action id with o may start on s: "" when it
// may, otherwise the code of the refusal. The order is the one a person
// can act on: the service, the rights, the file, the options; a folder is
// never converted, whatever the rights (gather does not weigh them for it).
func Decide(s Subject, id string, o actions.Options) string {
	a, ok := actions.Lookup(id)
	switch {
	case !ok:
		return CodeBadOption
	case !s.Tools:
		return CodeToolsMissing
	case s.IsDir:
		return CodeUnsupported
	case !s.CanRead || !s.CanWrite:
		return CodeForbidden
	case !a.Takes(s.MIME):
		return CodeUnsupported
	case s.Size > a.MaxInput:
		return CodeTooLarge
	case a.Validate(o, s.MIME) != nil:
		return CodeBadOption
	}
	return ""
}

// SameFamily reports whether the files of types mimes are of one kind that
// a conversion reads: a selection is converted only then.
func SameFamily(mimes []string) bool {
	if len(mimes) == 0 {
		return false
	}
	f := actions.FamilyOf(mimes[0])
	if f == "" {
		return false
	}
	for _, m := range mimes[1:] {
		if actions.FamilyOf(m) != f {
			return false
		}
	}
	return true
}

// Mixed reports whether the files of types mimes are of more than one
// kind, a type no conversion reads counting as a kind of its own: such a
// selection is refused whole ("mixed"), before the action is weighed
// against each file. One file, or files all of one unknown type, are not
// mixed: Decide then says why they cannot be converted.
func Mixed(mimes []string) bool {
	if len(mimes) < 2 {
		return false
	}
	for _, m := range mimes[1:] {
		if actions.FamilyOf(m) != actions.FamilyOf(mimes[0]) {
			return true
		}
	}
	return false
}

// nameMaxBytes is the longest name the core takes (files.NameMaxBytes).
const nameMaxBytes = 255

// OutputName is the name of the result: the original's without its
// extension, and the action's ("Beach.png" to "Beach.webp"). The core
// turns a taken name into "Beach (2).webp". A base too long for the new
// extension is shortened, never in the middle of a character.
func OutputName(name string, a actions.Action) string {
	base := name
	if i := strings.LastIndexByte(name, '.'); i > 0 {
		base = name[:i]
	}
	if cut := nameMaxBytes - len(a.Ext); len(base) > cut {
		for cut > 0 && !utf8.RuneStart(base[cut]) {
			cut--
		}
		base = strings.TrimRight(base[:cut], " ")
	}
	return base + a.Ext
}

// Estimate is the size a result is expected to have, checked against the
// quota before a conversion starts (the quota cuts it anyway while it is
// written): a picture or a video keeps about half of its weight, a sound
// made MP3 a fifth; at least one byte, so a full quota refuses at once.
func Estimate(a actions.Action, size int64) int64 {
	var e int64
	switch a.Family {
	case actions.Audio:
		e = size / 5
	default:
		e = size / 2
	}
	return max(e, 1)
}

// QuotaAllows reports whether a result of estimate bytes fits in what is
// left (left, when limited).
func QuotaAllows(left int64, limited bool, estimate int64) bool {
	return !limited || estimate <= left
}
