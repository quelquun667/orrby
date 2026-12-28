package api

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/serverzone"
)

// chosenKey reads serverzone.ChosenKey from the settings table.
func chosenKey(t *testing.T, database *sql.DB) (string, bool) {
	t.Helper()
	var v string
	err := database.QueryRowContext(t.Context(), `SELECT value FROM settings WHERE key = ?`, serverzone.ChosenKey).Scan(&v)
	if err == sql.ErrNoRows {
		return "", false
	}
	if err != nil {
		t.Fatal(err)
	}
	return v, true
}

// chosenAudits counts the audit entries of the key serverzone.ChosenKey.
func (e *testEnv) chosenAudits() int {
	e.t.Helper()
	var n int
	err := e.db.QueryRowContext(e.t.Context(), `SELECT COUNT(*) FROM audit_log WHERE details LIKE ?`,
		`%"setting":"`+serverzone.ChosenKey+`"%`).Scan(&n)
	if err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e *testEnv) chosenOf(admin *http.Cookie) bool {
	e.t.Helper()
	return decodeAs[adminSettingsJSON](e.t, e.do(http.MethodGet, "/api/v1/admin/settings", nil, withCookie(admin))).TimeZoneChosen
}

// Before any choice GET says timeZoneChosen is false, and neither the setup
// nor a start writes the key.
func TestServerZoneChosenFalseBeforeAnyChoice(t *testing.T) {
	e, admin, _ := zoneEnvWithLogs(t)
	rec := e.do(http.MethodGet, "/api/v1/admin/settings", nil, withCookie(admin))
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	if string(raw["timeZoneChosen"]) != "false" {
		t.Errorf("timeZoneChosen %s, want false", raw["timeZoneChosen"])
	}
	if _, ok := chosenKey(t, e.db); ok {
		t.Error("the setup wrote the key")
	}
	// A start of the server, on this installed database, writes nothing.
	startOnce(t, e.db, binaryInParis(t))
	if _, ok := chosenKey(t, e.db); ok {
		t.Error("a start wrote the key")
	}
	if e.chosenOf(admin) {
		t.Error("timeZoneChosen true after a start")
	}
}

// A PATCH that changes the value writes the key, with its audit entry.
func TestServerZoneChosenPatchChanges(t *testing.T) {
	e, admin, _ := zoneEnvWithLogs(t)
	serverzone.Set(time.UTC)
	rec := e.do(http.MethodPatch, "/api/v1/admin/settings", map[string]any{"timeZone": "Asia/Kolkata"}, withCookie(admin))
	wantStatus(t, rec, http.StatusOK)
	if !decodeAs[adminSettingsJSON](t, rec).TimeZoneChosen {
		t.Error("the answer of PATCH does not say timeZoneChosen")
	}
	if v, ok := chosenKey(t, e.db); !ok || v != "1" {
		t.Errorf("key %q (there: %v), want 1", v, ok)
	}
	if n := e.chosenAudits(); n != 1 {
		t.Errorf("%d audit entries of the key, want 1", n)
	}
	if !e.chosenOf(admin) {
		t.Error("GET: timeZoneChosen false")
	}
}

// A PATCH with the value already stored (the admin keeps the time) writes the
// key and its audit entry, but no change line, no zone audit, and does not put
// the zone in effect again.
func TestServerZoneChosenPatchSameValue(t *testing.T) {
	e, admin, logs := zoneEnvWithLogs(t)
	serverzone.Set(time.UTC)
	wantStatus(t, e.do(http.MethodPatch, "/api/v1/admin/settings", map[string]any{"timeZone": "machine"}, withCookie(admin)), http.StatusOK)
	if v, _ := storedZone(t, e.db); v != "machine" {
		t.Fatalf("key %q, want machine", v)
	}
	if v, ok := chosenKey(t, e.db); !ok || v != "1" {
		t.Errorf("key %q (there: %v), want 1 after keeping the same value", v, ok)
	}
	if n := len(logLines(t, logs.copied(), zoneChangedMsg)); n != 0 {
		t.Errorf("%d change lines, want none", n)
	}
	if a := e.zoneAudits(); len(a) != 0 {
		t.Errorf("zone audit entries %v, want none", a)
	}
	if n := e.chosenAudits(); n != 1 {
		t.Errorf("%d audit entries of the key, want 1", n)
	}
	if z := serverzone.Current(); z != time.UTC {
		t.Errorf("zone in effect %q: the same value put it in effect again", z)
	}
	// A second PATCH writes no second audit entry.
	wantStatus(t, e.do(http.MethodPatch, "/api/v1/admin/settings", map[string]any{"timeZone": "machine"}, withCookie(admin)), http.StatusOK)
	if n := e.chosenAudits(); n != 1 {
		t.Errorf("%d audit entries of the key after a second keep, want 1", n)
	}
}

// A refused PATCH does not write the key, and timeZoneChosen itself is
// read-only.
func TestServerZoneChosenRefused(t *testing.T) {
	e, admin, _ := zoneEnvWithLogs(t)
	for _, c := range []struct{ body, field string }{
		{`{"timeZone":"Mars/Olympus_Mons"}`, "timeZone"},
		{`{"timeZone":""}`, "timeZone"},
		{`{"timeZoneChosen":true}`, "timeZoneChosen"},
		{`{"timeZoneChosen":true,"timeZone":"Europe/Paris"}`, "timeZoneChosen"},
		{`{"timeZoneChosen":false}`, "timeZoneChosen"},
	} {
		rec := e.do(http.MethodPatch, "/api/v1/admin/settings", json.RawMessage(c.body), withCookie(admin))
		d := wantError(t, rec, http.StatusUnprocessableEntity, "validation")
		if d.Fields[c.field] != "invalid" {
			t.Errorf("%s: fields %v, want %s invalid", c.body, d.Fields, c.field)
		}
		if _, ok := chosenKey(t, e.db); ok {
			t.Errorf("%s: the key was written", c.body)
		}
	}
	if v, _ := storedZone(t, e.db); v != "machine" {
		t.Errorf("zone key %q, want machine", v)
	}
}

// A restart does not erase the key, nor write it when it was absent.
func TestServerZoneChosenSurvivesStart(t *testing.T) {
	e, admin, _ := zoneEnvWithLogs(t)
	wantStatus(t, e.do(http.MethodPatch, "/api/v1/admin/settings", map[string]any{"timeZone": "machine"}, withCookie(admin)), http.StatusOK)
	startOnce(t, e.db, binaryInParis(t))
	startOnce(t, e.db, binaryInParis(t))
	if v, ok := chosenKey(t, e.db); !ok || v != "1" {
		t.Errorf("key %q (there: %v) after two starts, want 1", v, ok)
	}
	if !e.chosenOf(admin) {
		t.Error("GET: timeZoneChosen false after a start")
	}
}
