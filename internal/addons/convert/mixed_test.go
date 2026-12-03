package convert

import "testing"

func TestMixed(t *testing.T) {
	for _, c := range []struct {
		mimes []string
		want  bool
	}{
		{nil, false},
		{[]string{"image/png"}, false},
		{[]string{"text/plain"}, false},
		{[]string{"text/plain", "application/pdf"}, false},
		{[]string{"image/png", "image/jpeg", "image/webp"}, false},
		{[]string{"image/png", "video/mp4"}, true},
		{[]string{"image/png", "text/plain"}, true},
		{[]string{"text/plain", "audio/flac"}, true},
		{[]string{"audio/flac", "audio/flac", "video/mp4"}, true},
	} {
		if got := Mixed(c.mimes); got != c.want {
			t.Errorf("Mixed(%v) = %v, want %v", c.mimes, got, c.want)
		}
	}
}
