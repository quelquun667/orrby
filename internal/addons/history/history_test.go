package history

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
)

// fakeHistory records the calls and answers err, or a small answer.
type fakeHistory struct {
	addon.History
	err      error
	calls    []string
	enabled  []addon.HistorySettings
	disabled int
	erased   int
	gotAt    time.Time
	gotLimit int
	gotReq   addon.RestoreRequest
}

func (f *fakeHistory) call(name string) error { f.calls = append(f.calls, name); return f.err }

func (f *fakeHistory) Enable(_ context.Context, s addon.HistorySettings) error {
	f.enabled = append(f.enabled, s)
	return f.call("Enable")
}
func (f *fakeHistory) Disable(context.Context) error { f.disabled++; return f.call("Disable") }
func (f *fakeHistory) Erase(context.Context) error   { f.erased++; return f.call("Erase") }
func (f *fakeHistory) CountAll(context.Context) (addon.HistoryCounts, error) {
	return addon.HistoryCounts{Versions: 1234, Bytes: 8_200_000_000}, f.call("CountAll")
}
func (f *fakeHistory) Children(_ context.Context, _ addon.UserID, _ int64, _ string, at time.Time) (addon.HistoryFolder, error) {
	f.gotAt = at
	return addon.HistoryFolder{At: at, Floor: time.Unix(100, 0), Items: []addon.HistoryItem{{
		Node: addon.Node{ID: "n", SpaceID: 1, Name: "a.txt", Modified: time.Unix(200, 0)}, Created: time.Unix(150, 0),
		Now: addon.ItemRenamed, NowName: "b.txt", Restorable: true}}}, f.call("Children")
}
func (f *fakeHistory) Versions(context.Context, addon.UserID, string) (addon.VersionList, error) {
	return addon.VersionList{Floor: time.Unix(100, 0), Versions: []addon.FileVersion{
		{ID: "v2", At: time.Unix(300, 0), Current: true, Available: true},
		{ID: "v1", At: time.Unix(200, 0), Until: time.Unix(300, 0), By: 7, ByName: "alex", SHA256: "ab", Available: true}}}, f.call("Versions")
}
func (f *fakeHistory) ServeVersion(w http.ResponseWriter, _ *http.Request, _ addon.UserID, _, _ string, download bool) error {
	if err := f.call(fmt.Sprint("ServeVersion ", download)); err != nil {
		return err
	}
	_, _ = w.Write([]byte("content"))
	return nil
}
func (f *fakeHistory) Activity(_ context.Context, _ addon.UserID, _ int64, _ string, _, _ time.Time, limit int) (addon.HistoryActivity, error) {
	f.gotLimit = limit
	return addon.HistoryActivity{Floor: time.Unix(100, 0), Changes: []addon.ActivityPoint{{At: time.Unix(120, 0), N: 2}}}, f.call("Activity")
}
func (f *fakeHistory) Restore(_ context.Context, _ addon.UserID, r addon.RestoreRequest) (addon.RestoreResult, error) {
	f.gotReq = r
	return addon.RestoreResult{Plan: addon.RestorePlan{Restored: 1, Fingerprint: "fp"}}, f.call("Restore")
}
func (f *fakeHistory) RestoreVersion(context.Context, addon.UserID, string, string) (addon.VersionRestoreResult, error) {
	return addon.VersionRestoreResult{Node: addon.NodeView{Node: addon.Node{ID: "n"}}}, f.call("RestoreVersion")
}
func (f *fakeHistory) Counts(context.Context, addon.UserID, []string) (addon.HistoryCounts, error) {
	return addon.HistoryCounts{Versions: 3, Bytes: 30}, f.call("Counts")
}
func (f *fakeHistory) CountTrash(context.Context, addon.UserID) (addon.HistoryCounts, error) {
	return addon.HistoryCounts{Versions: 4, Bytes: 40}, f.call("CountTrash")
}
func (f *fakeHistory) Usage(context.Context, addon.UserID) (addon.HistoryUsage, error) {
	return addon.HistoryUsage{Spaces: []addon.SpaceHistoryUsage{{SpaceID: 1, Bytes: 5, CapBytes: 9}}}, f.call("Usage")
}

