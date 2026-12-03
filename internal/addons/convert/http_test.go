package convert

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/addontest"
)

const (
	alex    addon.UserID = 1
	camille addon.UserID = 2
)

// fakeConverter stands for the core: Room asks for the right to add a file
// (Upload on the node, in this fake), Convert records what it was asked.
type fakeConverter struct {
	h       *addontest.Host
	off     bool
	left    int64
	limited bool
	fail    error

	mu        sync.Mutex
	converted []addon.Conversion
	discarded []string
}

func (c *fakeConverter) Available(context.Context) bool { return !c.off }

func (c *fakeConverter) Room(ctx context.Context, owner addon.UserID, nodeID string) (int64, bool, error) {
	if c.off {
		return 0, false, addon.ErrToolsUnavailable
	}
	if ok, _ := c.h.Can(ctx, owner, nodeID, access.Upload); !ok {
		return 0, false, addon.ErrForbidden
	}
	return c.left, c.limited, nil
}

func (c *fakeConverter) Convert(_ context.Context, conv addon.Conversion) (addon.Node, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.converted = append(c.converted, conv)
	if c.fail != nil {
		return addon.Node{}, c.fail
	}
	return addon.Node{ID: "out-" + conv.NodeID, Name: conv.Name}, nil
}

func (c *fakeConverter) Discard(_ context.Context, key string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.discarded = append(c.discarded, key)
	return nil
}

type convertEnv struct {
	t    *testing.T
	host *addontest.Host
	conv *fakeConverter
	h    http.Handler
}

// newConvertEnv: Alex may write next to pic, png, vid, snd, txt and dir,
// only read ro; cam is Camille's.
func newConvertEnv(t *testing.T) *convertEnv {
	t.Helper()
	files := map[string]addon.Node{
		"pic": {ID: "pic", Name: "Beach.jpg", MIME: "image/jpeg", Size: 1 << 20},
		"png": {ID: "png", Name: "Map.png", MIME: "image/png", Size: 2 << 20},
		"vid": {ID: "vid", Name: "Trip.mov", MIME: "video/quicktime", Size: 10 << 20},
		"snd": {ID: "snd", Name: "Song.flac", MIME: "audio/flac", Size: 30 << 20},
		"txt": {ID: "txt", Name: "notes.txt", MIME: "text/plain", Size: 10},
		"dir": {ID: "dir", Name: "Photos", IsDir: true},
		"ro":  {ID: "ro", Name: "Shared.png", MIME: "image/png", Size: 1 << 20},
		"cam": {ID: "cam", Name: "Cat.png", MIME: "image/png", Size: 1 << 20},
	}
	host := &addontest.Host{
		AddonID:  ID,
		CallerID: alex,
		Accounts: map[addon.UserID]addon.Account{alex: {ID: alex, Username: "alex"}, camille: {ID: camille, Username: "camille"}},
		Files:    files,
		Levels: map[addon.UserID]map[string]access.Level{
			alex:    {"pic": access.Write, "png": access.Write, "vid": access.Write, "snd": access.Write, "txt": access.Write, "dir": access.Write, "ro": access.Read},
			camille: {"cam": access.Full},
		},
	}
	conv := &fakeConverter{h: host}
	host.Conversions = conv
	a := New()
	if err := a.Start(t.Context(), host); err != nil {
		t.Fatal(err)
	}
	return &convertEnv{t: t, host: host, conv: conv, h: a.Handler()}
}

type answer struct {
	Available bool    `json:"available"`
	Actions   []Offer `json:"actions"`
	Tasks     []queued
	Error     struct{ Code, Node string }
}

func (e *convertEnv) do(method, path, body string) (int, answer) {
	e.t.Helper()
	req := httptest.NewRequestWithContext(e.t.Context(), method, path, strings.NewReader(body))
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	var a answer
	if err := json.Unmarshal(rec.Body.Bytes(), &a); err != nil {
		e.t.Fatalf("%s %s: %v in %q", method, path, err, rec.Body.String())
	}
	return rec.Code, a
}

func offerIDs(a answer) []string {
	out := []string{}
	for _, o := range a.Actions {
		out = append(out, o.ID+map[bool]string{true: "+size"}[o.NeedsSize])
	}
	return out
}

