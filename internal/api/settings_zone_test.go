package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/serverzone"
)

// lockedBuffer is a log buffer the server's goroutines may share.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

// copied is what was logged so far.
func (b *lockedBuffer) copied() *bytes.Buffer {
	b.mu.Lock()
	defer b.mu.Unlock()
	return bytes.NewBuffer(slices.Clone(b.buf.Bytes()))
}

// zoneEnvWithLogs is a test server whose log writes its lines' time in the
// server's zone (zoneLogs), set up, with its admin's cookie.
func zoneEnvWithLogs(t *testing.T) (*testEnv, *http.Cookie, *lockedBuffer) {
	t.Helper()
	resetZone(t)
	logs := &lockedBuffer{}
	logger := slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
		if len(groups) == 0 && a.Key == slog.TimeKey && a.Value.Kind() == slog.KindTime {
			a.Value = slog.TimeValue(a.Value.Time().In(serverzone.Current()))
		}
		return a
	}}))
	e := newEnv(t, func(o *Options) { o.Logger = logger })
	return e, e.setupAdmin(), logs
}

// zoneAudits are the details of the audit entries of the zone setting.
func (e *testEnv) zoneAudits() []map[string]any {
	e.t.Helper()
	rows, err := e.db.QueryContext(e.t.Context(), `SELECT details FROM audit_log WHERE action = ? AND details LIKE ? ORDER BY id`,
		fmt.Sprint(audit.SettingUpdate), `%"setting":"`+serverzone.SettingKey+`"%`)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []map[string]any
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			e.t.Fatal(err)
		}
		var d map[string]any
		if err := json.Unmarshal([]byte(raw), &d); err != nil {
			e.t.Fatalf("details %q: %v", raw, err)
		}
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		e.t.Fatal(err)
	}
	return out
}

const zoneChangedMsg = "server time zone changed"

// GET sends the zone setting, the machine's zone and the names accepted.
func TestAdminSettingsServerZoneGet(t *testing.T) {
	e, admin, _ := zoneEnvWithLogs(t)
	rec := e.do(http.MethodGet, "/api/v1/admin/settings", nil, withCookie(admin))
	wantStatus(t, rec, http.StatusOK)
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	if string(raw["timeZone"]) != `"machine"` {
		t.Errorf("timeZone %s, want \"machine\" after a new setup", raw["timeZone"])
	}
	var m map[string]any
	if err := json.Unmarshal(raw["timeZoneMachine"], &m); err != nil || m["label"] == "" || m["source"] == nil {
		t.Errorf("timeZoneMachine %s (%v)", raw["timeZoneMachine"], err)
	}
	var names []string
	if err := json.Unmarshal(raw["timeZones"], &names); err != nil {
		t.Fatal(err)
	}
	if len(names) < 300 || !slices.IsSorted(names) || !slices.Contains(names, "UTC") ||
		!slices.Contains(names, "Europe/Paris") || slices.Contains(names, "Local") || slices.Contains(names, "machine") ||
		slices.Contains(names, "Etc/GMT+12") || slices.Contains(names, "Etc/GMT-14") {
		t.Errorf("timeZones: %d names, sorted %v", len(names), slices.IsSorted(names))
	}
	// A stored name this version does not accept reads as "machine".
	if _, err := e.db.ExecContext(t.Context(), `UPDATE settings SET value = 'Mars/Olympus_Mons' WHERE key = ?`, serverzone.SettingKey); err != nil {
		t.Fatal(err)
	}
	if got := decodeAs[adminSettingsJSON](t, e.do(http.MethodGet, "/api/v1/admin/settings", nil, withCookie(admin))).TimeZone; got != "machine" {
		t.Errorf("a refused name reads as %q, want machine", got)
	}
}

// PATCH timeZone: written, audited, in effect at once and logged at Info;
// the next log line carries the new zone's offset.
func TestAdminSettingsServerZonePatch(t *testing.T) {
	e, admin, logs := zoneEnvWithLogs(t)
	serverzone.Set(time.UTC)
	rec := e.do(http.MethodPatch, "/api/v1/admin/settings", map[string]any{"timeZone": "Asia/Kolkata"}, withCookie(admin))
	wantStatus(t, rec, http.StatusOK)
	if got := decodeAs[adminSettingsJSON](t, rec).TimeZone; got != "Asia/Kolkata" {
		t.Errorf("answer timeZone %q", got)
	}
	if v, _ := storedZone(t, e.db); v != "Asia/Kolkata" {
		t.Errorf("key %q", v)
	}
	if z := serverzone.Current().String(); z != "Asia/Kolkata" {
		t.Errorf("zone in effect %q", z)
	}
	line := oneLine(t, logs.copied(), zoneChangedMsg, "INFO")
	if line["from"] != "machine" || line["to"] != "Asia/Kolkata" {
		t.Errorf("change line %v", line)
	}
	if a := e.zoneAudits(); len(a) != 1 || a[0]["old"] != "machine" || a[0]["new"] != "Asia/Kolkata" {
		t.Errorf("audit entries %v, want one machine -> Asia/Kolkata", a)
	}
	// The next line is written in the new zone: its offset is +05:30.
	e.srv.logger.Info("after the change")
	after := oneLine(t, logs.copied(), "after the change", "INFO")
	if ts, _ := after["time"].(string); !strings.HasSuffix(ts, "+05:30") {
		t.Errorf("next line's time %q, want the offset +05:30", ts)
	}

	// The same value: nothing is written, audited nor logged.
	rec = e.do(http.MethodPatch, "/api/v1/admin/settings", map[string]any{"timeZone": "Asia/Kolkata"}, withCookie(admin))
	wantStatus(t, rec, http.StatusOK)
	if n := len(logLines(t, logs.copied(), zoneChangedMsg)); n != 1 {
		t.Errorf("%d change lines after the same value, want 1", n)
	}
	if a := e.zoneAudits(); len(a) != 1 {
		t.Errorf("%d audit entries after the same value, want 1", len(a))
	}

	// Back to the machine's zone.
	rec = e.do(http.MethodPatch, "/api/v1/admin/settings", map[string]any{"timeZone": "machine"}, withCookie(admin))
	wantStatus(t, rec, http.StatusOK)
	if v, _ := storedZone(t, e.db); v != "machine" {
		t.Errorf("key %q, want machine", v)
	}
	if z, want := serverzone.Current(), serverzone.ThisMachine(time.Now()).Loc; z.String() != want.String() {
		t.Errorf("zone in effect %q, want the machine's %q", z, want)
	}
	if a := e.zoneAudits(); len(a) != 2 || a[1]["old"] != "Asia/Kolkata" || a[1]["new"] != "machine" {
		t.Errorf("audit entries %v", a)
	}
}