// fakeHost is a Host whose caller is signed in unless anonymous.
type fakeHost struct {
	addon.Host
	hist      *fakeHistory
	anonymous bool
}

func (h fakeHost) ID() string             { return ID }
func (h fakeHost) History() addon.History { return h.hist }
func (h fakeHost) Caller(context.Context) (addon.Account, bool) {
	return addon.Account{ID: 7, Username: "alex"}, !h.anonymous
}

func started(t *testing.T, f *fakeHistory) (*Addon, http.Handler) {
	t.Helper()
	a := New()
	if err := a.Start(t.Context(), fakeHost{hist: f}); err != nil {
		t.Fatal(err)
	}
	return a, a.Handler()
}

func serve(h http.Handler, method, target, body string) (*httptest.ResponseRecorder, map[string]any) {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), method, target, strings.NewReader(body)))
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec, out
}

func errCode(body map[string]any) string {
	e, _ := body["error"].(map[string]any)
	c, _ := e["code"].(string)
	return c
}

const node = "11111111-1111-4111-8111-111111111111"

// Every route answers through the core, with the JSON of types.ts.
func TestRoutesAnswer(t *testing.T) {
	f := &fakeHistory{}
	_, h := started(t, f)
	for _, c := range []struct {
		method, target, body, call string
		check                      func(map[string]any) bool
	}{
		{"GET", "/spaces/1/children?at=500", "", "Children", func(b map[string]any) bool {
			it := b["items"].([]any)[0].(map[string]any)
			return b["at"] == float64(500) && b["floor"] == float64(100) && b["folder"] == nil &&
				it["now"] == "renamed" && it["nowName"] == "b.txt" && it["thumbnail"] == "none" &&
				it["modifiedAt"] == "1970-01-01T00:03:20Z" && it["parentId"] == nil && len(b["addedSince"].([]any)) == 0
		}},
		{"GET", "/nodes/" + node + "/children?at=500", "", "Children", nil},
		{"GET", "/nodes/" + node + "/versions", "", "Versions", func(b map[string]any) bool {
			v := b["versions"].([]any)
			cur, old := v[0].(map[string]any), v[1].(map[string]any)
			return cur["until"] == nil && cur["by"] == nil && cur["sha256"] == nil &&
				old["until"] == float64(300) && old["by"].(map[string]any)["name"] == "alex"
		}},
		{"GET", "/spaces/1/activity", "", "Activity", func(b map[string]any) bool {
			return b["changes"].([]any)[0].(map[string]any)["n"] == float64(2) && b["more"] == false
		}},
		{"POST", "/nodes/" + node + "/versions/v1/restore", "", "RestoreVersion", func(b map[string]any) bool {
			return b["at"] == nil && b["node"].(map[string]any)["id"] == "n"
		}},
		{"POST", "/restore", `{"spaceId":1,"at":500,"dryRun":true}`, "Restore", func(b map[string]any) bool {
			p := b["plan"].(map[string]any)
			_, hasAt := b["at"]
			return p["fingerprint"] == "fp" && len(p["skipped"].([]any)) == 0 && !hasAt
		}},
		{"POST", "/count", `{"nodeIds":["` + node + `"]}`, "Counts", func(b map[string]any) bool { return b["versions"] == float64(3) }},
		{"POST", "/count", `{"trash":true}`, "CountTrash", func(b map[string]any) bool { return b["bytes"] == float64(40) }},
		{"GET", "/usage", "", "Usage", func(b map[string]any) bool {
			s := b["spaces"].([]any)[0].(map[string]any)
			return s["capBytes"] == float64(9) && s["versions"] == nil && b["unquotedBytes"] == nil
		}},
	} {
		f.calls = nil
		rec, body := serve(h, c.method, c.target, c.body)
		if rec.Code != http.StatusOK || len(f.calls) != 1 || f.calls[0] != c.call {
			t.Errorf("%s %s: %d, calls %v, want 200 and %s: %s", c.method, c.target, rec.Code, f.calls, c.call, rec.Body)
			continue
		}
		if c.check != nil && !c.check(body) {
			t.Errorf("%s %s: unexpected answer %s", c.method, c.target, rec.Body)
		}
	}
	if f.gotLimit != maxActivityLimit {
		t.Errorf("activity limit by default = %d, want %d", f.gotLimit, maxActivityLimit)
	}
	for _, download := range []bool{false, true} {
		f.calls = nil
		path := map[bool]string{false: "content", true: "download"}[download]
		rec, _ := serve(h, "GET", "/nodes/"+node+"/versions/v1/"+path, "")
		if rec.Code != http.StatusOK || rec.Body.String() != "content" || f.calls[0] != fmt.Sprint("ServeVersion ", download) {
			t.Errorf("%s: %d %q, calls %v", path, rec.Code, rec.Body, f.calls)
		}
	}
}

