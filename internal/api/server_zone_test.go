package api

import (
	"bufio"
	"bytes"
	"database/sql"
	"encoding/json"
	"log/slog"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/serverzone"
)

// zoneLogs is a log that writes its lines' time in the server's zone, as
// cmd/orrby's handler does.
func zoneLogs() (*slog.Logger, *bytes.Buffer) {
	var buf bytes.Buffer
	return slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
		if len(groups) == 0 && a.Key == slog.TimeKey && a.Value.Kind() == slog.KindTime {
			a.Value = slog.TimeValue(a.Value.Time().In(serverzone.Current()))
		}
		return a
	}})), &buf
}

// logLines are the lines of buf whose msg is msg.
func logLines(t *testing.T, buf *bytes.Buffer, msg string) []map[string]any {
	t.Helper()
	var out []map[string]any
	sc := bufio.NewScanner(bytes.NewReader(buf.Bytes()))
	for sc.Scan() {
		var line map[string]any
		if err := json.Unmarshal(sc.Bytes(), &line); err != nil {
			t.Fatalf("log line %q: %v", sc.Text(), err)
		}
		if line["msg"] == msg {
			out = append(out, line)
		}
	}
	return out
}

// oneLine is the only line of buf whose msg is msg, at level.
func oneLine(t *testing.T, buf *bytes.Buffer, msg, level string) map[string]any {
	t.Helper()
	lines := logLines(t, buf, msg)
	if len(lines) != 1 {
		t.Fatalf("%d lines %q, want 1; log:\n%s", len(lines), msg, buf)
	}
	if lines[0]["level"] != level {
		t.Errorf("%q at %v, want %s", msg, lines[0]["level"], level)
	}
	return lines[0]
}

// resetZone puts the server's zone back to time.Local after the test.
func resetZone(t *testing.T) {
	t.Helper()
	t.Cleanup(func() { serverzone.Set(nil) })
}

func machineAt(t *testing.T, src serverzone.Sources) serverzone.Machine {
	t.Helper()
	return serverzone.MachineOf(src, time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC))
}

// envAt is a start's view of a machine whose sources are src.
func envAt(t *testing.T, src serverzone.Sources) zoneEnv {
	t.Helper()
	return zoneEnv{machine: machineAt(t, src), tzSet: src.TZSet, tz: src.TZ}
}

// storedZone is the key server_time_zone, and whether it is there.
func storedZone(t *testing.T, database *sql.DB) (string, bool) {
	t.Helper()
	var v string
	err := database.QueryRowContext(t.Context(), `SELECT value FROM settings WHERE key = ?`, serverzone.SettingKey).Scan(&v)
	if err == sql.ErrNoRows {
		return "", false
	}
	if err != nil {
		t.Fatal(err)
	}
	return v, true
}

// startOnce runs a start's applyServerZone and returns its Info line.
func startOnce(t *testing.T, database *sql.DB, env zoneEnv) map[string]any {
	t.Helper()
	logger, buf := zoneLogs()
	if err := applyServerZone(t.Context(), database, logger, env); err != nil {
		t.Fatalf("start: %v", err)
	}
	return oneLine(t, buf, startZoneMsg, "INFO")
}

// binaryInParis is a binary on a system whose /etc/localtime links to Paris.
func binaryInParis(t *testing.T) zoneEnv {
	t.Helper()
	paris, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Fatal(err)
	}
	return zoneEnv{machine: serverzone.Machine{Name: "Europe/Paris", Label: "Europe/Paris", Source: serverzone.SourceLink, Loc: paris}}
}

const startZoneMsg = "server time zone"

