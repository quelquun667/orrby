package api

import (
	"testing"

	"github.com/quelquun667/orrby/internal/tools"
)

// ProbeMedia and MediaPoster return the version of the content their job
// read: the one PutAddonThumbnails accepts while the file has not changed.
func TestMediaProbeAndPosterJobsReturnTheVersionTheyRead(t *testing.T) {
	te := newToolsEnv(t)
	n, err := te.srv.q.GetNode(t.Context(), "clip")
	if err != nil {
		t.Fatal(err)
	}
	want := contentVersion(toolVersion(n))
	if _, v, err := te.srv.ProbeMedia(t.Context(), "clip"); err != nil || v != want {
		t.Errorf("ProbeMedia() version = %q, %v; want %q", v, err, want)
	}
	if _, v, err := te.srv.MediaPoster(t.Context(), "clip", tools.PosterOptions{}); err != nil || v != want {
		t.Errorf("MediaPoster() version = %q, %v; want %q", v, err, want)
	}
	if contentVersion(toolVersion(n)+"x") == want {
		t.Error("two contents have the same version")
	}
}
