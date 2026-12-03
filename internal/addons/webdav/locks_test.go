package webdav

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/webdav"

	"github.com/quelquun667/orrby/internal/addon"
)

func lockAt(i int) webdav.LockDetails {
	return webdav.LockDetails{Root: fmt.Sprintf("/f%d", i), Duration: time.Minute, ZeroDepth: true}
}

// A person holds at most maxLocksPerPerson locks, and the whole server
// maxLocksTotal; a lock released or ended makes room (A-M1, #279).
func TestLocksBounds(t *testing.T) {
	l := newLocks()
	now := time.Now()
	people := maxLocksTotal / maxLocksPerPerson
	var first string
	for u := 1; u <= people; u++ {
		ls := l.of(addon.UserID(u))
		for i := range maxLocksPerPerson {
			tok, err := ls.Create(now, lockAt(i))
			if err != nil {
				t.Fatalf("person %d, lock %d: %v", u, i, err)
			}
			if u == 1 && i == 0 {
				first = tok
			}
		}
	}
	if _, err := l.of(1).Create(now, lockAt(maxLocksPerPerson)); !errors.Is(err, webdav.ErrLocked) {
		t.Errorf("over a person's bound: %v, want ErrLocked", err)
	}
	newcomer := l.of(addon.UserID(people + 1))
	if _, err := newcomer.Create(now, lockAt(0)); !errors.Is(err, webdav.ErrLocked) {
		t.Fatalf("over the server's bound: %v, want ErrLocked", err)
	}
	if err := l.of(1).Unlock(now, first); err != nil {
		t.Fatal(err)
	}
	if _, err := newcomer.Create(now, lockAt(0)); err != nil {
		t.Errorf("after an unlock: %v", err)
	}
	if _, err := newcomer.Create(now, lockAt(1)); !errors.Is(err, webdav.ErrLocked) {
		t.Errorf("full again: %v, want ErrLocked", err)
	}
	if _, err := newcomer.Create(now.Add(2*time.Minute), lockAt(1)); err != nil {
		t.Errorf("once the locks ended: %v", err)
	}
}

// A lock keeps an owner of at most maxLockOwner bytes, none beyond (A-M1,
// #279).
func TestLockOwnerBound(t *testing.T) {
	ls := newLocks().of(1)
	now := time.Now()
	short := "<D:href>alex</D:href>"
	long := "<D:href>" + strings.Repeat("a", 60<<10) + "</D:href>"
	for root, c := range map[string]struct{ sent, kept string }{
		"/short": {short, short},
		"/long":  {long, ""},
	} {
		tok, err := ls.Create(now, webdav.LockDetails{Root: root, Duration: time.Minute, OwnerXML: c.sent})
		if err != nil {
			t.Fatal(err)
		}
		d, err := ls.Refresh(now, tok, time.Minute)
		if err != nil || d.OwnerXML != c.kept {
			t.Errorf("%s: owner of %d bytes kept, %v; want %d", root, len(d.OwnerXML), err, len(c.kept))
		}
	}
	if lockOwner(strings.Repeat("a", maxLockOwner)) == "" || lockOwner(strings.Repeat("a", maxLockOwner+1)) != "" {
		t.Error("lockOwner's bound")
	}
}
