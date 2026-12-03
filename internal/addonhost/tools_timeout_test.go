package addonhost

import (
	"errors"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/tools"
)

// The Tools service answers a job over its deadline with 504 "timeout": ffmpeg
// is the one that ran over, on this file, so it is a counted try of that
// video and never "the service is unavailable" (which holds the whole queue
// on the same job without counting anything). A 504 that is not Tools' own
// answer (a proxy, no stable code) is still an unavailable service.
func TestAFFmpegTimeoutIsACountedTryOfTheVideo(t *testing.T) {
	got := toolsError("n", &tools.Error{Status: 504, Code: "timeout"})
	if errors.Is(got, addon.ErrToolsUnavailable) || errors.Is(got, addon.ErrUnreadable) || errors.Is(got, addon.ErrNotFound) {
		t.Errorf("a 504 timeout of ffmpeg = %v, want a plain error (counted)", got)
	}
	if got := toolsError("n", &tools.Error{Status: 504, Code: "http_504"}); !errors.Is(got, addon.ErrToolsUnavailable) {
		t.Errorf("a 504 of a proxy = %v, want the service unavailable", got)
	}
}

// The Tools container answers 401 when it refuses Orrby's shared secret
// (no_secret: the volume is not mounted; unauthorized: a stale or missing
// secret). Nothing ran, so the video is not at fault: the service is
// unavailable and no try of the video is spent, or an installation updated
// without the new Compose file would mark every video as failed.
func TestARefusedSecretIsAnUnavailableService(t *testing.T) {
	for _, code := range []string{"no_secret", "unauthorized"} {
		got := toolsError("n", &tools.Error{Status: 401, Code: code})
		if !errors.Is(got, addon.ErrToolsUnavailable) {
			t.Errorf("a 401 %q = %v, want the service unavailable", code, got)
		}
	}
}
