//go:build addontest

package app

import (
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/db"
)

// heldJSON is a request body that tells when the server first reads it
// (the handler's decode, behind "Expect: 100-continue") and gives its bytes
// only once released.
type heldJSON struct {
	body     *strings.Reader
	reading  chan struct{}
	release  chan struct{}
	signaled sync.Once
}

func (h *heldJSON) Read(p []byte) (int, error) {
	h.signaled.Do(func() { close(h.reading) })
	<-h.release
	return h.body.Read(p)
}

// heldWrite sends method path with body over HTTP, as alex, and returns once
// the handler reads the body; send releases the body and gives the answer.
func (r *running) heldWrite(t *testing.T, method, path, body string) (send func() int) {
	t.Helper()
	h := &heldJSON{body: strings.NewReader(body), reading: make(chan struct{}), release: make(chan struct{})}
	req, err := http.NewRequestWithContext(t.Context(), method, r.base+path, h)
	if err != nil {
		t.Fatal(err)
	}
	req.ContentLength = int64(len(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", r.base)
	req.Header.Set("Cookie", "orrby_session="+testToken)
	// The client sends the body once the server asks for it: when the
	// handler reads it, after the session let the request in.
	req.Header.Set("Expect", "100-continue")
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true, ExpectContinueTimeout: time.Minute},
		Timeout: 20 * time.Second}
	status := make(chan int, 1)
	go func() {
		resp, err := client.Do(req)
		if err != nil {
			t.Errorf("%s %s: %v", method, path, err)
			status <- 0
			return
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		status <- resp.StatusCode
	}()
	select {
	case <-h.reading:
	case code := <-status:
		t.Fatalf("%s %s answered %d before reading its body", method, path, code)
	case <-time.After(10 * time.Second):
		t.Fatalf("%s %s: the handler never read its body", method, path)
	}
	return func() int {
		close(h.release)
		return <-status
	}
}

// #329 (cross-check of #352, limit A): Notes, Calendar and Reminders write
// in their own transactions on the request's context. A write held while
// its session ends (alex signs out with the same session) answers an error
// and writes nothing, end to end over HTTP.
func TestAddonWritesRefusedOnceTheSessionEnded(t *testing.T) {
	cases := []struct {
		addon, path, body, table string
	}{
		{"notes", "/api/v1/addons/notes/notes", `{"title":"Late note","body":"text"}`, "a_notes_notes"},
		{"calendar", "/api/v1/addons/calendar/events", `{"title":"Late event","start":{"date":"2026-10-15","time":"09:00"},` +
			`"end":{"date":"2026-10-15","time":"10:00"},"tz":"Europe/Paris"}`, "a_calendar_events"},
		{"reminders", "/api/v1/addons/reminders/reminders", `{"title":"Late reminder"}`, "a_reminders_reminders"},
	}
	for _, c := range cases {
		t.Run(c.addon, func(t *testing.T) {
			cfg := testConfig(t)
			prepareData(t, cfg, c.addon)
			o := startOrrby(t, Options{Config: cfg})
			// The same write, not held, is written: the body is valid.
			if status, body := o.call(t, http.MethodPost, c.path, c.body); status != http.StatusCreated && status != http.StatusOK {
				t.Fatalf("a write of a live session: %d %s", status, body)
			}
			send := o.heldWrite(t, http.MethodPost, c.path, c.body)
			if status, body := o.call(t, http.MethodPost, "/api/v1/auth/logout", ""); status != http.StatusNoContent && status != http.StatusOK {
				t.Fatalf("logout: %d %s", status, body)
			}
			if code := send(); code >= 200 && code < 300 {
				t.Errorf("a write of an ended session answered %d", code)
			}
			o.shutdown()
			database, err := db.Open(cfg.DBPath())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = database.Close() }()
			var n int
			if err := database.QueryRowContext(t.Context(), `SELECT count(*) FROM `+c.table).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if n != 1 {
				t.Errorf("%s: %d row(s), want 1: the ended session wrote", c.table, n)
			}
		})
	}
}