// A malformed request is 422 validation before the core is asked, whatever
// the data: the core never sees it.
func TestValidationComesFirst(t *testing.T) {
	f := &fakeHistory{err: addon.ErrNotFound}
	_, h := started(t, f)
	long := `"` + strings.Repeat(node+`","`, addon.MaxCountIDs) + node + `"`
	for _, c := range []struct{ method, target, body string }{
		{"GET", "/spaces/1/children", ""},
		{"GET", "/spaces/1/children?at=0", ""},
		{"GET", "/spaces/1/children?at=-5", ""},
		{"GET", "/spaces/1/children?at=1.5", ""},
		{"GET", "/spaces/1/children?at=abc", ""},
		{"GET", "/spaces/0/children?at=10", ""},
		{"GET", "/spaces/x/children?at=10", ""},
		{"GET", "/nodes/" + node + "/children?at=", ""},
		{"GET", "/spaces/1/activity?limit=0", ""},
		{"GET", "/spaces/1/activity?limit=10001", ""},
		{"GET", "/spaces/1/activity?limit=x", ""},
		{"GET", "/spaces/1/activity?from=20&to=10", ""},
		{"GET", "/spaces/1/activity?from=0", ""},
		{"GET", "/spaces/-1/activity", ""},
		{"POST", "/restore", `{"at":10,"dryRun":true}`},
		{"POST", "/restore", `{"nodeId":"` + node + `","spaceId":1,"at":10,"dryRun":true}`},
		{"POST", "/restore", `{"spaceId":0,"at":10,"dryRun":true}`},
		{"POST", "/restore", `{"spaceId":1,"dryRun":true}`},
		{"POST", "/restore", `{"spaceId":1,"at":10,"dryRun":false}`},
		{"POST", "/restore", `{"spaceId":1,"at":10,"dryRun":false,"expect":""}`},
		{"POST", "/restore", `{"spaceId":1,"at":10,"dryRun":true,"other":1}`},
		{"POST", "/restore", `{"spaceId":1,"at":10,"dryRun":true} {}`},
		{"POST", "/restore", `nope`},
		{"POST", "/count", `{}`},
		{"POST", "/count", `{"nodeIds":[]}`},
		{"POST", "/count", `{"nodeIds":[` + long + `]}`},
		{"POST", "/count", `{"nodeIds":["` + node + `"],"trash":true}`},
		{"POST", "/count", `{"trash":false}`},
	} {
		f.calls = nil
		rec, body := serve(h, c.method, c.target, c.body)
		if rec.Code != http.StatusUnprocessableEntity || errCode(body) != "validation" || len(f.calls) != 0 {
			t.Errorf("%s %s %s: %d %q, calls %v, want 422 validation and no call", c.method, c.target, c.body, rec.Code, errCode(body), f.calls)
		}
	}
}