// A server installed before the setting (setup_done there, the key
// missing: a database the 1.14.0 wrote) notes, at its first start, the
// value that keeps the time it had; once: a later start reads it, whatever
// TZ says then. A server not yet installed notes nothing.
func TestServerZoneNotedOnce(t *testing.T) {
	resetZone(t)
	tokyo := envAt(t, serverzone.Sources{TZSet: true, TZ: "Asia/Tokyo"})
	for _, c := range []struct {
		name      string
		installed bool
		env       zoneEnv
		want      string // the key after the first start, "" for none
		wantZone  string
		laterZone string // the zone of a second start under TZ=Asia/Tokyo
	}{
		{"docker without a mount", true, envAt(t, serverzone.Sources{}), "UTC", "UTC", "UTC"},
		{"TZ=Europe/Paris", true, envAt(t, serverzone.Sources{TZSet: true, TZ: "Europe/Paris"}), "Europe/Paris", "Europe/Paris", "Europe/Paris"},
		{"a binary in Paris", true, binaryInParis(t), "machine", "Europe/Paris", "Asia/Tokyo"},
		{"TZ not a zone", true, envAt(t, serverzone.Sources{TZSet: true, TZ: "Mars/Base"}), "UTC", "UTC", "UTC"},
		{"not installed", false, envAt(t, serverzone.Sources{TZSet: true, TZ: "Europe/Paris"}), "", "Europe/Paris", "Asia/Tokyo"},
	} {
		t.Run(c.name, func(t *testing.T) {
			database := migratedDB(t)
			if c.installed {
				if _, err := database.ExecContext(t.Context(), `INSERT INTO settings (key, value) VALUES ('setup_done', 'true')`); err != nil {
					t.Fatal(err)
				}
			}
			line := startOnce(t, database, c.env)
			got, ok := storedZone(t, database)
			if got != c.want || ok != (c.want != "") {
				t.Errorf("key %q (there %v), want %q", got, ok, c.want)
			}
			if z := serverzone.Current().String(); z != c.wantZone {
				t.Errorf("zone in effect %q, want %q", z, c.wantZone)
			}
			if line["noted"] != (c.want != "") {
				t.Errorf("start line %v, want noted %v", line, c.want != "")
			}
			// Noted once: the second start reads the key, notes nothing.
			line = startOnce(t, database, tokyo)
			if again, _ := storedZone(t, database); again != got {
				t.Errorf("second start: key %q, want %q", again, got)
			}
			if z := serverzone.Current().String(); z != c.laterZone || line["noted"] != false {
				t.Errorf("second start: zone %q, line %v; want %q, not noted", z, line, c.laterZone)
			}
		})
	}
}

// A new installation notes "machine" at the end of the setup; a start
// before the setup notes nothing, a start after it keeps "machine" even on
// Docker without a mount.
func TestSetupNotesTheMachineZone(t *testing.T) {
	resetZone(t)
	e := newEnv(t)
	if line := startOnce(t, e.db, envAt(t, serverzone.Sources{})); line["noted"] != false {
		t.Errorf("start before the setup: %v", line)
	}
	if v, ok := storedZone(t, e.db); ok {
		t.Fatalf("before the setup: key %q", v)
	}
	e.setupAdmin()
	if v, _ := storedZone(t, e.db); v != serverzone.FollowMachine {
		t.Fatalf("after the setup: key %q, want machine", v)
	}
	if line := startOnce(t, e.db, envAt(t, serverzone.Sources{})); line["noted"] != false || line["value"] != "machine" {
		t.Errorf("start after the setup: %v", line)
	}
	if v, _ := storedZone(t, e.db); v != serverzone.FollowMachine {
		t.Errorf("after a start: key %q, want machine", v)
	}
}

// A database the 1.14.0 wrote: setup done by the 1.14.0's own route, so
// every key it writes, without server_time_zone (no 1.14.0 database is
// kept in testdata, so the setup of this version minus the key). Its first
// start notes the value; a restore by the setup reaches the same start, as
// Orrby restarts and runs ApplyServerZone on the restored database.
func TestServerZoneOfA1140Database(t *testing.T) {
	resetZone(t)
	e := newEnv(t)
	e.setupAdmin()
	if _, err := e.db.ExecContext(t.Context(), `DELETE FROM settings WHERE key = ?`, serverzone.SettingKey); err != nil {
		t.Fatal(err)
	}
	line := startOnce(t, e.db, envAt(t, serverzone.Sources{TZSet: true, TZ: "America/New_York"}))
	if v, _ := storedZone(t, e.db); v != "America/New_York" || line["noted"] != true || line["source"] != "setting" {
		t.Errorf("key %q, line %v; want America/New_York noted", v, line)
	}
	if z := serverzone.Current().String(); z != "America/New_York" {
		t.Errorf("zone in effect %q", z)
	}
}