func TestActionsRoute(t *testing.T) {
	e := newConvertEnv(t)
	cases := []struct {
		node   string
		status int
		want   []string
	}{
		{"pic", 200, []string{"image.jpg+size", "image.png", "image.webp"}},
		{"vid", 200, []string{"video.mp4"}},
		{"snd", 200, []string{"audio.mp3"}},
		{"txt", 200, []string{}},
		{"dir", 200, []string{}},
		{"ro", 200, []string{}},  // no right to add a file next to it
		{"cam", 404, []string{}}, // another account's file
		{"nope", 404, []string{}},
	}
	for _, c := range cases {
		status, a := e.do("GET", "/actions/"+c.node, "")
		if status != c.status || !slices.Equal(offerIDs(a), c.want) {
			t.Errorf("%s: %d %v, want %d %v", c.node, status, offerIDs(a), c.status, c.want)
		}
		if status == 404 && a.Error.Code != CodeNotFound {
			t.Errorf("%s: code %q", c.node, a.Error.Code)
		}
	}
	e.conv.off = true
	if status, a := e.do("GET", "/actions/pic", ""); status != 200 || a.Available || len(a.Actions) != 0 {
		t.Errorf("without Tools: %d %+v", status, a)
	}
	if _, a := e.do("GET", "/status", ""); a.Available {
		t.Error("status says available without Tools")
	}
	e.host.CallerID = 0
	if status, a := e.do("GET", "/actions/pic", ""); status != 401 || a.Error.Code != "unauthorized" {
		t.Errorf("signed out: %d %+v", status, a.Error)
	}
}

func TestConvertRouteQueues(t *testing.T) {
	e := newConvertEnv(t)
	status, a := e.do("POST", "/convert", `{"nodes":["png","pic","png"],"action":"image.webp","maxSide":1600}`)
	if status != http.StatusAccepted || len(a.Tasks) != 2 || a.Tasks[0].Node != "png" || a.Tasks[1].Node != "pic" {
		t.Fatalf("convert = %d %+v, want 2 tasks in the order asked", status, a)
	}
	for _, task := range e.host.QueuedTasks() {
		if task.Owner != alex || task.Kind != Kind || string(task.Params) != `{"action":"image.webp","maxSide":1600}` {
			t.Errorf("task %+v", task.Task)
		}
	}
	done := e.host.RunTasks(t.Context())
	for _, task := range done {
		if task.State != "done" || task.Result.OutputNodeID != "out-"+task.InputNodeID {
			t.Errorf("task %d: %s %+v %v", task.ID, task.State, task.Result, task.Err)
		}
	}
	if len(e.conv.converted) != 2 {
		t.Fatalf("%d conversions", len(e.conv.converted))
	}
	c := e.conv.converted[0]
	if c.Owner != alex || c.Name != "Map.webp" || c.Key != "task:1" || c.MaxSide != 1600 || c.Estimate != 1<<20 {
		t.Errorf("conversion %+v", c)
	}
}

func TestConvertRouteRefusals(t *testing.T) {
	cases := []struct {
		name   string
		body   string
		prep   func(*convertEnv)
		status int
		code   string
		node   string
	}{
		{"mixed before the size", `{"nodes":["pic","vid"],"action":"image.jpg"}`, nil, 422, CodeMixed, ""},
		{"mixed with a text", `{"nodes":["pic","txt"],"action":"image.webp"}`, nil, 422, CodeMixed, ""},
		{"one text", `{"nodes":["txt"],"action":"image.webp"}`, nil, 422, CodeUnsupported, "txt"},
		{"needs a size", `{"nodes":["pic"],"action":"image.jpg"}`, nil, 400, CodeBadOption, "pic"},
		{"unknown action", `{"nodes":["pic"],"action":"image.exe"}`, nil, 400, CodeBadOption, ""},
		{"no file", `{"nodes":[],"action":"image.webp"}`, nil, 400, "bad_request", ""},
		{"unknown field", `{"nodes":["pic"],"action":"image.webp","args":["-i"]}`, nil, 400, "bad_request", ""},
		{"another account's file", `{"nodes":["pic","cam"],"action":"image.webp"}`, nil, 404, CodeNotFound, "cam"},
		{"invisible file", `{"nodes":["nope"],"action":"image.webp"}`, nil, 404, CodeNotFound, "nope"},
		{"read only", `{"nodes":["pic","ro"],"action":"image.webp"}`, nil, 403, CodeForbidden, "ro"},
		{"folder", `{"nodes":["dir"],"action":"image.webp"}`, nil, 422, CodeUnsupported, "dir"},
		{"quota", `{"nodes":["pic"],"action":"image.webp"}`, func(e *convertEnv) { e.conv.left, e.conv.limited = 100, true }, 413, CodeQuota, "pic"},
		{"no tools", `{"nodes":["pic"],"action":"image.webp"}`, func(e *convertEnv) { e.conv.off = true }, 503, CodeToolsMissing, "pic"},
		{"signed out", `{"nodes":["pic"],"action":"image.webp"}`, func(e *convertEnv) { e.host.CallerID = 0 }, 401, "unauthorized", ""},
		{"camille on alex's file", `{"nodes":["pic"],"action":"image.webp"}`, func(e *convertEnv) { e.host.CallerID = camille }, 404, CodeNotFound, "pic"},
	}
	for _, c := range cases {
		e := newConvertEnv(t)
		if c.prep != nil {
			c.prep(e)
		}
		status, a := e.do("POST", "/convert", c.body)
		if status != c.status || a.Error.Code != c.code || a.Error.Node != c.node {
			t.Errorf("%s: %d %+v, want %d %s on %q", c.name, status, a.Error, c.status, c.code, c.node)
		}
		if n := len(e.host.QueuedTasks()); n != 0 {
			t.Errorf("%s: %d tasks queued, want none", c.name, n)
		}
	}
}