// Each error of the core has its answer; when an error wraps several, the
// first in the order of the contract wins.
func TestErrorsAndTheirOrder(t *testing.T) {
	f := &fakeHistory{}
	_, h := started(t, f)
	for _, c := range []struct {
		err    error
		status int
		code   string
	}{
		{addon.ErrInvalidRequest, 422, "validation"},
		{addon.ErrNotFound, 404, "not_found"},
		{addon.ErrHistoryUnavailable, 409, "history_unavailable"},
		{&addon.BeforeFloorError{Floor: time.Unix(1700, 0)}, 422, "before_floor"},
		{addon.ErrNotThen, 422, "not_then"},
		{addon.ErrForbidden, 403, "forbidden"},
		{addon.ErrInTrash, 409, "in_trash"},
		{addon.ErrVersionGone, 410, "version_gone"},
		{addon.ErrPlanChanged, 409, "plan_changed"},
		{addon.ErrRestoreTooLarge, 413, "restore_too_large"},
		{addon.ErrQuotaExceeded, 413, "quota_exceeded"},
		{addon.ErrDiskFull, 507, "disk_full"},
		{addon.ErrStopped, 503, "addon_in_error"},
		{errors.New("database is locked"), 500, "internal"},
		// Joined: the first of the contract wins.
		{errors.Join(addon.ErrHistoryUnavailable, addon.ErrNotFound), 404, "not_found"},
		{errors.Join(&addon.BeforeFloorError{Floor: time.Unix(1700, 0)}, addon.ErrHistoryUnavailable), 409, "history_unavailable"},
		{errors.Join(addon.ErrForbidden, addon.ErrNotThen), 422, "not_then"},
		{errors.Join(addon.ErrQuotaExceeded, addon.ErrForbidden), 403, "forbidden"},
		{fmt.Errorf("children: %w", addon.ErrNotFound), 404, "not_found"},
	} {
		f.err = c.err
		rec, body := serve(h, "GET", "/spaces/1/children?at=2000", "")
		if rec.Code != c.status || errCode(body) != c.code {
			t.Errorf("%v: got %d %q, want %d %q", c.err, rec.Code, errCode(body), c.status, c.code)
		}
		if c.code == "before_floor" && body["error"].(map[string]any)["floor"] != float64(1700) {
			t.Errorf("before_floor without its floor: %s", rec.Body)
		}
		if c.code == "internal" && strings.Contains(rec.Body.String(), "locked") {
			t.Errorf("a 500 tells its cause: %s", rec.Body)
		}
	}
}

func TestSignedOutAndStopped(t *testing.T) {
	a := New()
	if rec, body := serve(a.Handler(), "GET", "/usage", ""); rec.Code != 503 || errCode(body) != "addon_in_error" {
		t.Errorf("stopped: %d %q, want 503 addon_in_error", rec.Code, errCode(body))
	}
	f := &fakeHistory{}
	if err := a.Start(t.Context(), fakeHost{hist: f, anonymous: true}); err != nil {
		t.Fatal(err)
	}
	if rec, body := serve(a.Handler(), "GET", "/usage", ""); rec.Code != 401 || errCode(body) != "unauthenticated" || len(f.calls) != 0 {
		t.Errorf("signed out: %d %q, calls %v", rec.Code, errCode(body), f.calls)
	}
	if rec, _ := serve(a.Handler(), "GET", "/nope", ""); rec.Code != 404 {
		t.Errorf("an unknown route: %d, want 404", rec.Code)
	}
}

func TestParseSettings(t *testing.T) {
	gb := int64(5_000_000_000)
	for _, c := range []struct {
		raw    string
		want   Settings
		fields []string
	}{
		{"", Settings{RetentionDays: 30}, nil},
		{"{}", Settings{RetentionDays: 30}, nil},
		{`{"retentionDays":1}`, Settings{RetentionDays: 1}, nil},
		{`{"retentionDays":365,"unquotedMaxBytes":null}`, Settings{RetentionDays: 365}, nil},
		{`{"unquotedMaxBytes":5000000000}`, Settings{RetentionDays: 30, UnquotedMaxBytes: &gb}, nil},
		{`{"retentionDays":0}`, Settings{}, []string{"retentionDays"}},
		{`{"retentionDays":366}`, Settings{}, []string{"retentionDays"}},
		{`{"retentionDays":1.5}`, Settings{}, []string{"retentionDays"}},
		{`{"retentionDays":"30"}`, Settings{}, []string{"retentionDays"}},
		{`{"unquotedMaxBytes":999999999}`, Settings{}, []string{"unquotedMaxBytes"}},
		{`{"unquotedMaxBytes":1000000000000000001}`, Settings{}, []string{"unquotedMaxBytes"}},
		{`{"retentionDays":0,"unquotedMaxBytes":1}`, Settings{}, []string{"retentionDays", "unquotedMaxBytes"}},
		{`{"other":1}`, Settings{}, []string{"other"}},
		{`[]`, Settings{}, []string{"settings"}},
		{`null`, Settings{}, []string{"settings"}},
	} {
		got, err := ParseSettings(json.RawMessage(c.raw))
		if c.fields == nil {
			if err != nil || got.RetentionDays != c.want.RetentionDays || (got.UnquotedMaxBytes == nil) != (c.want.UnquotedMaxBytes == nil) ||
				(got.UnquotedMaxBytes != nil && *got.UnquotedMaxBytes != *c.want.UnquotedMaxBytes) {
				t.Errorf("ParseSettings(%s) = %+v, %v; want %+v", c.raw, got, err, c.want)
			}
			continue
		}
		for _, field := range c.fields {
			found := false
			for _, e := range unwrap(err) {
				var fe *addon.FieldError
				if errors.As(e, &fe) && fe.Field == field {
					found = true
				}
			}
			if !found {
				t.Errorf("ParseSettings(%s) error %v, want a field error on %s", c.raw, err, field)
			}
		}
	}
}