// PATCH refuses a name the server does not accept and the two read-only
// fields, as 422 naming the field; nothing changes.
func TestAdminSettingsServerZoneRefused(t *testing.T) {
	e, admin, logs := zoneEnvWithLogs(t)
	serverzone.Set(time.UTC)
	for _, c := range []struct {
		name  string
		body  string
		field string
	}{
		{"unknown name", `{"timeZone":"Mars/Olympus_Mons"}`, "timeZone"},
		{"empty", `{"timeZone":""}`, "timeZone"},
		{"Local", `{"timeZone":"Local"}`, "timeZone"},
		{"a path", `{"timeZone":"/usr/share/zoneinfo/Europe/Paris"}`, "timeZone"},
		{"a fixed offset, sign reversed", `{"timeZone":"Etc/GMT+12"}`, "timeZone"},
		{"a fixed offset, east", `{"timeZone":"Etc/GMT-14"}`, "timeZone"},
		{"null", `{"timeZone":null}`, "timeZone"},
		{"not a string", `{"timeZone":5}`, "timeZone"},
		{"timeZoneMachine", `{"timeZoneMachine":{"name":"Europe/Paris","label":"Europe/Paris","source":"tz","candidates":[]}}`, "timeZoneMachine"},
		{"timeZones", `{"timeZones":["UTC"],"timeZone":"Europe/Paris"}`, "timeZones"},
	} {
		t.Run(c.name, func(t *testing.T) {
			rec := e.do(http.MethodPatch, "/api/v1/admin/settings", json.RawMessage(c.body), withCookie(admin))
			d := wantError(t, rec, http.StatusUnprocessableEntity, "validation")
			if d.Fields[c.field] != "invalid" {
				t.Errorf("fields %v, want %s invalid", d.Fields, c.field)
			}
			if v, _ := storedZone(t, e.db); v != "machine" {
				t.Errorf("key %q, want machine", v)
			}
			if z := serverzone.Current(); z != time.UTC {
				t.Errorf("zone in effect %q", z)
			}
		})
	}
	if n := len(logLines(t, logs.copied(), zoneChangedMsg)); n != 0 || len(e.zoneAudits()) != 0 {
		t.Errorf("%d change lines, %d audit entries, want none", n, len(e.zoneAudits()))
	}
}

// The same value is the one stored, not the one in effect: a stored name this
// version refuses runs as the machine's zone, and a PATCH of "machine" rewrites
// the key, with its audit entry. A PATCH of the value stored is still a no-op.
func TestAdminSettingsServerZoneSameAsStored(t *testing.T) {
	e, admin, logs := zoneEnvWithLogs(t)
	if _, err := e.db.ExecContext(t.Context(), `UPDATE settings SET value = 'Mars/Olympus_Mons' WHERE key = ?`, serverzone.SettingKey); err != nil {
		t.Fatal(err)
	}
	rec := e.do(http.MethodPatch, "/api/v1/admin/settings", map[string]any{"timeZone": "machine"}, withCookie(admin))
	wantStatus(t, rec, http.StatusOK)
	if v, _ := storedZone(t, e.db); v != "machine" {
		t.Errorf("key %q, want machine rewritten over the refused name", v)
	}
	if a := e.zoneAudits(); len(a) != 1 || a[0]["old"] != "Mars/Olympus_Mons" || a[0]["new"] != "machine" {
		t.Errorf("audit entries %v, want one Mars/Olympus_Mons -> machine", a)
	}
	if n := len(logLines(t, logs.copied(), zoneChangedMsg)); n != 1 {
		t.Errorf("%d change lines, want 1", n)
	}
	// Now the stored value is machine: the same PATCH is a no-op.
	wantStatus(t, e.do(http.MethodPatch, "/api/v1/admin/settings", map[string]any{"timeZone": "machine"}, withCookie(admin)), http.StatusOK)
	if a := e.zoneAudits(); len(a) != 1 {
		t.Errorf("%d audit entries after the same value, want 1", len(a))
	}
}
