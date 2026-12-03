package sharing

import "testing"

func TestDropHeaderAllowed(t *testing.T) {
	for _, h := range []string{"Tus-Resumable", "tus-version", "Tus-Extension", "Tus-Max-Size", "Upload-Offset",
		"Upload-Length", "Upload-Expires", "Location", "Cache-Control", "Retry-After", "Content-Type", "Content-Length",
		"Orrby-Upload-Complete", "X-Content-Type-Options", "X-Frame-Options", "Referrer-Policy",
		"X-DNS-Prefetch-Control", "Content-Security-Policy", "X-Robots-Tag"} {
		if !DropHeaderAllowed(h) {
			t.Errorf("%s is refused", h)
		}
	}
	// What tusd adds now or later, and what is the server's own.
	for _, h := range []string{"Upload-Metadata", "upload-metadata", "Upload-Concat", "Upload-Defer-Length",
		"Tus-Checksum-Algorithm", "Orrby-Node-Id", "Upload-Future-Header", "X-Orrby-Space", "Set-Cookie", ""} {
		if DropHeaderAllowed(h) {
			t.Errorf("%s is let through", h)
		}
	}
}

func TestShownQuotaRoom(t *testing.T) {
	const mib = 1 << 20
	for _, c := range []struct{ room, want int64 }{
		{-5, 0}, {0, 0}, {1, 0}, {63*mib + 1000, 0}, {64 * mib, 64 * mib}, {64*mib + 1, 64 * mib},
		{200*mib + 663, 192 * mib}, {200*mib + 658, 192 * mib}, {1 << 40, 1 << 40},
	} {
		if got := ShownQuotaRoom(c.room, QuotaStep); got != c.want {
			t.Errorf("ShownQuotaRoom(%d) = %d, want %d", c.room, got, c.want)
		}
	}
	if got := ShownQuotaRoom(663, 1); got != 663 {
		t.Errorf("a step of 1 rounds: %d", got)
	}
	if got := ShownQuotaRoom(-7, 1); got != 0 {
		t.Errorf("negative room with a step of 1: %d", got)
	}
}

func TestRefundsCreation(t *testing.T) {
	for status, want := range map[int]bool{
		400: true, 422: true, // malformed: a missing or deferred length, a name, the metadata
		201: false, 403: false, 404: false, 409: false, 413: false, 429: false, 500: false, 503: false,
	} {
		if got := RefundsCreation(status); got != want {
			t.Errorf("RefundsCreation(%d) = %v, want %v", status, got, want)
		}
	}
}

// Only an accepted creation counts in a drop link's own limit (security
// review #329): a refused one must not close the link to the others.
func TestCountsForLink(t *testing.T) {
	for status, want := range map[int]bool{
		201: true,
		400: false, 403: false, 404: false, 409: false, 413: false, 422: false, 429: false, 500: false, 503: false,
	} {
		if got := CountsForLink(status); got != want {
			t.Errorf("CountsForLink(%d) = %v, want %v", status, got, want)
		}
	}
}
