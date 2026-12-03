package webdav

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"golang.org/x/net/webdav"
)

func TestPropfindDepth(t *testing.T) {
	for h, want := range map[string]string{"0": "0", "1": "1", "": "1", " 1 ": "1"} {
		if got, ok := propfindDepth(h); !ok || got != want {
			t.Errorf("propfindDepth(%q) = %q %v, want %q", h, got, ok, want)
		}
	}
	for _, h := range []string{"infinity", "Infinity", "2", "-1", "1,1"} {
		if _, ok := propfindDepth(h); ok {
			t.Errorf("propfindDepth(%q) accepted", h)
		}
	}
}

func TestRootRefused(t *testing.T) {
	cases := []struct {
		method, p, dst string
		want           bool
	}{
		{http.MethodPut, "/a.txt", "", true},
		{http.MethodPut, "/Space/a.txt", "", false},
		{http.MethodDelete, "/Space", "", true},
		{http.MethodDelete, "/", "", true},
		{http.MethodDelete, "/Space/x", "", false},
		{"MKCOL", "/New", "", true},
		{"MKCOL", "/Space/New", "", false},
		{"MOVE", "/Space", "/Space/x", true},
		{"MOVE", "/Space/x", "/Space", true},
		{"MOVE", "/Space/x", "/Space/y", false},
		{"COPY", "/Space", "/Other/copy", false},
		{"COPY", "/Space/x", "/Other", true},
		{"PROPFIND", "/", "", false},
		{"LOCK", "/Space", "", false},
	}
	for _, c := range cases {
		if got := rootRefused(c.method, c.p, c.dst); got != c.want {
			t.Errorf("rootRefused(%s %s %s) = %v, want %v", c.method, c.p, c.dst, got, c.want)
		}
	}
}

func TestSameSpaceAndDestination(t *testing.T) {
	if !sameSpace("/A/x", "/A/y/z") || sameSpace("/A/x", "/B/x") || sameSpace("/", "/A") {
		t.Error("sameSpace")
	}
	for h, want := range map[string]string{
		"https://orrby.example" + Prefix + "/A/b.txt": "/A/b.txt",
		Prefix + "/A/b%20c.txt":                       "/A/b c.txt",
		Prefix + "/A/../B/x":                          "/B/x",
		Prefix:                                        "/",
	} {
		if got, ok := destination(h); !ok || got != want {
			t.Errorf("destination(%q) = %q %v, want %q", h, got, ok, want)
		}
	}
	for _, h := range []string{"", "/api/v1/nodes/x", "https://x/api/v1/addons/webdavx/a", Prefix + "/../notes/a", "%zz"} {
		if got, ok := destination(h); ok {
			t.Errorf("destination(%q) = %q, want refused", h, got)
		}
	}
}

func TestSegmentsNeverClimb(t *testing.T) {
	for p, want := range map[string]int{"/": 0, "": 0, "/A": 1, "/A/b/": 2, "/../../etc": 1, "/A/../..": 0} {
		if got := len(segments(p)); got != want {
			t.Errorf("segments(%q) has %d names, want %d", p, got, want)
		}
	}
}

func TestLockTimeout(t *testing.T) {
	for in, want := range map[time.Duration]time.Duration{
		0: maxLockTimeout, -1: maxLockTimeout, time.Minute: time.Minute, 48 * time.Hour: maxLockTimeout,
	} {
		if got := lockTimeout(in); got != want {
			t.Errorf("lockTimeout(%v) = %v, want %v", in, got, want)
		}
	}
}

func TestDAVStatus(t *testing.T) {
	cases := []struct {
		status int
		code   string
		want   int
	}{
		{http.StatusRequestEntityTooLarge, "quota_exceeded", http.StatusInsufficientStorage},
		{http.StatusInsufficientStorage, "disk_full", http.StatusInsufficientStorage},
		{http.StatusUnsupportedMediaType, "file_type_blocked", http.StatusUnsupportedMediaType},
		{http.StatusUnprocessableEntity, "validation", http.StatusForbidden},
		{http.StatusForbidden, "token_read_only", http.StatusForbidden},
		{http.StatusBadGateway, "", http.StatusBadGateway},
		{200, "", http.StatusInternalServerError},
	}
	for _, c := range cases {
		if got := davStatus(c.status, c.code); got != c.want {
			t.Errorf("davStatus(%d, %s) = %d, want %d", c.status, c.code, got, c.want)
		}
	}
}

func TestSameNameAndSpaceNames(t *testing.T) {
	if !sameName("Résumé.txt", "Résumé.txt") || sameName("a", "A") {
		t.Error("sameName")
	}
	got := spaceNames([]space{{ID: 1, Name: "Alex"}, {ID: 2, Name: "RH/Paie"}, {ID: 3, Name: "Alex"}, {ID: 4, Name: ".."}})
	want := []string{"Alex (1)", "RH-Paie", "Alex (3)", "space"}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("spaceNames[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

// Locks are bounded per person and expire.
func TestLocksBounded(t *testing.T) {
	l := newLocks()
	ls := l.of(1)
	now := time.Unix(1000, 0)
	for i := range maxLocksPerPerson {
		if _, err := ls.Create(now, webdav.LockDetails{Root: "/A/" + string(rune('a'+i%26)) + string(rune(i)), Duration: -1}); err != nil {
			t.Fatalf("lock %d: %v", i, err)
		}
	}
	if _, err := ls.Create(now, webdav.LockDetails{Root: "/A/one-more", Duration: time.Minute}); !errors.Is(err, webdav.ErrLocked) {
		t.Fatalf("lock beyond the bound: %v, want ErrLocked", err)
	}
	// Another person has their own table.
	if _, err := l.of(2).Create(now, webdav.LockDetails{Root: "/A/x", Duration: time.Minute}); err != nil {
		t.Fatal(err)
	}
	// An infinite lock lasts maxLockTimeout: after it, room again.
	if _, err := ls.Create(now.Add(maxLockTimeout+time.Second), webdav.LockDetails{Root: "/A/later", Duration: time.Minute}); err != nil {
		t.Fatalf("after expiry: %v", err)
	}
}
