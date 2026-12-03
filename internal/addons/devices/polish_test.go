package devices

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
)

// A sender that leaves in the middle of a PUT (page closed, network lost)
// is not a server fault: nothing is logged at the error level, its
// reservation is given back, and its send stays for a new PUT.
func TestClientGoneDuringAPutIsNotAnError(t *testing.T) {
	e := newEnv(t)
	e.h.BlobQuota = map[addon.UserID]int64{alex: 1000}
	laptop, phone := e.register("Laptop"), e.register("Phone")
	var s sendJSON
	if code := e.do("POST", "/sends", map[string]any{"from": laptop.ID, "to": phone.ID, "name": "big.bin", "size": 1000}, &s); code != http.StatusCreated {
		t.Fatalf("create send = %d", code)
	}
	pw, done := e.putHeldOpen(s.ID, 1000)
	if _, err := pw.Write(make([]byte, 250)); err != nil {
		t.Fatal(err)
	}
	if !waitFor(func() bool { return e.h.BlobReserved(alex) == 1000 }) {
		t.Fatalf("reserved while receiving = %d, want 1000", e.h.BlobReserved(alex))
	}
	// The sender leaves: the connection is cut with 750 bytes missing.
	_ = pw.CloseWithError(errors.New("the page was closed"))
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the PUT of a client that left never ended")
	}
	if !waitFor(func() bool {
		e.a.lmu.Lock()
		defer e.a.lmu.Unlock()
		return !e.a.uploading[s.ID] && e.h.BlobReserved(alex) == 0
	}) {
		t.Fatalf("the PUT is still held (reserved %d)", e.h.BlobReserved(alex))
	}
	// The handler logs once the Put has returned: wait for the line.
	if !waitFor(func() bool { return strings.Contains(e.logs.String(), "client went away") }) {
		t.Errorf("no \"client went away\" line; log:\n%s", e.logs.String())
	}
	if logs := e.logs.String(); strings.Contains(logs, "level=ERROR") {
		t.Errorf("a client that left was logged as an error:\n%s", logs)
	}
	var again sendJSON
	if code := e.do("PUT", "/sends/"+s.ID+"/content", make([]byte, 1000), &again); code != http.StatusOK || again.State != StatePending {
		t.Errorf("PUT again = %d %q, want 200 pending", code, again.State)
	}
}

// What is a client that left, and what is a fault of the storage: it is the
// error of the body that tells, not the text of the storage's error.
func TestClientWentAway(t *testing.T) {
	t.Parallel()
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	eof := fmt.Errorf("storage: write k: %w", io.ErrUnexpectedEOF)
	for _, c := range []struct {
		name string
		ctx  context.Context
		err  error
		body error
		want bool
	}{
		{"no error", context.Background(), nil, nil, false},
		{"body ended early", context.Background(), eof, io.ErrUnexpectedEOF, true},
		{"body ended early, error not wrapped", context.Background(), errors.New("minio: upload failed"), io.ErrUnexpectedEOF, true},
		{"connection reset while reading", context.Background(), errors.New("write failed"), errors.New("read tcp: connection reset by peer"), true},
		{"storage unexpected EOF, body fine", context.Background(), eof, nil, false},
		{"storage unexpected EOF, body ended", context.Background(), eof, io.EOF, false},
		{"storage cancelled itself, request alive", context.Background(), fmt.Errorf("storage: write k: %w", context.Canceled), nil, false},
		{"request cancelled", cancelled, errors.New("boom"), nil, true},
		{"disk error", context.Background(), errors.New("storage: write k: input/output error"), nil, false},
		{"size mismatch", context.Background(), addon.ErrSizeMismatch, nil, false},
		{"deadline exceeded", context.Background(), context.DeadlineExceeded, nil, false},
		{"body read deadline not judged stalled", context.Background(), os.ErrDeadlineExceeded, os.ErrDeadlineExceeded, false},
	} {
		if got := clientWentAway(c.ctx, c.err, c.body); got != c.want {
			t.Errorf("%s: clientWentAway = %v, want %v", c.name, got, c.want)
		}
	}
}

// A send whose sender left stays "uploading"; like any waiting send it is
// expired 24 h after its creation: its row goes to "expired", it leaves the
// sender's list, and the purge then forgets it.
func TestAbandonedUploadExpires(t *testing.T) {
	e := newEnv(t)
	laptop, phone := e.register("Laptop"), e.register("Phone")
	var s sendJSON
	if code := e.do("POST", "/sends", map[string]any{"from": laptop.ID, "to": phone.ID, "name": "cut.bin", "size": 100}, &s); code != http.StatusCreated {
		t.Fatalf("create send = %d", code)
	}
	if s.State != StateUploading {
		t.Fatalf("state = %q, want uploading", s.State)
	}
	state := func() string {
		var st string
		if err := e.db.QueryRowContext(t.Context(), `SELECT state FROM a_devices_sends WHERE id = ?`, s.ID).Scan(&st); err != nil {
			return "gone"
		}
		return st
	}
	e.h.SetClock(t0.Add(ExpireAfter - time.Minute))
	e.a.expireDue(t.Context(), e.h, e.a.hub)
	if got := state(); got != "uploading" {
		t.Fatalf("before 24 h: state = %q, want uploading", got)
	}
	e.h.SetClock(t0.Add(ExpireAfter + time.Minute))
	e.a.expireDue(t.Context(), e.h, e.a.hub)
	if got := state(); got != "expired" {
		t.Fatalf("after 24 h: state = %q, want expired", got)
	}
	var list struct {
		Outgoing []sendJSON `json:"outgoing"`
	}
	if code := e.do("GET", "/sends?device="+laptop.ID, nil, &list); code != http.StatusOK || len(list.Outgoing) != 0 {
		t.Errorf("after expiry: %d, outgoing %v, want none", code, list.Outgoing)
	}
	e.h.SetClock(t0.Add(3 * ExpireAfter))
	e.a.expireDue(t.Context(), e.h, e.a.hub)
	if got := state(); got != "gone" {
		t.Errorf("after the purge: state = %q, want the row gone", got)
	}
}
