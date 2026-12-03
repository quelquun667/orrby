package api

import (
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/httpfile"
)

// The version history serves old contents through internal/httpfile, which
// copies the header rules of the file routes: both must give the same
// headers, or a person's content would be served two ways.
func TestHTTPFileParity(t *testing.T) {
	names := []string{"", "a.txt", "report \"final\".pdf", "été 100%.png", "back\\slash", "日本語.svg", "tab\there", "x;y=z"}
	for _, n := range names {
		if got, want := httpfile.Attachment(n), contentDisposition(n); got != want {
			t.Errorf("Attachment(%q) = %q, want %q", n, got, want)
		}
		if got, want := httpfile.Disposition("inline", n), disposition("inline", n); got != want {
			t.Errorf("Disposition(inline, %q) = %q, want %q", n, got, want)
		}
	}
	now := time.Unix(1_800_000_000, 0)
	for _, size := range []int64{0, 1, minDownloadRate, 1 << 30, 1 << 62} {
		if got, want := httpfile.Deadline(now, size), downloadDeadline(now, size); !got.Equal(want) {
			t.Errorf("Deadline(%d) = %v, want %v", size, got, want)
		}
	}
	if httpfile.MinRate != minDownloadRate || httpfile.ContentCSP != contentCSP {
		t.Error("rate or CSP differ")
	}
	if d := httpfile.Download("a"); d.CSP != "sandbox" || d.ContentType != "application/octet-stream" {
		t.Errorf("Download = %+v", d)
	}
}
