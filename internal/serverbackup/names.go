package serverbackup

import (
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// CheckPassphrase returns ErrPassphraseTooShort for a passphrase shorter
// than MinPassphrase characters, nil otherwise. Characters are counted as
// for the personal archive: spaces at both ends trimmed, normalized (NFC),
// so that a letter and its separate accent count once; one made only of
// spaces or invisible characters is too short whatever its length. Pure.
func CheckPassphrase(passphrase string) error {
	visible := false
	for _, c := range passphrase {
		if !unicode.IsSpace(c) && !unicode.In(c, unicode.Zs, unicode.Cf) {
			visible = true
			break
		}
	}
	if !visible || utf8.RuneCountInString(norm.NFC.String(strings.TrimSpace(passphrase))) < MinPassphrase {
		return ErrPassphraseTooShort
	}
	return nil
}

// nameStamp is the UTC time in a backup's name.
const nameStamp = "20060102T150405Z"

var namePattern = regexp.MustCompile(`^orrby-backup-(\d{8}T\d{6}Z)` + regexp.QuoteMeta(Ext) + `$`)

// FileName is the name of a backup taken at t:
// orrby-backup-YYYYMMDDTHHMMSSZ.orrby (UTC). Pure.
func FileName(t time.Time) string {
	return "orrby-backup-" + t.UTC().Format(nameStamp) + Ext
}

// ParseName returns the time in a name FileName made, and false for any other
// name. Pure.
func ParseName(name string) (time.Time, bool) {
	m := namePattern.FindStringSubmatch(name)
	if m == nil {
		return time.Time{}, false
	}
	t, err := time.Parse(nameStamp, m[1])
	if err != nil || FileName(t) != name {
		return time.Time{}, false
	}
	return t, true
}

// ToRemove returns, among names, the backups (ParseName) to remove so that
// the keep newest remain, never protect and never a name ParseName refuses.
// A keep below 1 counts as 1. Pure.
func ToRemove(names []string, keep int, protect string) []string {
	keep = max(keep, 1)
	type backup struct {
		name string
		at   time.Time
	}
	seen := map[string]bool{}
	var backups []backup
	for _, n := range names {
		at, ok := ParseName(n)
		if !ok || seen[n] {
			continue
		}
		seen[n] = true
		backups = append(backups, backup{n, at})
	}
	sort.Slice(backups, func(i, j int) bool { return backups[i].at.After(backups[j].at) })
	// The protected one takes one of the keep places: after a clock that
	// went back, a new backup that sorts before the others still leaves
	// keep backups, not keep+1.
	places := keep
	if seen[protect] {
		places--
	}
	var out []string
	for _, b := range backups {
		if b.name == protect {
			continue
		}
		if places > 0 {
			places--
			continue
		}
		out = append(out, b.name)
	}
	return out
}
