package devices

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/quelquun667/orrby/internal/files"
)

// post sends a JSON POST from a goroutine; its status, 0 on error.
func (e *env) post(path string, body any) int {
	j, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(e.t.Context(), http.MethodPost, e.srv.URL+path, bytes.NewReader(j))
	if err != nil {
		return 0
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0
	}
	_ = res.Body.Close()
	return res.StatusCode
}

// parallel runs n POSTs of body to path at once and counts the statuses.
func (e *env) parallel(n int, path string, body func(i int) any) map[int]int {
	var mu sync.Mutex
	codes := map[int]int{}
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			code := e.post(path, body(i))
			mu.Lock()
			codes[code]++
			mu.Unlock()
		})
	}
	wg.Wait()
	return codes
}

// Registrations and sends in parallel never pass their limits: the count
// and the insert are one transaction. On a database file opened as
// orrby.db is (BEGIN IMMEDIATE, busy_timeout), a request past the limit
// waits for the lock and is refused as such (409, 429), never with a 500.
func TestLimitsUnderParallelRequests(t *testing.T) {
	e := newFileEnv(t)
	var from, to deviceJSON
	for i := range MaxDevices - 5 {
		d := e.register("Device")
		switch i {
		case 0:
			from = d
		case 1:
			to = d
		}
	}
	codes := e.parallel(20, "/devices", func(int) any { return map[string]any{"name": "Phone"} })
	var n int
	if err := e.db.QueryRowContext(t.Context(), `SELECT count(*) FROM a_devices_devices`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != MaxDevices || codes[http.StatusCreated] != 5 || codes[http.StatusConflict] != 15 {
		t.Errorf("%d devices after 20 registrations in parallel (statuses %v), want %d: 5 created, 15 refused with 409", n, codes, MaxDevices)
	}

	for range maxWaitingSends - 5 {
		e.post("/sends", map[string]any{"from": from.ID, "to": to.ID, "name": "a.txt", "size": 1})
	}
	codes = e.parallel(20, "/sends", func(int) any {
		return map[string]any{"from": from.ID, "to": to.ID, "name": "a.txt", "size": 1}
	})
	if err := e.db.QueryRowContext(t.Context(), `SELECT count(*) FROM a_devices_sends WHERE state = 'uploading'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != maxWaitingSends || codes[http.StatusCreated] != 5 || codes[http.StatusTooManyRequests] != 15 {
		t.Errorf("%d sends waiting after 20 in parallel (statuses %v), want %d: 5 created, 15 refused with 429", n, codes, maxWaitingSends)
	}
}

// A name from a device follows the rules of the names of Orrby.
func TestDeviceFileNames(t *testing.T) {
	for name, want := range map[string]bool{
		"photo.jpg": true, "été 2026.png": true, "a\u200db.txt": true,
		"": false, ".": false, "..": false, "a/b": false, `a\b`: false, "a\x00b": false,
		"a\xffb": false, "a\x7fb": false, "\u200c": true,
		"invoice\u202etxt.exe": false, " lead": false, "trail ": false, "a\u200eb": false,
		string(bytes.Repeat([]byte("x"), 256)): false,
	} {
		if _, ok := cleanFileName(name); ok != want {
			t.Errorf("cleanFileName(%q) = %v, want %v", name, ok, want)
		}
		// The same rule as the core's, plus no backslash.
		if core := files.ValidateName(name) == "" && !strings.Contains(name, `\`); core != want {
			t.Errorf("files.ValidateName(%q) gives %v, the addon %v", name, core, want)
		}
	}
}
