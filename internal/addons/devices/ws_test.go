package devices

import (
	"bufio"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/addontest"
)

// pipeConn is a socket of owner whose peer never reads: every write to it
// blocks until its deadline.
func pipeConn(t *testing.T, h *hub, device string, owner addon.UserID) *conn {
	t.Helper()
	server, peer := net.Pipe()
	t.Cleanup(func() { _ = peer.Close() })
	c := newConn(device, owner, "", server, bufio.NewReader(server))
	t.Cleanup(c.close)
	if _, ok := h.add(c); !ok {
		t.Fatal("add")
	}
	return c
}

// Sockets whose peers do not read do not hold up the pings nor the
// messages to the others: pingAll and toOwner only queue. A socket whose
// queue fills is closed, and its queue stays bounded.
func TestSlowSocketsDoNotBlock(t *testing.T) {
	h := newHub()
	var slow []*conn
	for i := range 3 {
		slow = append(slow, pipeConn(t, h, "slow-"+string(rune('a'+i)), 1))
	}
	begin := time.Now()
	for range 3 {
		h.pingAll()
		h.toOwner(1, map[string]string{"type": "presence"})
	}
	if d := time.Since(begin); d > time.Second {
		t.Errorf("pingAll and toOwner took %v with 3 sockets that do not read, want no wait", d)
	}
	// A big message, again and again: the queue fills and the socket closes.
	big := map[string]string{"type": "presence", "devices": strings.Repeat("x", 7<<10)}
	for range 2 * queueFrames {
		h.toOwner(1, big)
	}
	if d := time.Since(begin); d > time.Second {
		t.Errorf("filling the queues took %v, want no wait", d)
	}
	for _, c := range slow {
		if !c.closed.Load() {
			t.Errorf("socket %s still open with a full queue", c.device)
		}
		c.qmu.Lock()
		q := c.queued
		c.qmu.Unlock()
		if q > maxQueued {
			t.Errorf("socket %s holds %d bytes, want at most %d", c.device, q, maxQueued)
		}
	}
	// Writes to a closed socket are refused at once.
	if slow[0].write(opPing, nil) {
		t.Error("a write to a closed socket was queued")
	}
	// A session check that closes them again, after their queue filled
	// and while pings go on, is harmless.
	host := &addontest.Host{Accounts: map[addon.UserID]addon.Account{}}
	done := make(chan struct{})
	go func() { defer close(done); h.pingAll() }()
	checkSessions(t.Context(), host, h)
	<-done
	for _, c := range slow {
		c.close()
	}
}

// A socket that reads gets its frames in order, and a last frame closes it
// once written.
func TestQueuedFramesArriveThenClose(t *testing.T) {
	server, peer := net.Pipe()
	defer func() { _ = peer.Close() }()
	c := newConn("d", 1, "", server, bufio.NewReader(server))
	c.send(map[string]string{"type": "one"})
	c.sendLast(map[string]string{"type": "replaced"})
	if c.write(opPing, nil) {
		t.Error("a frame was queued after the last one")
	}
	_ = peer.SetReadDeadline(time.Now().Add(5 * time.Second))
	br := bufio.NewReader(peer)
	for _, want := range []string{`{"type":"one"}`, `{"type":"replaced"}`} {
		var h [2]byte
		if _, err := br.Read(h[:1]); err != nil {
			t.Fatal(err)
		}
		if _, err := br.Read(h[1:]); err != nil {
			t.Fatal(err)
		}
		b := make([]byte, h[1]&0x7f)
		if _, err := io.ReadFull(br, b); err != nil {
			t.Fatal(err)
		}
		if string(b) != want {
			t.Errorf("frame %q, want %q", b, want)
		}
	}
	select {
	case <-c.done:
	case <-time.After(5 * time.Second):
		t.Error("the socket stayed open after its last frame")
	}
}