func unwrap(err error) []error {
	if j, ok := err.(interface{ Unwrap() []error }); ok {
		return j.Unwrap()
	}
	return []error{err}
}

// Apply enables with the settings, a bad one enables nothing; Stop leaves
// the recording on (a shutdown or an error must keep the floor), the
// manifest's Removed hook stops it; the hooks erase and count through the
// core.
func TestLifecycleAndHooks(t *testing.T) {
	f := &fakeHistory{}
	a, _ := started(t, f)
	if len(f.calls) != 0 {
		t.Fatalf("Start called %v: the recording starts in Apply, with the stored settings", f.calls)
	}
	if err := a.Apply(t.Context(), json.RawMessage(`{"retentionDays":90,"unquotedMaxBytes":2000000000}`)); err != nil {
		t.Fatal(err)
	}
	if err := a.Apply(t.Context(), json.RawMessage(`{"retentionDays":0}`)); err == nil {
		t.Fatal("Apply took a retention of 0 days")
	}
	want := addon.HistorySettings{Retention: 90 * 24 * time.Hour, UnquotedMaxBytes: 2_000_000_000}
	if len(f.enabled) != 1 || f.enabled[0] != want {
		t.Fatalf("Enable got %+v, want once %+v", f.enabled, want)
	}
	if err := a.Validate(t.Context(), json.RawMessage(`{"retentionDays":400}`)); err == nil {
		t.Error("Validate took 400 days")
	}
	if err := a.Stop(t.Context()); err != nil || f.disabled != 0 {
		t.Fatalf("Stop: %v, Disable called %d times, want 0", err, f.disabled)
	}
	if err := a.Apply(t.Context(), json.RawMessage(`{}`)); !errors.Is(err, addon.ErrStopped) {
		t.Errorf("Apply once stopped: %v, want ErrStopped", err)
	}
	m := a.Manifest()
	if err := m.Removed(t.Context(), fakeHost{hist: f}); err != nil || f.disabled != 1 {
		t.Fatalf("Removed hook: %v, Disable called %d times, want 1", err, f.disabled)
	}
	if m.ID != ID || len(m.Tables) != 0 || a.Migrations() != nil || m.Idle.Tasks != 0 {
		t.Errorf("manifest %+v: no table, no migration, no task", m)
	}
	if err := m.Erase(t.Context(), fakeHost{hist: f}); err != nil || f.erased != 1 {
		t.Fatalf("Erase hook: %v, History.Erase called %d times", err, f.erased)
	}
	counts, err := m.EraseImpact(t.Context(), fakeHost{hist: f})
	if err != nil || len(counts) != 2 || counts[0] != (addon.Count{Key: "addon_history_impact_versions", N: 1234}) ||
		counts[1] != (addon.Count{Key: "addon_history_impact_bytes", N: 8_200_000_000}) {
		t.Fatalf("EraseImpact = %+v, %v", counts, err)
	}
	f.err = errors.New("locked")
	if err := m.Erase(t.Context(), fakeHost{hist: f}); err == nil {
		t.Error("the Erase hook hid the core's error")
	}
}