// At start, the stored zone is put in effect and logged once at Info; a
// name this version refuses runs as the machine's zone, with a Warn, and
// the start goes on.
func TestApplyServerZoneAtStart(t *testing.T) {
	resetZone(t)
	paris := envAt(t, serverzone.Sources{TZSet: true, TZ: "Europe/Paris"})
	for _, c := range []struct {
		name, stored                 string
		has                          bool
		wantZone, wantValue, wantSrc string
		refused                      bool
	}{
		{"no key", "", false, "Europe/Paris", "machine", "tz", false},
		{"machine", "machine", true, "Europe/Paris", "machine", "tz", false},
		{"a name", "Asia/Kolkata", true, "Asia/Kolkata", "Asia/Kolkata", "setting", false},
		{"utc", "UTC", true, "UTC", "UTC", "setting", false},
		{"a name removed", "Mars/Olympus_Mons", true, "Europe/Paris", "machine", "tz", true},
		{"local", "Local", true, "Europe/Paris", "machine", "tz", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			database := migratedDB(t)
			if c.has {
				if _, err := database.ExecContext(t.Context(), `INSERT INTO settings (key, value) VALUES (?, ?)`, serverzone.SettingKey, c.stored); err != nil {
					t.Fatal(err)
				}
			}
			serverzone.Set(time.UTC)
			logger, buf := zoneLogs()
			if err := applyServerZone(t.Context(), database, logger, paris); err != nil {
				t.Fatalf("start: %v", err)
			}
			if got := serverzone.Current().String(); got != c.wantZone {
				t.Errorf("zone in effect %q, want %q", got, c.wantZone)
			}
			line := oneLine(t, buf, startZoneMsg, "INFO")
			if line["value"] != c.wantValue || line["label"] != c.wantZone || line["source"] != c.wantSrc {
				t.Errorf("start line %v, want value %s, label %s, source %s", line, c.wantValue, c.wantZone, c.wantSrc)
			}
			warns := logLines(t, buf, "server time zone: the stored zone is not one this version accepts, so Orrby follows the machine's zone")
			if c.refused != (len(warns) == 1) || (c.refused && (warns[0]["level"] != "WARN" || warns[0]["stored"] != c.stored)) {
				t.Errorf("warning lines %v, refused %v", warns, c.refused)
			}
			// Nothing is written: a refused name stays, for a later version.
			var n int
			if err := database.QueryRowContext(t.Context(), `SELECT count(*) FROM settings WHERE key = ? AND value = ?`, serverzone.SettingKey, c.stored).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if want := map[bool]int{true: 1, false: 0}[c.has]; n != want {
				t.Errorf("%d rows of the stored value, want %d", n, want)
			}
		})
	}
}

func TestAtStartPure(t *testing.T) {
	utc := machineAt(t, serverzone.Sources{})
	b := serverzone.AtStart(serverzone.Stored{Value: "Mars/Olympus_Mons", HasValue: true}, utc)
	if b.Value != "machine" || b.Refused != "Mars/Olympus_Mons" || b.Loc != time.UTC || b.Source != "none" {
		t.Errorf("refused name: %+v", b)
	}
	b = serverzone.AtStart(serverzone.Stored{Value: "America/New_York", HasValue: true}, utc)
	if b.Value != "America/New_York" || b.Refused != "" || b.Loc.String() != "America/New_York" || b.Label != "America/New_York" {
		t.Errorf("a name: %+v", b)
	}
}