// Run checks the rights again: a right taken back after the request fails
// the task without converting, and Cleanup discards the part of the task.
func TestRunChecksAgainAndCleansUp(t *testing.T) {
	e := newConvertEnv(t)
	if status, _ := e.do("POST", "/convert", `{"nodes":["pic","png"],"action":"image.webp"}`); status != http.StatusAccepted {
		t.Fatal(status)
	}
	e.host.Levels[alex]["pic"] = access.Read
	e.host.Levels[alex]["png"] = access.None
	for _, task := range e.host.RunTasks(t.Context()) {
		var te *addon.TaskError
		want := map[string]string{"pic": CodeForbidden, "png": CodeNotFound}[task.InputNodeID]
		if task.State != "failed" || !errors.As(task.Err, &te) || te.Code != want || task.Cleanups != 1 {
			t.Errorf("%s: %s %v (cleanups %d), want failed %s", task.InputNodeID, task.State, task.Err, task.Cleanups, want)
		}
	}
	if len(e.conv.converted) != 0 {
		t.Errorf("converted %+v after the rights were taken back", e.conv.converted)
	}
	if !slices.Equal(e.conv.discarded, []string{"task:1", "task:2"}) {
		t.Errorf("discarded %v", e.conv.discarded)
	}

	// A failure of the conversion keeps its code.
	e = newConvertEnv(t)
	e.conv.fail = addon.ErrUnreadable
	e.do("POST", "/convert", `{"nodes":["vid"],"action":"video.mp4"}`)
	task := e.host.RunTasks(t.Context())[0]
	var te *addon.TaskError
	if !errors.As(task.Err, &te) || te.Code != CodeUnreadable || !slices.Equal(e.conv.discarded, []string{"task:1"}) {
		t.Errorf("unreadable: %v, discarded %v", task.Err, e.conv.discarded)
	}
}

// Run weighs the estimate of the result against the quota left when it
// runs, not when the request was made. Beach.jpg is 1 MiB: its WebP is
// estimated at 524288 bytes.
func TestRunChecksQuotaAgain(t *testing.T) {
	for _, tc := range []struct {
		name    string
		left    int64
		limited bool
		want    string
	}{
		{"one byte short", 524287, true, CodeQuota},
		{"nothing left", 0, true, CodeQuota},
		{"exactly enough", 524288, true, ""},
		{"no quota", 0, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newConvertEnv(t)
			if status, _ := e.do("POST", "/convert", `{"nodes":["pic"],"action":"image.webp"}`); status != http.StatusAccepted {
				t.Fatal(status)
			}
			e.conv.left, e.conv.limited = tc.left, tc.limited
			task := e.host.RunTasks(t.Context())[0]
			var te *addon.TaskError
			if tc.want == "" {
				if task.State != "done" || len(e.conv.converted) != 1 {
					t.Errorf("%s %v, converted %d, want done and 1", task.State, task.Err, len(e.conv.converted))
				}
				return
			}
			if task.State != "failed" || !errors.As(task.Err, &te) || te.Code != tc.want || len(e.conv.converted) != 0 {
				t.Errorf("%s %v, converted %d, want failed %s and none", task.State, task.Err, len(e.conv.converted), tc.want)
			}
		})
	}
}

// A selection larger than the room left in the account's tasks is refused
// as a whole: none of its tasks is queued.
func TestConvertRouteAllOrNothing(t *testing.T) {
	e := newConvertEnv(t)
	e.host.MaxTasks = 1
	status, a := e.do("POST", "/convert", `{"nodes":["png","pic"],"action":"image.webp","maxSide":1600}`)
	if status != http.StatusTooManyRequests || a.Error.Code != "too_many_tasks" || len(e.host.QueuedTasks()) != 0 {
		t.Fatalf("two files, room for one: %d %+v, %d queued", status, a, len(e.host.QueuedTasks()))
	}
	if status, _ := e.do("POST", "/convert", `{"nodes":["png"],"action":"image.webp","maxSide":1600}`); status != http.StatusAccepted {
		t.Fatalf("one file, room for one: %d", status)
	}
	if status, _ := e.do("POST", "/convert", `{"nodes":["pic"],"action":"image.webp","maxSide":1600}`); status != http.StatusTooManyRequests || len(e.host.QueuedTasks()) != 1 {
		t.Fatalf("no room left: %d, %d queued", status, len(e.host.QueuedTasks()))
	}
}
