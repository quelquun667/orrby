package convert

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/quelquun667/orrby/internal/addons/convert/actions"
)

func TestOffers(t *testing.T) {
	ok := Subject{Tools: true, CanRead: true, CanWrite: true, MIME: "image/png", Size: 1 << 20}
	ids := func(s Subject) []string {
		var out []string
		for _, o := range Offers(s) {
			out = append(out, o.ID+map[bool]string{true: "+size"}[o.NeedsSize])
		}
		return out
	}
	if got := ids(ok); !slices.Equal(got, []string{"image.jpg", "image.png+size", "image.webp"}) {
		t.Fatalf("png offers %v", got)
	}
	for name, s := range map[string]Subject{
		"no tools":     {CanRead: true, CanWrite: true, MIME: "image/png"},
		"no read":      {Tools: true, CanWrite: true, MIME: "image/png"},
		"no write":     {Tools: true, CanRead: true, MIME: "image/png"},
		"folder":       {Tools: true, CanRead: true, CanWrite: true, IsDir: true},
		"text":         {Tools: true, CanRead: true, CanWrite: true, MIME: "text/plain"},
		"huge picture": {Tools: true, CanRead: true, CanWrite: true, MIME: "image/png", Size: 300 << 20},
	} {
		if got := Offers(s); len(got) != 0 {
			t.Errorf("%s: offers %v, want none", name, got)
		}
	}
	if got := Offers(Subject{}); got == nil {
		t.Error("Offers must answer an empty list, not null")
	}
}

func TestDecide(t *testing.T) {
	ok := Subject{Tools: true, CanRead: true, CanWrite: true, MIME: "video/quicktime", Size: 10 << 20}
	cases := []struct {
		name string
		s    Subject
		id   string
		o    actions.Options
		want string
	}{
		{"ok", ok, "video.mp4", actions.Options{}, ""},
		{"unknown action", ok, "video.exe", actions.Options{}, CodeBadOption},
		{"tools first", Subject{CanRead: true, MIME: "video/mp4"}, "video.mp4", actions.Options{}, CodeToolsMissing},
		{"no write", Subject{Tools: true, CanRead: true, MIME: "video/mp4"}, "video.mp4", actions.Options{}, CodeForbidden},
		{"no read", Subject{Tools: true, CanWrite: true, MIME: "video/mp4"}, "video.mp4", actions.Options{}, CodeForbidden},
		{"sound to picture", Subject{Tools: true, CanRead: true, CanWrite: true, MIME: "audio/flac"}, "image.jpg", actions.Options{}, CodeUnsupported},
		{"folder", Subject{Tools: true, CanRead: true, CanWrite: true, IsDir: true}, "image.jpg", actions.Options{}, CodeUnsupported},
		{"too large", Subject{Tools: true, CanRead: true, CanWrite: true, MIME: "video/mp4", Size: 9 << 30}, "video.mp4", actions.Options{}, CodeTooLarge},
		{"size on a video", ok, "video.mp4", actions.Options{MaxSide: 800}, CodeBadOption},
		{"jpg to jpg needs a size", Subject{Tools: true, CanRead: true, CanWrite: true, MIME: "image/jpeg"}, "image.jpg", actions.Options{}, CodeBadOption},
		{"jpg to jpg smaller", Subject{Tools: true, CanRead: true, CanWrite: true, MIME: "image/jpeg"}, "image.jpg", actions.Options{MaxSide: 1600}, ""},
	}
	for _, c := range cases {
		if got := Decide(c.s, c.id, c.o); got != c.want {
			t.Errorf("%s: Decide = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestSelectionNamesAndQuota(t *testing.T) {
	if !SameFamily([]string{"image/png", "image/jpeg"}) || SameFamily([]string{"image/png", "audio/flac"}) ||
		SameFamily(nil) || SameFamily([]string{"text/plain"}) {
		t.Error("SameFamily is wrong")
	}
	webp, _ := actions.Lookup("image.webp")
	for in, want := range map[string]string{"Beach.png": "Beach.webp", "a.b.tiff": "a.b.webp", ".hidden": ".hidden.webp", "noext": "noext.webp"} {
		if got := OutputName(in, webp); got != want {
			t.Errorf("OutputName(%q) = %q, want %q", in, got, want)
		}
	}
	// A name of 255 bytes stays at most 255 once its extension is longer,
	// without a character cut in two.
	for _, base := range []string{strings.Repeat("a", 251), strings.Repeat("é", 125) + "a", "a" + strings.Repeat("é", 125)} {
		in := base + ".jpg"
		got := OutputName(in, webp)
		if len(got) > 255 || !utf8.ValidString(got) || !strings.HasSuffix(got, ".webp") || !strings.HasPrefix(in, strings.TrimSuffix(got, ".webp")) {
			t.Errorf("OutputName of %d bytes = %q (%d bytes)", len(in), got, len(got))
		}
	}
	mp3, _ := actions.Lookup("audio.mp3")
	if Estimate(mp3, 100) != 20 || Estimate(webp, 100) != 50 || Estimate(webp, 0) != 1 {
		t.Error("Estimate is wrong")
	}
	if !QuotaAllows(0, false, 10) || QuotaAllows(9, true, 10) || !QuotaAllows(10, true, 10) || QuotaAllows(0, true, 1) {
		t.Error("QuotaAllows is wrong")
	}
}
