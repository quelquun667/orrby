package devices

import (
	"net/http"
	"testing"
	"time"
)

// gone waits until device is offline, at most 5 s: its socket leaves the
// hub when its read loop ends.
func gone(hb *hub, device string) bool {
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if !hb.online(device) {
			return true
		}
	}
	return false
}

// A socket is checked again at every ping: its session ended, or its
// account deleted, closes it; a live one stays open.
func TestSocketClosedWhenSessionEnds(t *testing.T) {
	e := newEnv(t)
	laptop := e.register("Laptop")
	phone := e.register("Phone")
	wl, code := e.dial(laptop.ID, e.origin())
	if code != http.StatusSwitchingProtocols {
		t.Fatalf("dial: %d", code)
	}
	wl.until("hello")
	wp, _ := e.dial(phone.ID, e.origin())
	wp.until("hello")
	e.a.mu.Lock()
	hb := e.a.hub
	e.a.mu.Unlock()

	checkSessions(t.Context(), e.h, hb)
	if !hb.online(laptop.ID) || !hb.online(phone.ID) {
		t.Fatal("a socket of a live session was closed")
	}

	e.h.EndSession("session-1")
	checkSessions(t.Context(), e.h, hb)
	for _, w := range []*wsClient{wl, wp} {
		for m := w.next(); m != nil; m = w.next() {
			// presence messages may come first; the socket then ends.
		}
	}
	if !gone(hb, laptop.ID) || !gone(hb, phone.ID) {
		t.Error("a socket of an ended session is still online")
	}
}

// The account of the socket deleted: closed too.
func TestSocketClosedWhenAccountDeleted(t *testing.T) {
	e := newEnv(t)
	laptop := e.register("Laptop")
	w, _ := e.dial(laptop.ID, e.origin())
	w.until("hello")
	e.a.mu.Lock()
	hb := e.a.hub
	e.a.mu.Unlock()
	e.h.RemoveAccount(alex)
	checkSessions(t.Context(), e.h, hb)
	for m := w.next(); m != nil; m = w.next() {
	}
	if !gone(hb, laptop.ID) {
		t.Error("the socket of a deleted account is still online")
	}
}

// The ping loop that Start sets up checks the sessions: its next run
// closes the socket of an ended session and keeps a live one open (counter
// verification of #252, 2026-11-23: only checkSessions itself was tested).
func TestPingLoopClosesEndedSessions(t *testing.T) {
	e := newEnv(t)
	laptop := e.register("Laptop")
	w, code := e.dial(laptop.ID, e.origin())
	if code != http.StatusSwitchingProtocols {
		t.Fatalf("dial: %d", code)
	}
	w.until("hello")
	e.a.mu.Lock()
	hb := e.a.hub
	e.a.mu.Unlock()

	if !e.h.Tick("devices.ping") {
		t.Fatal("Start set up no devices.ping loop")
	}
	if !hb.online(laptop.ID) {
		t.Fatal("the ping loop closed the socket of a live session")
	}

	e.h.EndSession("session-1")
	e.h.Tick("devices.ping")
	for m := w.next(); m != nil; m = w.next() {
	}
	if !gone(hb, laptop.ID) {
		t.Error("the ping loop left the socket of an ended session online")
	}
}
