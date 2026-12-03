package devices

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
)

// t0 is the fake clock of the rules: a send created then expires at
// t0 + 24 h exactly.
var t0 = time.Date(2026, 11, 22, 9, 0, 0, 0, time.UTC)

func TestMaySendMyDevicesOnly(t *testing.T) {
	t.Parallel()
	phone := Device{ID: "phone", Owner: 1}
	laptop := Device{ID: "laptop", Owner: 1}
	camille := Device{ID: "camille", Owner: 2}
	for _, c := range []struct {
		name     string
		caller   addon.UserID
		from, to Device
		want     error
	}{
		{"two of mine", 1, phone, laptop, nil},
		{"to another's device", 1, phone, camille, ErrNotYours},
		{"from another's device", 1, camille, laptop, ErrNotYours},
		{"both another's, asked by me", 1, camille, Device{ID: "c2", Owner: 2}, ErrNotYours},
		{"to a forgotten device", 1, phone, Device{}, ErrNotYours},
		{"from a forgotten device", 1, Device{}, laptop, ErrNotYours},
		{"no caller", 0, Device{ID: "a"}, Device{ID: "b"}, ErrNotYours},
		{"to itself", 1, phone, phone, ErrSameDevice},
	} {
		if err := MaySend(c.caller, c.from, c.to); !errors.Is(err, c.want) {
			t.Errorf("%s: MaySend = %v, want %v", c.name, err, c.want)
		}
	}
	if SendMine(1, Send{ID: "s", Owner: 2}) || !SendMine(2, Send{ID: "s", Owner: 2}) || SendMine(0, Send{ID: "s"}) {
		t.Error("SendMine: a send is its owner's only")
	}
}

func TestExpiredWithFakeClock(t *testing.T) {
	t.Parallel()
	s := Send{ID: "s", CreatedAt: t0, State: StatePending}
	for _, c := range []struct {
		at   time.Time
		want bool
	}{
		{t0, false},
		{t0.Add(23 * time.Hour), false},
		{t0.Add(ExpireAfter - time.Nanosecond), false},
		{t0.Add(ExpireAfter), true},
		{t0.Add(48 * time.Hour), true},
	} {
		if got := Expired(s, c.at); got != c.want {
			t.Errorf("Expired at %s = %v, want %v", c.at.Sub(t0), got, c.want)
		}
	}
	if !ExpiresAt(s).Equal(t0.Add(24 * time.Hour)) {
		t.Errorf("ExpiresAt = %s", ExpiresAt(s))
	}
}

func TestNext(t *testing.T) {
	t.Parallel()
	soon := t0.Add(time.Hour)
	late := t0.Add(ExpireAfter)
	for _, c := range []struct {
		state State
		by    Role
		act   Action
		at    time.Time
		want  State
		err   error
	}{
		{StateUploading, Sender, Upload, soon, StatePending, nil},
		{StateUploading, Target, Upload, soon, StateUploading, ErrWrongEnd},
		{StatePending, Sender, Upload, soon, StatePending, ErrWrongEnd},
		{StatePending, Target, Download, soon, StateDownloaded, nil},
		{StateDownloaded, Target, Download, soon, StateDownloaded, nil},
		{StatePending, Target, Save, soon, StateSaved, nil},
		{StateDownloaded, Target, Save, soon, StateSaved, nil},
		{StatePending, Target, Decline, soon, StateDeclined, nil},
		{StatePending, Sender, Download, soon, StatePending, ErrWrongEnd},
		{StatePending, Sender, Save, soon, StatePending, ErrWrongEnd},
		{StatePending, Sender, Decline, soon, StatePending, ErrWrongEnd},
		{StateUploading, Target, Download, soon, StateUploading, ErrNotReady},
		{StateUploading, Target, Save, soon, StateUploading, ErrNotReady},
		{StateUploading, Sender, Cancel, soon, StateCancelled, nil},
		{StatePending, Sender, Cancel, soon, StateCancelled, nil},
		{StateDownloaded, Sender, Cancel, soon, StateCancelled, nil},
		{StatePending, Target, Cancel, soon, StatePending, ErrWrongEnd},
		{StatePending, Sender, Expire, soon, StatePending, ErrNotYet},
		{StatePending, Sender, Expire, late, StateExpired, nil},
		{StateUploading, Sender, Expire, late, StateExpired, nil},
		{StatePending, Target, Save, late, StateExpired, ErrGone},
		{StateDownloaded, Target, Download, late, StateExpired, ErrGone},
		{StatePending, Sender, Cancel, late, StateExpired, ErrGone},
		{StateSaved, Target, Save, soon, StateSaved, ErrGone},
		{StateDeclined, Target, Download, soon, StateDeclined, ErrGone},
		{StateCancelled, Sender, Cancel, soon, StateCancelled, ErrGone},
		{StateExpired, Sender, Expire, late, StateExpired, ErrGone},
		{StatePending, Target, Action("other"), soon, StatePending, ErrWrongEnd},
	} {
		got, err := Next(Send{ID: "s", State: c.state, CreatedAt: t0}, c.by, c.act, c.at)
		if got != c.want || !errors.Is(err, c.err) {
			t.Errorf("Next(%s, %d, %s, +%s) = %s, %v; want %s, %v", c.state, c.by, c.act, c.at.Sub(t0), got, err, c.want, c.err)
		}
	}
}

func TestLimits(t *testing.T) {
	t.Parallel()
	if MayRegister(MaxDevices-1) != nil || !errors.Is(MayRegister(MaxDevices), ErrTooManyDevices) {
		t.Error("MayRegister: 50 devices at most")
	}
	if !MayConnect(MaxConnections-1, false) || MayConnect(MaxConnections, false) || !MayConnect(MaxConnections, true) {
		t.Error("MayConnect: 20 sockets at most, a device may replace its own")
	}
}

func TestCleanName(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]bool{
		"Firefox on Windows": true, "  iPhone  ": true, "": false, "   ": false,
		strings.Repeat("é", 60): true, strings.Repeat("é", 61): false,
		"a\nb": false, "a\u200eb": false, "\xff": false,
	} {
		if _, ok := CleanName(name); ok != want {
			t.Errorf("CleanName(%q) = %v, want %v", name, ok, want)
		}
	}
	if got, _ := CleanName("  iPhone "); got != "iPhone" {
		t.Errorf("CleanName trims: %q", got)
	}
}

func TestHasPreview(t *testing.T) {
	t.Parallel()
	for m, want := range map[string]bool{"image/png": true, "IMAGE/JPEG": true, "image/webp": true, "image/gif": true,
		"image/svg+xml": false, "text/html": false, "": false} {
		if HasPreview(m) != want {
			t.Errorf("HasPreview(%q) != %v", m, want)
		}
	}
}
