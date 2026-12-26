package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/tools"
)

// toolsAddons is an AddonAdmin whose only addon needs the Tools service.
type toolsAddons struct{ fakeAddons }

func (toolsAddons) Catalog(context.Context) ([]AddonInfo, error) {
	return []AddonInfo{{
		ID: "videopreviews", NameKey: "n", DescriptionKey: "d", Version: "1", NeedsTools: true,
		Stored: "added", Live: AddonRunning, AddedAt: time.Unix(1_700_000_000, 0),
	}}, nil
}

func (toolsAddons) Impact(context.Context, string) (AddonImpact, error) { return AddonImpact{}, nil }

func (toolsAddons) ApplyChanges(context.Context, string, []AddonChange) ([]AddonInfo, error) {
	return nil, nil
}

// GET /admin/addons answers with the last known state of the Tools service
// while a check of it is held (#344): the Tools container is off, and the
// check waits for a DNS lookup that times out. The guard (3 s) is far under
// the check's own bound (15 s), so a page that waited for the check fails
// it. Ten requests while the check runs start no other check, and each
// answer says the service is being checked, until the check ends.
func TestAdminAddonsAnswersWithoutTheToolsCheck(t *testing.T) {
	var probes atomic.Int32
	started := make(chan struct{}, 16)
	released := make(chan struct{})
	var release sync.Once
	open := func() { release.Do(func() { close(released) }) }
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		probes.Add(1)
		started <- struct{}{}
		select {
		case <-released:
		case <-r.Context().Done():
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	// Cleanups run last in, first out: free the held handlers before Close waits for them.
	t.Cleanup(service.Close)
	t.Cleanup(open)
	client, err := tools.NewClient(tools.ClientConfig{ServiceURL: service.URL, BlobBase: "http://127.0.0.1:1"})
	if err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, func(o *Options) { o.Addons = toolsAddons{}; o.Tools = client })
	admin := e.setupAdmin()

	type answer struct {
		ToolsAvailable bool `json:"toolsAvailable"`
		ToolsChecking  bool `json:"toolsChecking"`
		Addons         []struct {
			State string `json:"state"`
		} `json:"addons"`
	}
	list := func(when string) answer {
		t.Helper()
		done := make(chan *httptest.ResponseRecorder, 1)
		go func() { done <- e.do(http.MethodGet, "/api/v1/admin/addons", nil, withCookie(admin)) }()
		select {
		case rec := <-done:
			wantStatus(t, rec, http.StatusOK)
			var a answer
			if err := json.Unmarshal(rec.Body.Bytes(), &a); err != nil {
				t.Fatal(err)
			}
			return a
		case <-time.After(3 * time.Second):
			t.Fatalf("%s: GET /admin/addons waited for the Tools check", when)
			return answer{}
		}
	}

	first := list("first request")
	if first.ToolsAvailable || !first.ToolsChecking || len(first.Addons) != 1 || first.Addons[0].State != "waiting_tools" {
		t.Fatalf("first answer = %+v, want the last known state (none yet: unavailable), checking", first)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("no check was started in the background")
	}
	for i := range 10 {
		if a := list("while the check runs"); !a.ToolsChecking || a.ToolsAvailable {
			t.Fatalf("request %d during the check: %+v", i, a)
		}
	}
	// A second check would have reached the held service by now.
	select {
	case <-started:
		t.Fatalf("a second check started (%d requests to the service): one at a time", probes.Load())
	case <-time.After(300 * time.Millisecond):
	}

	// The check ends (the service is down): the answer stops saying "checking".
	open()
	client.Available(t.Context())
	if a := list("after the check"); a.ToolsChecking || a.ToolsAvailable || a.Addons[0].State != "waiting_tools" {
		t.Fatalf("answer after the check = %+v, want unavailable and not checking", a)
	}
}

// The answer says "checking" only when a component of the list waits for the
// Tools service (#344): without one, the page has nothing to read again.
func TestToolsCheckingOnlyWhenAComponentWaitsForTools(t *testing.T) {
	added := func(id string, needsTools bool) AddonInfo {
		return AddonInfo{ID: id, NameKey: "n", DescriptionKey: "d", Version: "1", NeedsTools: needsTools,
			Stored: "added", Live: AddonRunning, AddedAt: time.Unix(1_700_000_000, 0)}
	}
	state := func(available, checking bool) func() (bool, bool) {
		return func() (bool, bool) { return available, checking }
	}
	s := &Server{}
	cases := []struct {
		name      string
		infos     []AddonInfo
		available bool
		checking  bool
		want      bool
	}{
		{"one waits for Tools, a check runs", []AddonInfo{added("notes", false), added("videopreviews", true)}, false, true, true},
		{"none needs Tools, a check runs", []AddonInfo{added("notes", false)}, false, true, false},
		{"no component at all, a check runs", nil, false, true, false},
		{"one needs Tools but the service is known to answer", []AddonInfo{added("videopreviews", true)}, true, true, false},
		{"one waits for Tools, no check runs", []AddonInfo{added("videopreviews", true)}, false, false, false},
	}
	for _, tc := range cases {
		got := s.adminAddonsWith(tc.infos, state(tc.available, tc.checking))
		if got.ToolsChecking != tc.want {
			t.Errorf("%s: toolsChecking = %v, want %v", tc.name, got.ToolsChecking, tc.want)
		}
		if got.ToolsAvailable != tc.available {
			t.Errorf("%s: toolsAvailable = %v, want %v", tc.name, got.ToolsAvailable, tc.available)
		}
	}
}

// toolsAnswered is false until the first check of the Tools service ends,
// then true, also while a later check runs (#160): the page shows the last
// answer during that check instead of "Checking...".
func TestAdminAddonsSaysWhenTheToolsAnswerIsKnown(t *testing.T) {
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(service.Close)
	client, err := tools.NewClient(tools.ClientConfig{ServiceURL: service.URL, BlobBase: "http://127.0.0.1:1"})
	if err != nil {
		t.Fatal(err)
	}
	infos := []AddonInfo{{ID: "videopreviews", NameKey: "n", DescriptionKey: "d", Version: "1", NeedsTools: true,
		Stored: "added", Live: AddonRunning, AddedAt: time.Unix(1_700_000_000, 0)}}
	checkRuns := func() (bool, bool) { return false, true }
	s := &Server{tools: client}

	before := s.adminAddonsWith(infos, checkRuns)
	if before.ToolsAnswered || !before.ToolsChecking {
		t.Fatalf("before the first check: answered %v checking %v, want false true", before.ToolsAnswered, before.ToolsChecking)
	}
	client.Available(t.Context())
	after := s.adminAddonsWith(infos, checkRuns)
	if !after.ToolsAnswered || !after.ToolsChecking || after.ToolsAvailable {
		t.Fatalf("during a later check: answered %v checking %v available %v, want true true false",
			after.ToolsAnswered, after.ToolsChecking, after.ToolsAvailable)
	}
	raw, err := json.Marshal(after)
	if err != nil {
		t.Fatal(err)
	}
	var keys map[string]any
	if err := json.Unmarshal(raw, &keys); err != nil {
		t.Fatal(err)
	}
	if keys["toolsAnswered"] != true {
		t.Fatalf("the JSON answer has toolsAnswered = %v, want true", keys["toolsAnswered"])
	}
	if got := (&Server{}).adminAddonsWith(infos, checkRuns); got.ToolsAnswered {
		t.Error("without a Tools client, toolsAnswered is true")
	}
}
