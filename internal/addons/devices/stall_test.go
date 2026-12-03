package devices

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
)

// The rule of a stalled PUT: cut once a wait for bytes reaches StallAfter,
// whatever the PUT lasted before; a byte before then starts a new wait.
func TestStallRule(t *testing.T) {
	t.Parallel()
	start := t0
	if got := StallDeadline(start, StallAfter); !got.Equal(start.Add(2 * time.Minute)) {
		t.Errorf("deadline = %v, want 2 minutes after the wait starts", got)
	}
	if Stalled(start, start.Add(StallAfter-time.Millisecond), StallAfter) {
		t.Error("cut before 2 minutes without a byte")
	}
	if !Stalled(start, start.Add(StallAfter), StallAfter) {
		t.Error("not cut after 2 minutes without a byte")
	}
	// A PUT of ten hours whose bytes come every 119 s is never cut: each
	// wait is measured from the last read.
	from := start
	for range 10 * 3600 / 119 {
		now := from.Add(119 * time.Second)
		if Stalled(from, now, StallAfter) {
			t.Fatalf("a PUT still receiving was cut at %v", now.Sub(start))
		}
		from = now
	}
}

// A PUT that announces a large size and stops sending is cut after the
// wait (shortened here), 408 and the connection closed; its reservation is
// given back at once, and the device may send the file again.
func TestStalledPutIsCut(t *testing.T) {
	e := newEnv(t)
	e.a.stallAfter = 100 * time.Millisecond
	e.h.BlobQuota = map[addon.UserID]int64{alex: 1000}
	laptop, phone := e.register("Laptop"), e.register("Phone")
	content := make([]byte, 1000)
	var s sendJSON
	if code := e.do("POST", "/sends", map[string]any{"from": laptop.ID, "to": phone.ID, "name": "big.bin", "size": len(content)}, &s); code != http.StatusCreated {
		t.Fatalf("create send = %d", code)
	}
	pw, done := e.putHeldOpen(s.ID, int64(len(content)))
	if _, err := pw.Write(content[:10]); err != nil {
		t.Fatal(err)
	}
	if !waitFor(func() bool { return e.h.BlobReserved(alex) == 1000 }) {
		t.Fatalf("reserved while receiving = %d, want 1000", e.h.BlobReserved(alex))
	}
	select {
	case code := <-done:
		if code != http.StatusRequestTimeout && code != 0 {
			t.Errorf("stalled PUT = %d, want 408 or the connection cut", code)
		}
	case <-time.After(5 * time.Second):
		_ = pw.Close()
		t.Fatal("a PUT that stopped sending was not cut")
	}
	_ = pw.Close()
	if n := e.h.BlobReserved(alex); n != 0 {
		t.Errorf("reserved after the cut = %d, want 0", n)
	}
	if keys := e.h.BlobKeys(); len(keys) != 0 {
		t.Errorf("files kept after the cut: %v", keys)
	}
	var again sendJSON
	if code := e.do("PUT", "/sends/"+s.ID+"/content", content, &again); code != http.StatusOK || again.State != StatePending {
		t.Errorf("PUT again = %d %q, want 200 pending", code, again.State)
	}
}

// A slow PUT whose bytes keep coming lasts longer than the wait and ends
// well: only a wait for the next bytes is bounded.
func TestSlowPutThatProgressesEnds(t *testing.T) {
	e := newEnv(t)
	e.a.stallAfter = 150 * time.Millisecond
	laptop, phone := e.register("Laptop"), e.register("Phone")
	content := []byte("0123456789")
	var s sendJSON
	if code := e.do("POST", "/sends", map[string]any{"from": laptop.ID, "to": phone.ID, "name": "slow.txt", "size": len(content)}, &s); code != http.StatusCreated {
		t.Fatalf("create send = %d", code)
	}
	pw, done := e.putHeldOpen(s.ID, int64(len(content)))
	tick := time.NewTicker(40 * time.Millisecond)
	defer tick.Stop()
	for i := range content {
		<-tick.C
		if _, err := pw.Write(content[i : i+1]); err != nil {
			t.Fatalf("byte %d: %v", i, err)
		}
	}
	_ = pw.Close()
	select {
	case code := <-done:
		if code != http.StatusOK {
			t.Errorf("slow PUT = %d, want 200", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the slow PUT never ended")
	}
}

// Once the body has ended, a further Read (a reader that checks for a byte
// past the announced size does one) must not set a deadline again: net/http
// is then reading the connection in the background, and a deadline that
// passes there cancels the request, so a storage that takes longer than
// the wait to finish the object would fail a send whose bytes all came.
func TestStallReaderLeavesTheDeadlineAfterTheEnd(t *testing.T) {
	t.Parallel()
	after := 50 * time.Millisecond
	ctxErr := make(chan error, 1)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		liftDeadlines(w)
		body := &stallReader{r: r.Body, rc: http.NewResponseController(w), after: after}
		if _, err := io.ReadAll(body); err != nil {
			t.Errorf("read the body: %v", err)
		}
		if n, err := body.Read(make([]byte, 1)); n != 0 || !errors.Is(err, io.EOF) {
			t.Errorf("read past the end = %d, %v; want 0, EOF", n, err)
		}
		time.Sleep(4 * after) // the storage finishing the object
		ctxErr <- r.Context().Err()
		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, ts.URL, strings.NewReader("abc"))
	if err != nil {
		t.Fatal(err)
	}
	res, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if err := <-ctxErr; err != nil {
		t.Errorf("the request was cancelled after its body ended: %v", err)
	}
}
