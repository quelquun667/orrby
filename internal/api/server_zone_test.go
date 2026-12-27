package api

import (
	"bufio"
	"bytes"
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

const startZoneMsg = "server time zone"

// At start, the stored zone is put in effect and logged once at Info; a
// name this version refuses runs as the machine's zone, with a Warn, and
// the start goes on.
func TestApplyServerZoneAtStart(t *testing.T) {
	resetZone(t)
	paris := machineAt(t, serverzone.Sources{TZSet: true, TZ: "Europe/Paris"})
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
				if _, err := database.Exec(`INSERT INTO settings (key, value) VALUES (?, ?)`, serverzone.SettingKey, c.stored); err != nil {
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
			if err := database.QueryRow(`SELECT count(*) FROM settings WHERE key = ? AND value = ?`, serverzone.SettingKey, c.stored).Scan(&n); err != nil {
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
