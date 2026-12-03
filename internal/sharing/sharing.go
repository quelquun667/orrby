// Package sharing holds the decisions of share links and drop links (v0.5,
// issues #245 and #246): who may create one, whether a link works now, what
// a visitor sees of a shared folder, which download counts. Every function
// is pure, tested without database or HTTP; internal/api only wires them.
//
// A link acts with its creator's rights, read again at every request
// through internal/access: the caller hands the creator's level on the item
// (CreatorState.Level), never a copy of it.
package sharing

import (
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/auth"
)

// Kind is what a link does.
type Kind string

// The kinds of link.
const (
	Share Kind = "share" // show a file or a folder
	Drop  Kind = "drop"  // receive files into a folder
)

// Valid reports whether k is a known kind.
func (k Kind) Valid() bool { return k == Share || k == Drop }

// State is a link's state at one instant (Usable). Only Active answers on
// the public routes.
type State string

// The states, in the order Usable decides them.
const (
	Active    State = "active"
	Disabled  State = "disabled"
	Broken    State = "broken"
	Deleted   State = "deleted"
	Trashed   State = "trashed"
	Expired   State = "expired"
	Exhausted State = "exhausted"
)

// Setting is a person's or a group's own setting of the permission "Create
// links"; SettingDefault means none.
type Setting string

// The settings.
const (
	SettingDefault   Setting = "default"
	SettingAllowed   Setting = "allowed"
	SettingForbidden Setting = "forbidden"
)

// ParseSetting reads a setting as the API sends it; ok is false for any
// other value.
func ParseSetting(s string) (Setting, bool) {
	switch v := Setting(s); v {
	case SettingDefault, SettingAllowed, SettingForbidden:
		return v, true
	}
	return "", false
}

// Default is the server's default of the permission.
type Default string

// The server's defaults.
const (
	Everyone    Default = "everyone"
	AllowedOnly Default = "allowed_only"
)

// Source says what decided a person's permission.
type Source string

// The sources.
const (
	SourceAdmin   Source = "admin"
	SourceOwn     Source = "own"
	SourceGroup   Source = "group"
	SourceDefault Source = "default"
)

// CreateLinkPermission decides the permission "Create links" (owner's
// decision, 2026-11-22), in this order: an administrator always may; else
// the person's own setting when it is allowed or forbidden; else their
// groups, forbidden when one of them forbids (a forbidding group wins, as a
// deny entry does), else allowed when one allows; else the server's default
// (anything but Everyone forbids).
func CreateLinkPermission(isAdmin bool, own Setting, groups []Setting, serverDefault Default) (allowed bool, source Source) {
	if isAdmin {
		return true, SourceAdmin
	}
	switch own {
	case SettingAllowed:
		return true, SourceOwn
	case SettingForbidden:
		return false, SourceOwn
	}
	anyAllowed := false
	for _, g := range groups {
		switch g {
		case SettingForbidden:
			return false, SourceGroup
		case SettingAllowed:
			anyAllowed = true
		}
	}
	if anyAllowed {
		return true, SourceGroup
	}
	return serverDefault == Everyone, SourceDefault
}

// Errors of MayCreate and MayDrop.
var (
	// ErrForbidden: the creator holds less than write on the item (403).
	ErrForbidden = errors.New("sharing: write on the item is needed")
	// ErrNotFolder: a drop link needs a folder (422 nodeId invalid).
	ErrNotFolder = errors.New("sharing: a drop link needs a folder")
	// ErrInTrash: the item is in the trash (422 nodeId invalid).
	ErrInTrash = errors.New("sharing: the item is in the trash")
	// ErrUnavailable: the drop link cannot take another file.
	ErrUnavailable = errors.New("sharing: the link does not work")
	// ErrTooLarge: the file is larger than the drop link takes.
	ErrTooLarge = errors.New("sharing: the file is too large for this link")
)

// Item is the item a link is created on.
type Item struct {
	IsDir   bool
	Trashed bool
}

