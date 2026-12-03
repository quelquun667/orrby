package api

import (
	"context"
	"testing"
	"time"
)

// The rows of the change feed older than the retention go, in several
// chunks; the newer ones and the one exactly at the limit stay.
func TestPurgeNodeChanges(t *testing.T) {
	f := newFilesTest(t)
	smallChunks(t, 3)
	now := f.clock
	add := func(node string, at time.Time) {
		f.exec(`INSERT INTO node_changes (node_id, space_id, kind, at) VALUES (?, 1, 'create', ?)`, node, at.Unix())
	}
	for range 7 {
		add("old", now.Add(-8*24*time.Hour))
	}
	add("limit", now.Add(-7*24*time.Hour))
	add("new", now.Add(-time.Hour))
	f.srv.PurgeNodeChanges(t.Context(), 7*24*time.Hour)
	if n := f.count(`SELECT count(*) FROM node_changes WHERE node_id = 'old'`); n != 0 {
		t.Errorf("%d old rows left", n)
	}
	if n := f.count(`SELECT count(*) FROM node_changes WHERE node_id IN ('limit', 'new')`); n != 2 {
		t.Errorf("%d of the 2 recent rows left", n)
	}

	// A cancelled context stops before deleting anything more.
	for range 4 {
		add("old", now.Add(-8*24*time.Hour))
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	f.srv.PurgeNodeChanges(ctx, 7*24*time.Hour)
	if n := f.count(`SELECT count(*) FROM node_changes WHERE node_id = 'old'`); n != 4 {
		t.Errorf("%d of 4 old rows left after a cancelled purge", n)
	}
}
