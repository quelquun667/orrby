package calobj

import (
	"strconv"
	"strings"
	"time"
)

// ETag is the strong ETag of a resource, with its quotes:
// "<gen>.<epoch>.<revision>". gen is the server's sync generation (drawn
// again by each restore), epoch the collection's (drawn again when the
// addon's data is erased), revision the resource's: a restore or an erase
// makes every client read everything again.
func ETag(gen, epoch string, revision int64) string {
	return `"` + gen + "." + epoch + "." + strconv.FormatInt(revision, 10) + `"`
}

// tokenPrefix starts every sync token.
const tokenPrefix = "urn:orrby:sync:" //nolint:gosec // G101: a URN, not a secret

// Token is the sync token of a collection, also its CS:getctag:
// urn:orrby:sync:<kind>:<gen>.<epoch>:<seq>.
func Token(kind, gen, epoch string, seq int64) string {
	return tokenPrefix + kind + ":" + gen + "." + epoch + ":" + strconv.FormatInt(seq, 10)
}

// ParseToken reads a token Token wrote, and only that form: a collection
// key (collectionWord: "events", "reminders", "e-<id>", "t-<id>"), gen and
// epoch of 8 hexadecimal digits, a seq without sign or leading zero.
func ParseToken(tok string) (kind, gen, epoch string, seq int64, ok bool) {
	if len(tok) > 128 || !strings.HasPrefix(tok, tokenPrefix) {
		return "", "", "", 0, false
	}
	kind, rest, ok1 := strings.Cut(tok[len(tokenPrefix):], ":")
	ge, s, ok2 := strings.Cut(rest, ":")
	gen, epoch, ok3 := strings.Cut(ge, ".")
	if !ok1 || !ok2 || !ok3 || !collectionWord(kind) || !hex8(gen) || !hex8(epoch) {
		return "", "", "", 0, false
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 0 || strconv.FormatInt(n, 10) != s {
		return "", "", "", 0, false
	}
	return kind, gen, epoch, n, true
}

// collectionWord is the key of a collection in a token: a lower-case
// letter, then 0 to 31 of a-z, 0-9 and "-" (1.9.0: "e-123" next to
// "events"). The tokens of before, "events" and "reminders", stay valid.
func collectionWord(s string) bool {
	if s == "" || len(s) > 32 || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
}

func hex8(s string) bool {
	if len(s) != 8 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return true
}

// TokenValid reads a token a client sends back (sync-collection) for the
// collection kind, at generation gen and epoch, whose traces go back to
// floor and whose seq is now seq. It is valid when its kind, gen and epoch
// are these and floor <= its seq <= seq: the changes since it are the
// resources of a revision above its seq, and the traces of one above it.
// Another collection, a restore (gen), an erase (epoch), traces purged
// (floor) or a token from the future are refused: the client reads
// everything again. The empty token of a first round is the caller's.
func TokenValid(tok, kind, gen, epoch string, floor, seq int64) (int64, bool) {
	k, g, e, n, ok := ParseToken(tok)
	if !ok || k != kind || g != gen || e != epoch || n < floor || n > seq {
		return 0, false
	}
	return n, true
}

// Conditions reports whether a write may go on (RFC 9110, 13.1): current is
// the resource's ETag, "" when it does not exist; ifMatch the ETags of
// If-Match ("*" for any; nil when absent); ifNoneMatch an If-None-Match: *.
// If-Match compares strongly: a weak ETag (W/"...") never matches.
func Conditions(current string, ifMatch []string, ifNoneMatch bool) bool {
	if ifNoneMatch && current != "" {
		return false
	}
	if ifMatch == nil {
		return true
	}
	if current == "" {
		return false
	}
	for _, tag := range ifMatch {
		tag = strings.TrimSpace(tag)
		if tag == "*" || tag == current && !strings.HasPrefix(tag, "W/") {
			return true
		}
	}
	return false
}

// GonePurge decides the purge of the traces of deletions of a collection,
// at each write of its owner: count traces, the oldest gone at oldest. The
// traces gone before purgeBefore are deleted (the zero time: none), then
// all but the keep newest. The caller then raises floor to the highest seq
// deleted + 1. Nothing to do when purgeBefore is zero and keep is count.
func GonePurge(now time.Time, count int, oldest time.Time) (purgeBefore time.Time, keep int) {
	if limit := now.Add(-GoneKeep); count > 0 && !oldest.IsZero() && oldest.Before(limit) {
		purgeBefore = limit
	}
	return purgeBefore, min(max(count, 0), GoneMax)
}

// SyncRange is a time-range of calendar-query (RFC 4791, 9.9), the same as
// addon.SyncRange: a zero Start or End is open.
type SyncRange struct{ Start, End time.Time }

// The comparisons of RFC 4791, 9.9, with a range open on either side.
func (r SyncRange) startBefore(t time.Time) bool { return r.Start.IsZero() || r.Start.Before(t) }
func (r SyncRange) startAtOrBefore(t time.Time) bool {
	return r.Start.IsZero() || !r.Start.After(t)
}
func (r SyncRange) endAfter(t time.Time) bool { return r.End.IsZero() || r.End.After(t) }
func (r SyncRange) endAtOrAfter(t time.Time) bool {
	return r.End.IsZero() || !r.End.Before(t)
}

// EventMeets reports whether an event (or one occurrence of it) from start
// to end meets the range (RFC 4791, 9.9): the caller gives end as DTEND,
// DTSTART + DURATION, DTSTART + 1 day for a whole day without either, or
// start itself for a DATE-TIME without either.
//   - lasting some time: range start < end and range end > start;
//   - lasting no time: range start <= start and range end > start.
func EventMeets(start, end time.Time, r SyncRange) bool {
	if end.After(start) {
		return r.startBefore(end) && r.endAfter(start)
	}
	return r.startAtOrBefore(start) && r.endAfter(start)
}

// TodoTimes are the times of a task, nil when absent; Duration is its
// DURATION, 0 when absent.
type TodoTimes struct {
	Start, Due, Completed, Created *time.Time
	Duration                       time.Duration
}

// TodoMeets reports whether a task meets the range, by the table of RFC
// 4791, 9.9, line by line:
//
//	DTSTART DURATION DUE COMPLETED CREATED
//	Y       Y        N   *         *       (start <= DTSTART+DURATION) AND ((end > DTSTART) OR (end >= DTSTART+DURATION))
//	Y       N        Y   *         *       ((start < DUE) OR (start <= DTSTART)) AND ((end > DTSTART) OR (end >= DUE))
//	Y       N        N   *         *       (start <= DTSTART) AND (end > DTSTART)
//	N       N        Y   *         *       (start < DUE) AND (end >= DUE)
//	N       N        N   Y         Y       ((start <= CREATED) OR (start <= COMPLETED)) AND ((end >= CREATED) OR (end >= COMPLETED))
//	N       N        N   Y         N       (start <= COMPLETED) AND (end >= COMPLETED)
//	N       N        N   N         Y       (end > CREATED)
//	N       N        N   N         N       TRUE
//
// A DURATION without DTSTART, or with DUE, is read as absent.
func TodoMeets(t TodoTimes, r SyncRange) bool {
	switch {
	case t.Start != nil && t.Duration > 0 && t.Due == nil:
		end := t.Start.Add(t.Duration)
		return r.startAtOrBefore(end) && (r.endAfter(*t.Start) || r.endAtOrAfter(end))
	case t.Start != nil && t.Due != nil:
		return (r.startBefore(*t.Due) || r.startAtOrBefore(*t.Start)) && (r.endAfter(*t.Start) || r.endAtOrAfter(*t.Due))
	case t.Start != nil:
		return r.startAtOrBefore(*t.Start) && r.endAfter(*t.Start)
	case t.Due != nil:
		return r.startBefore(*t.Due) && r.endAtOrAfter(*t.Due)
	case t.Completed != nil && t.Created != nil:
		return (r.startAtOrBefore(*t.Created) || r.startAtOrBefore(*t.Completed)) &&
			(r.endAtOrAfter(*t.Created) || r.endAtOrAfter(*t.Completed))
	case t.Completed != nil:
		return r.startAtOrBefore(*t.Completed) && r.endAtOrAfter(*t.Completed)
	case t.Created != nil:
		return r.endAfter(*t.Created)
	}
	return true
}

// GeneratorVersion is the version of the texts Orrby generates for an
// event or a reminder written in the web app. An ETag does not see the
// generator: when its text changes, raise this number, and every server
// draws a new sync generation at its next start (the setting
// sync.generator), so devices read the new texts. The tests
// TestGeneratedTextIsFrozen of the Calendar and the Reminders hold the
// text of each version.
const GeneratorVersion = 1