// MayCreate decides whether a person whose level on item is level may make
// a link of kind on it: an item that is not in the trash, write on it, and a
// folder for a drop link. The permission "Create links" is checked before
// (CreateLinkPermission).
func MayCreate(kind Kind, level access.Level, item Item) error {
	switch {
	case item.Trashed:
		return ErrInTrash
	case !access.Allows(level, access.Modify):
		return ErrForbidden
	case kind == Drop && !item.IsDir:
		return ErrNotFolder
	}
	return nil
}

// Link is a link as the decisions see it.
type Link struct {
	Kind   Kind
	NodeID string
	// ExpiresAt is zero for a link that never expires.
	ExpiresAt time.Time
	Disabled  bool
	// MaxDownloads, MaxFiles and MaxFileBytes are 0 without a limit.
	MaxDownloads  int64
	Downloads     int64
	MaxFiles      int64
	FilesReceived int64
	MaxFileBytes  int64
}

// ItemState is the link's item now.
type ItemState struct {
	// Exists is false once the item is deleted for good.
	Exists  bool
	Trashed bool
}

// CreatorState is the link's creator now.
type CreatorState struct {
	// Exists is false once the account is deleted.
	Exists   bool
	Disabled bool
	// Level is the creator's level on the item, read through
	// internal/access; it is looked at only while the item is live (a
	// trashed or deleted item says more by its own state).
	Level access.Level
	// MayCreateLinks is CreateLinkPermission's answer for the creator.
	MayCreateLinks bool
}

// Usable is the link's state at now: the first that applies of disabled,
// broken (the creator is gone, disabled, without the permission "Create
// links", or without write on a live item), deleted, trashed, expired,
// exhausted (the limit of downloads or files reached), else active.
func Usable(link Link, item ItemState, creator CreatorState, now time.Time) State {
	live := item.Exists && !item.Trashed
	switch {
	case link.Disabled:
		return Disabled
	case !creator.Exists || creator.Disabled || !creator.MayCreateLinks ||
		(live && !access.Allows(creator.Level, access.Modify)):
		return Broken
	case !item.Exists:
		return Deleted
	case item.Trashed:
		return Trashed
	case !link.ExpiresAt.IsZero() && !now.Before(link.ExpiresAt):
		return Expired
	case link.Kind == Share && link.MaxDownloads > 0 && link.Downloads >= link.MaxDownloads,
		link.Kind == Drop && link.MaxFiles > 0 && link.FilesReceived >= link.MaxFiles:
		return Exhausted
	}
	return Active
}

// Step is one folder or file on the way from a node up to the link's item.
type Step struct {
	ID     string
	Hidden bool // the node's "hidden without access" flag
}

// Child is a node a visitor asks for: Steps run from the node itself up to
// the link's item included (a single step when the node is the item).
type Child struct {
	Steps []Step
}

// VisitorSees reports whether a visitor of link may see node: the link's
// item or something below it, with nothing hidden on the way below the item
// (the item itself was chosen by its creator), and that the creator may
// read. What fails is answered like a link that does not work, so a hidden
// name is never told.
func VisitorSees(link Link, node Child, creatorLevel access.Level) bool {
	n := len(node.Steps)
	if n == 0 || node.Steps[n-1].ID != link.NodeID || !access.Allows(creatorLevel, access.View) {
		return false
	}
	for _, s := range node.Steps[:n-1] {
		if s.Hidden {
			return false
		}
	}
	return true
}

// ZipFate is what a public zip already begun does with its next entry.
type ZipFate int

// The fates of an entry of a public zip.
const (
	ZipSend ZipFate = iota // sent
	ZipSkip                // left out, the zip goes on
	ZipStop                // the zip is cut
)

