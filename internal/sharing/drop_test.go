package sharing

import (
	"errors"
	"strings"
	"testing"
)

func TestMayDropNew(t *testing.T) {
	drop := Link{Kind: Drop, MaxFiles: 2, MaxFileBytes: 100}
	cases := []struct {
		name               string
		link               Link
		received, reserved int64
		size               int64
		want               error
	}{
		{"room", drop, 0, 1, 100, nil},
		{"the reserved fill the limit", drop, 0, 2, 1, ErrUnavailable},
		{"received and reserved fill it", drop, 1, 1, 1, ErrUnavailable},
		{"the received fill it", drop, 2, 0, 1, ErrUnavailable},
		{"one byte too many", drop, 0, 0, 101, ErrTooLarge},
		{"exactly the limit of bytes", drop, 1, 0, 100, nil},
		{"no limits", Link{Kind: Drop}, 1 << 20, 1 << 20, 1 << 40, nil},
		{"a share link takes nothing", Link{Kind: Share}, 0, 0, 1, ErrUnavailable},
	}
	for _, c := range cases {
		if got := MayDropNew(c.link, c.received, c.reserved, c.size); !errors.Is(got, c.want) {
			t.Errorf("%s: MayDropNew = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestMayResume(t *testing.T) {
	cases := []struct {
		upload, request int64
		want            bool
	}{
		{7, 7, true},  // the same link
		{0, 0, true},  // /upload, its creator checked apart
		{7, 8, false}, // another link
		{7, 0, false}, // a link's upload through /upload
		{0, 7, false}, // an upload of /upload through a link
	}
	for _, c := range cases {
		if got := MayResume(c.upload, c.request); got != c.want {
			t.Errorf("MayResume(%d, %d) = %v, want %v", c.upload, c.request, got, c.want)
		}
	}
}

func TestUploaderName(t *testing.T) {
	cases := map[string]string{
		"  Alex  ":                     "Alex",
		"Al\x00ex\n\t":                 "Alex",
		"\u202eAlex\u200b\ufeff":       "Alex",
		"\u0915\u094d\u200d\u0937":     "\u0915\u094d\u200d\u0937",
		"Al\xffex":                     "Alex",
		"\x01 \x02":                    "",
		"":                             "",
		strings.Repeat("é", 100):       strings.Repeat("é", MaxUploaderName),
		strings.Repeat("a", 79) + " b": strings.Repeat("a", 79),
	}
	for in, want := range cases {
		if got := UploaderName(in); got != want {
			t.Errorf("UploaderName(%q) = %q, want %q", in, got, want)
		}
	}
}
