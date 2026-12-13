package caldav

import (
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
)

// TestHomeHundredRealCollections measures the PROPFIND of the home, Depth
// 1, over 100 collections of the real Calendar and Reminders on one
// database: alex's own 25 calendars and 25 lists (the default ones
// included), and 25 calendars and 25 lists of sam shared with alex. The
// shares are those of addontest's host, in memory: the core's reads are
// not counted. It runs only with ORRBY_PERF=1, as a benchmark run by hand:
//
//	ORRBY_PERF=1 go test -tags addontest -run TestHomeHundredRealCollections -count 3 -v ./internal/addons/caldav/
func TestHomeHundredRealCollections(t *testing.T) {
	if os.Getenv("ORRBY_PERF") != "1" {
		t.Skip("a measure, run by hand with ORRBY_PERF=1")
	}
	e := newRealShareEnv(t)
	var made struct {
		ID string `json:"id"`
	}
	e.as(sam)
	for i := range 25 {
		e.api(e.cal, http.MethodPost, "/calendars", `{"name":"Sam `+strconv.Itoa(i)+`"}`, http.StatusCreated, &made)
		e.api(e.cal, http.MethodPut, "/calendars/"+made.ID+"/shares", shareTo(alex, "read"), http.StatusOK, nil)
		e.api(e.rem, http.MethodPost, "/lists", `{"name":"Sam `+strconv.Itoa(i)+`"}`, http.StatusCreated, &made)
		e.api(e.rem, http.MethodPut, "/lists/"+made.ID+"/shares", shareTo(alex, "read"), http.StatusOK, nil)
	}
	e.as(alex)
	// The default calendar and list are made on the first visit.
	e.api(e.cal, http.MethodGet, "/calendars", "", http.StatusOK, nil)
	e.api(e.rem, http.MethodGet, "/lists", "", http.StatusOK, nil)
	for i := range 24 {
		e.api(e.cal, http.MethodPost, "/calendars", `{"name":"Alex `+strconv.Itoa(i)+`"}`, http.StatusCreated, nil)
		e.api(e.rem, http.MethodPost, "/lists", `{"name":"Alex `+strconv.Itoa(i)+`"}`, http.StatusCreated, nil)
	}
	body := propfindOf(`<D:resourcetype/><D:displayname/><D:owner/><D:current-user-privilege-set/><CS:getctag/><A:calendar-color/><C:supported-calendar-component-set/>`)
	first := e.do("PROPFIND", "/calendars/7/", body, "Depth", "1")
	if first.Code != http.StatusMultiStatus {
		t.Fatalf("home: %d %.300s", first.Code, first.Body)
	}
	if n := strings.Count(first.Body.String(), "<D:response>"); n < 100 {
		t.Fatalf("home: %d responses, want 100 collections and more", n)
	}
	r := testing.Benchmark(func(b *testing.B) {
		for b.Loop() {
			got := e.do("PROPFIND", "/calendars/7/", body, "Depth", "1")
			if got.Code != http.StatusMultiStatus || got.Body.Len() != first.Body.Len() {
				b.Fatalf("home: %d, %d bytes", got.Code, got.Body.Len())
			}
		}
	})
	t.Logf("PROPFIND of the home, %d responses, %d bytes: %s, %.2f ms/op",
		strings.Count(first.Body.String(), "<D:response>"), first.Body.Len(), r, float64(r.NsPerOp())/1e6)
}