// ZipRun is what a public zip already begun reads again of its link, on
// an entry's turn.
type ZipRun struct {
	// State is the link's state (Usable).
	State State
	// PasswordAtStart and PasswordNow are the link's password hash when the
	// zip began (the one its cookie was checked against) and now; "" for
	// none.
	PasswordAtStart, PasswordNow string
}

// ZipEntryFate judges, on its turn, an entry of a public zip already begun
// (#329, #359): an entry goes only while a new request of the same zip
// would still send it. The zip is cut once the link no longer serves what
// it counted (TicketServes: active, or its limit reached by this zip), or
// once a password was set or changed since it began (a removed one cuts
// nothing: the visitor keeps the right to read). An entry is left out once
// a visitor of link (its NodeID the link's own item, not the zipped
// folder) may no longer see it (VisitorSees on the steps read again up to
// that item: the zipped folder moved out of it, or a folder hidden on the
// way, the zipped one included). The creator's right is judged apart,
// folder by folder (the zip's own check). Pure.
func ZipEntryFate(run ZipRun, link Link, node Child) ZipFate {
	if !TicketServes(run.State) || (run.PasswordNow != "" && run.PasswordNow != run.PasswordAtStart) {
		return ZipStop
	}
	if !VisitorSees(link, node, access.Read) {
		return ZipSkip
	}
	return ZipSend
}

// DownloadKind is what a public request sends.
type DownloadKind int

// The kinds of public request that send content.
const (
	WholeFile DownloadKind = iota // GET /public/{token}/download
	Zip                           // GET /public/{token}/zip
	Preview                       // GET /public/{token}/content
	Thumbnail                     // GET /public/{token}/thumbnail
)

// DownloadRequest is a request that sends content.
type DownloadRequest struct {
	Kind DownloadKind
	// Ticket: the visitor holds a valid download ticket of this link and
	// this file (a cookie given by the first request that counted, valid
	// TicketLife).
	Ticket bool
}

// TicketLife is how long a download ticket lets the same visitor fetch the
// same file again (a preview, ranges, a resumed download) without counting.
const TicketLife = 6 * time.Hour

// CountsDownload reports whether req counts as one download of link. A zip
// of a share link always counts. A file's download or preview counts
// unless the visitor holds the ticket of that file: whatever its Range,
// If-Range or conditional headers, a request without a ticket counts, so
// no form of request fetches a file for free; the ticket it gives then
// covers the preview, the ranges and the resumes of the same visitor for
// TicketLife (owner's decision, 2026-11-23). A thumbnail never counts.
func CountsDownload(link Link, req DownloadRequest) bool {
	if link.Kind != Share {
		return false
	}
	switch req.Kind {
	case Zip:
		return true
	case WholeFile, Preview:
		return !req.Ticket
	}
	return false
}

// TicketServes reports whether a link in state lets a visitor who holds a
// download ticket fetch the file again: an active link, or one whose
// limit of downloads was reached since (the ticket's download already
// counted); never a link disabled, expired, broken, or whose item is in
// the trash or deleted.
func TicketServes(state State) bool {
	return state == Active || state == Exhausted
}

// ItemShown reports whether a link's item is shown to someone who lists
// links (its creator, or an administrator): only while the item is live
// and the viewer may see it now (viewerSees: their own access to it, read
// at this request). Anything else shows no item: a former member does not
// follow the name, size and place of what they no longer see.
func ItemShown(item ItemState, viewerSees bool) bool {
	return item.Exists && !item.Trashed && viewerSees
}

// MayDrop decides whether a drop link that received files already may take
// one more of size bytes: ErrUnavailable past maxFiles, ErrTooLarge past
// maxFileBytes.
func MayDrop(link Link, received int64, size int64) error {
	switch {
	case link.Kind != Drop, link.MaxFiles > 0 && received >= link.MaxFiles:
		return ErrUnavailable
	case link.MaxFileBytes > 0 && size > link.MaxFileBytes:
		return ErrTooLarge
	}
	return nil
}

