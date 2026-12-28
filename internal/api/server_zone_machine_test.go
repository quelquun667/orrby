package api

import (
	"bytes"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/serverzone"
)

// A server not installed yet (no setup_done) started again on another machine
// zone says nothing: no administrator exists to read it, and the setup is yet
// to come. The key is written all the same.
func TestMachineChangeBeforeSetupIsSilent(t *testing.T) {
	database := migratedDB(t)
	resetZone(t)
	if done, err := isSetupDone(t.Context(), store.New(database)); err != nil || done {
		t.Fatalf("setup done %v, %v", done, err)
	}
	logs := machineStarts(t, database, machineIn(t, "UTC"), machineIn(t, "Europe/Paris"))
	if got := machineAudits(t, database); len(got) != 0 {
		t.Errorf("a server not installed audits a change of the machine's zone: %v", got)
	}
	if n := len(logLines(t, logs, machineMovedMsg)); n != 0 {
		t.Errorf("%d warnings before the setup", n)
	}
	if _, had, err := storedSetting(t.Context(), store.New(database), serverzone.MachineKey); err != nil || !had {
		t.Errorf("machine key written %v, %v", had, err)
	}
}

const machineMovedMsg = "server time zone: the machine's zone changed since the last start, so the server's times moved with it"

// machineIn is a machine whose zone is the IANA name given.
func machineIn(t *testing.T, name string) zoneEnv {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return zoneEnv{machine: serverzone.Machine{Name: name, Label: name, Source: serverzone.SourceLink, Loc: loc}}
}

// machineStarts runs a start of applyServerZone on database for each env, with
// one log, and returns it.
func machineStarts(t *testing.T, database *sql.DB, envs ...zoneEnv) *bytes.Buffer {
	t.Helper()
	logger, buf := zoneLogs()
	for _, env := range envs {
		if err := applyServerZone(t.Context(), database, logger, env); err != nil {
			t.Fatalf("start: %v", err)
		}
	}
	return buf
}

// machineAudits counts the audit entries that tell the machine's zone changed.
func machineAudits(t *testing.T, database *sql.DB) []string {
	t.Helper()
	rows, err := database.QueryContext(t.Context(), `SELECT details FROM audit_log WHERE action = ? AND details LIKE ? ORDER BY id`,
		fmt.Sprint(audit.SettingUpdate), "%"+serverzone.MachineKey+"%")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			t.Fatal(err)
		}
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func storedMachine(t *testing.T, database *sql.DB) string {
	t.Helper()
	var v string
	if err := database.QueryRowContext(t.Context(), `SELECT value FROM settings WHERE key = ?`, serverzone.MachineKey).Scan(&v); err != nil && err != sql.ErrNoRows {
		t.Fatal(err)
	}
	return v
}

// installedDB is a migrated database of a server whose setup is done.
func installedDB(t *testing.T) *sql.DB {
	t.Helper()
	database := migratedDB(t)
	if _, err := database.ExecContext(t.Context(), `INSERT INTO settings (key, value) VALUES ('setup_done', 'true')`); err != nil {
		t.Fatal(err)
	}
	return database
}

// The net of the "machine" mode: a start that finds the machine's zone other
// than the last start's tells it in the logs (Warn) and in the audit log.
func TestMachineZoneChangeAtStart(t *testing.T) {
	resetZone(t)
	paris, tokyo := machineIn(t, "Europe/Paris"), machineIn(t, "Asia/Tokyo")
	for _, c := range []struct {
		name    string
		stored  string // the key server_time_zone, "" for the key missing (follows the machine)
		starts  []zoneEnv
		wantKey string
		warns   int
	}{
		{"first start writes the key and says nothing", "", []zoneEnv{paris}, "Europe/Paris", 0},
		{"same machine says nothing", "", []zoneEnv{paris, paris}, "Europe/Paris", 0},
		{"machine changed warns and audits", "", []zoneEnv{paris, tokyo}, "Asia/Tokyo", 1},
		{"changed back warns again", "", []zoneEnv{paris, tokyo, paris}, "Europe/Paris", 2},
		{"a named zone says nothing", "Asia/Kolkata", []zoneEnv{paris, tokyo}, "Asia/Tokyo", 0},
		{"machine set by name", "machine", []zoneEnv{paris, tokyo}, "Asia/Tokyo", 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			database := installedDB(t)
			if c.stored != "" {
				if _, err := database.ExecContext(t.Context(), `INSERT INTO settings (key, value) VALUES (?, ?)`, serverzone.SettingKey, c.stored); err != nil {
					t.Fatal(err)
				}
			}
			buf := machineStarts(t, database, c.starts...)
			if got := storedMachine(t, database); got != c.wantKey {
				t.Errorf("key %q, want %q", got, c.wantKey)
			}
			lines := logLines(t, buf, machineMovedMsg)
			if len(lines) != c.warns {
				t.Fatalf("%d warnings, want %d; log:\n%s", len(lines), c.warns, buf)
			}
			if got := machineAudits(t, database); len(got) != c.warns {
				t.Errorf("%d audit entries, want %d: %v", len(got), c.warns, got)
			}
			if c.warns > 0 {
				last := lines[len(lines)-1]
				if last["level"] != "WARN" || last["to"] != c.wantKey {
					t.Errorf("warning %v, want WARN to %q", last, c.wantKey)
				}
			}
		})
	}
}

// The audit entry says which zone to which, and no actor did it.
func TestMachineZoneChangeAuditDetails(t *testing.T) {
	resetZone(t)
	database := installedDB(t)
	machineStarts(t, database, machineIn(t, "Europe/Paris"), machineIn(t, "Asia/Tokyo"))
	got := machineAudits(t, database)
	if len(got) != 1 {
		t.Fatalf("audit entries %v", got)
	}
	for _, want := range []string{`"old":"Europe/Paris"`, `"new":"Asia/Tokyo"`, `"setting":"server_time_zone_machine"`} {
		if !bytes.Contains([]byte(got[0]), []byte(want)) {
			t.Errorf("details %s lack %s", got[0], want)
		}
	}
	var actor sql.NullInt64
	if err := database.QueryRowContext(t.Context(), `SELECT actor_id FROM audit_log WHERE details LIKE ?`, "%"+serverzone.MachineKey+"%").Scan(&actor); err != nil {
		t.Fatal(err)
	}
	if actor.Valid && actor.Int64 != 0 {
		t.Errorf("actor %d, want none", actor.Int64)
	}
}
