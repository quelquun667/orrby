package addonhost

import (
	"context"
	"errors"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/api"
	"github.com/quelquun667/orrby/internal/tools"
)

// mediaFakeCore is a core with the media methods: every job reads the
// content version "v7", and the thumbnails stored are recorded.
type mediaFakeCore struct {
	fakeCore
	stored []api.AddonThumbnail
	putErr error
}

func (*mediaFakeCore) ToolsAvailable(context.Context) bool { return true }

func (*mediaFakeCore) ProbeMedia(context.Context, string) (tools.Probe, string, error) {
	return tools.Probe{Format: "mov,mp4", Streams: []tools.Stream{{Type: "video", Width: 640, Height: 360}}}, "v7", nil
}

func (*mediaFakeCore) MediaPoster(context.Context, string, tools.PosterOptions) ([]byte, string, error) {
	return []byte("JPEG"), "v7", nil
}

func (c *mediaFakeCore) PutAddonThumbnails(_ context.Context, _, _ string, thumbs []api.AddonThumbnail) error {
	if c.putErr != nil {
		return c.putErr
	}
	c.stored = append(c.stored, thumbs...)
	return nil
}

// The core's refusals of PutThumbnails reach the addon as its sentinels.
func TestHostSortsThePutThumbnailsRefusals(t *testing.T) {
	core := &mediaFakeCore{}
	_, h := startedHost(t, testDB(t), core)
	thumbs := []addon.Thumbnail{{Size: 256, MIME: "image/jpeg", Data: []byte("JPEG")}}
	for in, want := range map[error]error{api.ErrNoFile: addon.ErrNotFound, api.ErrHasOwnThumbnails: addon.ErrHasThumbnails} {
		core.putErr = in
		if err := h.PutThumbnails(t.Context(), "clip", thumbs); !errors.Is(err, want) {
			t.Errorf("core refusal %v: PutThumbnails() = %v, want %v", in, err, want)
		}
	}
}

// The version a Tools job read reaches the addon (Media.Version and the
// poster's), and the version an addon hands with its thumbnails reaches the
// core, which compares it with the file's content.
func TestHostHandsTheVersionAJobRead(t *testing.T) {
	core := &mediaFakeCore{}
	_, h := startedHost(t, testDB(t), core)
	ctx := t.Context()
	m, err := h.Tools().Probe(ctx, "clip")
	if err != nil || m.Version != "v7" || m.Width != 640 {
		t.Fatalf("Probe() = %+v, %v; want version v7", m, err)
	}
	if _, v, err := h.Tools().Poster(ctx, "clip", 1, 256); err != nil || v != "v7" {
		t.Fatalf("Poster() version = %q, %v; want v7", v, err)
	}
	err = h.PutThumbnails(ctx, "clip", []addon.Thumbnail{{Size: 256, MIME: "image/jpeg", Data: []byte("JPEG"), Version: "v7"}})
	if err != nil || len(core.stored) != 1 || core.stored[0].Version != "v7" {
		t.Fatalf("PutThumbnails() = %v, stored %+v; want the version handed on", err, core.stored)
	}
}
