package api

import "testing"

// moveBeforeSwitch: no move, a move before its switch, a move switched,
// a closed move; an error of the database is told to the caller.
func TestMoveBeforeSwitch(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	if _, ok, err := e.srv.moveBeforeSwitch(ctx); ok || err != nil {
		t.Fatalf("no move: %v, %v", ok, err)
	}
	e.exec(`INSERT INTO storage_move (id, state, source_kind, target_kind, started_at, updated_at) VALUES (1, 'copying', 'local', 's3', 1, 1)`)
	if m, ok, err := e.srv.moveBeforeSwitch(ctx); !ok || err != nil || m.ID != 1 {
		t.Fatalf("copying: %+v, %v, %v", m, ok, err)
	}
	for _, state := range []string{"paused", "catching_up", "freezing", "awaiting_approval", "failed", "cancelling"} {
		e.exec(`UPDATE storage_move SET state = ? WHERE id = 1`, state)
		if _, ok, err := e.srv.moveBeforeSwitch(ctx); !ok || err != nil {
			t.Errorf("%s: %v, %v; want a move before its switch", state, ok, err)
		}
	}
	for _, state := range []string{"switched", "old_deleting", "old_deleted"} {
		e.exec(`UPDATE storage_move SET state = ? WHERE id = 1`, state)
		if _, ok, err := e.srv.moveBeforeSwitch(ctx); ok || err != nil {
			t.Errorf("%s: %v, %v; want none before its switch", state, ok, err)
		}
	}
	e.exec(`DROP TABLE storage_move_problems`)
	e.exec(`DROP TABLE storage_move_keys`)
	e.exec(`DROP TABLE storage_move`)
	if _, ok, err := e.srv.moveBeforeSwitch(ctx); !ok || err == nil {
		t.Errorf("a database error: %v, %v; want the error, and ok true (as if a move were open)", ok, err)
	}

	// The signatures the WRITES work of 1.10.0 fills (provisional bodies):
	// they exist and compile.
	_ = e.srv.historyCapFor(ctx, "local")
	_ = e.srv.uploads.reservedBytes()
	_, _ = e.srv.history.PrunedAtCap(ctx, 0)
}
