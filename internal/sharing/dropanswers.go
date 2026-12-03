package sharing

import "net/textproto"

// What a drop link's visitor is told (owner's decision, 2026-11-23). The
// visitor is anonymous and sees nothing of the folder, so the answers of
// the link's tus route are cut to what a tus client needs, the room the
// quota shows is coarse, and a refusal that is not about the visitor's
// request does not use up the link's budget of creations.

// dropHeaders are the response headers a drop link's tus route lets
// through, as canonical names: the tus protocol's, the location and
// progress of an upload, how the answer is read, and the security headers
// every response of the server carries (securityHeaders, linkHeaders).
// Anything else is dropped, so a header that a later version of tusd adds,
// Upload-Metadata first of all (it holds the folder's, the space's and the
// creator's ids), never reaches a visitor.
var dropHeaders = map[string]bool{
	"Tus-Resumable":           true,
	"Tus-Version":             true,
	"Tus-Extension":           true,
	"Tus-Max-Size":            true,
	"Upload-Offset":           true,
	"Upload-Length":           true,
	"Upload-Expires":          true,
	"Location":                true,
	"Cache-Control":           true,
	"Retry-After":             true,
	"Content-Type":            true,
	"Content-Length":          true,
	"Orrby-Upload-Complete":   true,
	"X-Content-Type-Options":  true,
	"X-Frame-Options":         true,
	"Referrer-Policy":         true,
	"X-Dns-Prefetch-Control":  true,
	"Content-Security-Policy": true,
	"X-Robots-Tag":            true,
}

// DropHeaderAllowed reports whether a response header may reach a drop
// link's visitor (case does not matter).
func DropHeaderAllowed(name string) bool {
	return dropHeaders[textproto.CanonicalMIMEHeaderKey(name)]
}

// QuotaStep is the grain of the quota room a drop link's visitor learns
// through its refusals (64 MiB).
const QuotaStep = 64 << 20

// ShownQuotaRoom is the room left in a quota as a drop link's upload is
// compared with it: rounded down to step (QuotaStep), so that a refusal
// tells nothing of what the owner or another visitor just stored, to the
// byte. A room under a step, or negative, is no room. A step of 1 or less
// does not round.
func ShownQuotaRoom(room, step int64) int64 {
	if room < 0 {
		return 0
	}
	if step <= 1 {
		return room
	}
	return room / step * step
}

// RefundsCreation reports whether the creation of an upload under a drop
// link, which answered status, gives its try back to the limiters of
// creations: only a request that is malformed (400 for the missing or
// deferred length and oversized metadata, 422 for a name or the metadata
// that is not valid) does. A refusal of room (413), of the link (404), of
// too many uploads (429) or the storage (503) keeps it, or the quota could
// be searched for free.
func RefundsCreation(status int) bool {
	return status == 400 || status == 422
}

// CountsForLink reports whether the creation of an upload under a drop
// link, which answered status, counts in the link's own limit: only an
// accepted one (201) does. A refusal costs the server nothing, and counting
// it would let one visitor close the link to the others by sending refused
// creations (security review #329); refusals stay counted per address.
func CountsForLink(status int) bool {
	return status == 201
}