// MayDropNew decides whether a drop link may start one more upload of size
// bytes: the files received and the unfinished uploads that hold a place
// under the link (reserved) count together against maxFiles, so that
// creations at the same moment cannot pass it. The caller reserves the new
// upload's place in the same step as this check.
func MayDropNew(link Link, received, reserved int64, size int64) error {
	return MayDrop(link, received+reserved, size)
}

// MayResume reports whether an upload made under the link uploadLink (0:
// made by a signed-in person through /upload) may be continued, read or
// cancelled by a request that comes through the link requestLink (0:
// /upload, where the upload's creator is checked apart): only through the
// very link it was made under, never through another link, and never
// across /upload and a link.
func MayResume(uploadLink, requestLink int64) bool {
	return uploadLink == requestLink
}

// MaxUploaderName is the most characters (code points) kept of what a
// visitor of a drop link typed in "Your name".
const MaxUploaderName = 80

// UploaderName cleans what a visitor typed in "Your name": invalid UTF-8,
// control characters and invisible format characters removed (the zero
// width joiner and non-joiner kept, as some scripts need them), spaces
// trimmed, at most MaxUploaderName characters; "" when nothing is left.
func UploaderName(s string) string {
	var b strings.Builder
	for _, r := range strings.ToValidUTF8(s, "") {
		if unicode.IsControl(r) || (unicode.Is(unicode.Cf, r) && r != '\u200c' && r != '\u200d') {
			continue
		}
		b.WriteRune(r)
	}
	out := strings.TrimSpace(b.String())
	if utf8.RuneCountInString(out) > MaxUploaderName {
		out = strings.TrimSpace(string([]rune(out)[:MaxUploaderName]))
	}
	return out
}

// Opt is an optional field of a request: Set when the field is present,
// Value nil when it is null.
type Opt[T any] struct {
	Set   bool
	Value *T
}

// Options are the fields of a creation or a change of a link.
type Options struct {
	ExpiresAt    Opt[time.Time]
	Password     Opt[string]
	MaxDownloads Opt[int64]
	MaxFiles     Opt[int64]
	MaxFileBytes Opt[int64]
}

// The limits of the options.
const (
	// DefaultExpiry is the expiration of a link created without expiresAt.
	DefaultExpiry = 7 * 24 * time.Hour
	// MaxExpiryYears is how far away an expiration may be, counted on the
	// calendar (now.AddDate): ten years, whatever the leap days in between.
	MaxExpiryYears = 10
	// MaxCount bounds maxDownloads and maxFiles.
	MaxCount = 1_000_000
	// MaxFileBytes bounds maxFileBytes (1 TiB).
	MaxFileBytes = 1 << 40
)

// ValidateOptions checks the fields of a creation or a change of a link of
// kind at now, a password with the links' rule (auth.CheckPassword); it
// returns the field errors (empty when all are valid).
func ValidateOptions(kind Kind, o Options, rule auth.PasswordRule, now time.Time) map[string]string {
	fields := map[string]string{}
	if v := o.ExpiresAt.Value; o.ExpiresAt.Set && v != nil {
		switch {
		case !v.After(now):
			fields["expiresAt"] = "invalid"
		case v.After(now.AddDate(MaxExpiryYears, 0, 0)):
			fields["expiresAt"] = "too_long"
		}
	}
	if v := o.Password.Value; o.Password.Set && v != nil {
		if code := auth.CheckPassword(rule, *v); code != "" {
			fields["password"] = code
		}
	}
	count := func(name string, f Opt[int64], kindOK bool, most int64) {
		if !f.Set || f.Value == nil {
			return
		}
		if !kindOK || *f.Value < 1 || *f.Value > most {
			fields[name] = "invalid"
		}
	}
	count("maxDownloads", o.MaxDownloads, kind == Share, MaxCount)
	count("maxFiles", o.MaxFiles, kind == Drop, MaxCount)
	count("maxFileBytes", o.MaxFileBytes, kind == Drop, MaxFileBytes)
	return fields
}
