package api

import (
	"net/http"
	"testing"
)

// The quota of a group and of a team space (#274 through #272's hooks,
// admin_teams_quota.go).

func TestAdminGroupQuota(t *testing.T) {
	u := newUploadEnv(t)
	admin := withCookie(u.adminC)

	// Created with a quota: it becomes the default of its member.
	rec := u.do(http.MethodPost, groupsPath, map[string]any{
		"name": "IT", "memberIds": []int64{u.alex.ID}, "quota": map[string]any{"bytes": 50},
	}, admin)
	wantStatus(t, rec, http.StatusCreated)
	g := decodeJSONBody[groupJSON](t, rec)
	if g.Quota.Bytes == nil || *g.Quota.Bytes != 50 || g.Quota.Unlimited {
		t.Fatalf("created quota = %+v", g.Quota)
	}
	if q := meQuota(t, u.testEnv, u.alexC); !limitIs(q, 50) || q.Source != "group" || q.GroupID == nil || *q.GroupID != g.ID {
		t.Fatalf("member's quota = %+v", q)
	}

	// Changed to unlimited; a PATCH without `quota` keeps it.
	wantStatus(t, u.do(http.MethodPatch, idPath(groupsPath, g.ID), map[string]any{"quota": map[string]any{"unlimited": true}}, admin), http.StatusOK)
	wantStatus(t, u.do(http.MethodPatch, idPath(groupsPath, g.ID), map[string]any{"name": "IT2"}, admin), http.StatusOK)
	if q := meQuota(t, u.testEnv, u.alexC); !limitIs(q, -1) || q.Source != "group" {
		t.Fatalf("unlimited group: %+v", q)
	}

	// Refused values change nothing, the name included (one transaction).
	for _, c := range []struct {
		quota any
		field string
	}{
		{map[string]any{"bytes": 10, "unlimited": true}, "quota.unlimited"},
		{map[string]any{"bytes": 1.5}, "quota.bytes"},
		{map[string]any{"size": 10}, "quota"},
		{"lots", "quota"},
	} {
		got := wantError(t, u.do(http.MethodPatch, idPath(groupsPath, g.ID), map[string]any{"name": "Other", "quota": c.quota}, admin),
			http.StatusUnprocessableEntity, "validation")
		if got.Fields[c.field] != "invalid" {
			t.Errorf("%v: fields = %v, want %s", c.quota, got.Fields, c.field)
		}
	}
	if n := u.count(`SELECT count(*) FROM groups WHERE id = ? AND name = 'IT2' AND quota_unlimited = 1 AND quota_bytes IS NULL`, g.ID); n != 1 {
		t.Error("a refused quota changed the group")
	}

	// Taken back: the member has no quota.
	wantStatus(t, u.do(http.MethodPatch, idPath(groupsPath, g.ID), map[string]any{"quota": map[string]any{}}, admin), http.StatusOK)
	if q := meQuota(t, u.testEnv, u.alexC); !limitIs(q, -1) || q.Source != "none" {
		t.Fatalf("group without quota: %+v", q)
	}
}

func TestAdminTeamSpaceQuota(t *testing.T) {
	u := newUploadEnv(t)
	admin := withCookie(u.adminC)

	rec := u.do(http.MethodPost, tspacePath, map[string]any{"name": "Compta", "access": []any{}, "quota": map[string]any{"bytes": 100}}, admin)
	wantStatus(t, rec, http.StatusCreated)
	sp := decodeJSONBody[teamSpaceJSON](t, rec)
	e := sp.EffectiveQuota
	if sp.Quota.Bytes == nil || *sp.Quota.Bytes != 100 || e == nil || !limitIs(*e, 100) || e.Source != "own" || e.State != "ok" {
		t.Fatalf("created = %+v, effective %+v", sp.Quota, e)
	}
	// The quota that uploads read is the one saved.
	if n := u.count(`SELECT count(*) FROM spaces WHERE id = ? AND quota_bytes = 100`, sp.ID); n != 1 {
		t.Error("quota not stored")
	}

	// `unlimited` is not a team space's setting; nothing changes.
	got := wantError(t, u.do(http.MethodPatch, idPath(tspacePath, sp.ID), map[string]any{"quota": map[string]any{"unlimited": true}}, admin),
		http.StatusUnprocessableEntity, "validation")
	if got.Fields["quota.unlimited"] != "invalid" {
		t.Errorf("fields = %v", got.Fields)
	}

	// No bytes: no limit, never the server's default for a person.
	wantStatus(t, u.do(http.MethodPatch, "/api/v1/admin/quotas", map[string]any{"defaultBytes": 70}, admin), http.StatusOK)
	rec = u.do(http.MethodPatch, idPath(tspacePath, sp.ID), map[string]any{"quota": map[string]any{}}, admin)
	wantStatus(t, rec, http.StatusOK)
	e = decodeJSONBody[teamSpaceJSON](t, rec).EffectiveQuota
	if e == nil || !limitIs(*e, -1) || e.Source != "none" {
		t.Fatalf("space without quota = %+v", e)
	}
}

func TestAdminTeamSpaceQuotaModeAndAlert(t *testing.T) {
	u := newUploadEnv(t)
	admin := withCookie(u.adminC)
	sp := decodeJSONBody[teamSpaceJSON](t, u.do(http.MethodPost, tspacePath, map[string]any{"name": "RH", "access": []any{}}, admin))

	patch := func(q map[string]any) *effectiveQuotaJSON {
		t.Helper()
		rec := u.do(http.MethodPatch, idPath(tspacePath, sp.ID), map[string]any{"quota": q}, admin)
		wantStatus(t, rec, http.StatusOK)
		return decodeJSONBody[teamSpaceJSON](t, rec).EffectiveQuota
	}
	// A limit of 0 with nothing in it: full when blocking, alert when warning.
	if e := patch(map[string]any{"bytes": 0}); e.State != "full" || e.FullMode != "block" || e.AlertPercent != 90 {
		t.Errorf("block = %+v", e)
	}
	if e := patch(map[string]any{"bytes": 0, "fullMode": "warn", "alertPercent": 40}); e.State != "alert" || e.FullMode != "warn" || e.AlertPercent != 40 {
		t.Errorf("warn = %+v", e)
	}
	// Without their own, the alert and the mode are the server's.
	wantStatus(t, u.do(http.MethodPatch, "/api/v1/admin/quotas", map[string]any{"alertPercent": 60, "fullMode": "warn"}, admin), http.StatusOK)
	if e := patch(map[string]any{"bytes": 1000}); e.AlertPercent != 60 || e.FullMode != "warn" || e.State != "ok" {
		t.Errorf("server's = %+v", e)
	}
	for _, q := range []map[string]any{{"alertPercent": 0}, {"alertPercent": 101}, {"fullMode": "stop"}} {
		wantError(t, u.do(http.MethodPatch, idPath(tspacePath, sp.ID), map[string]any{"quota": q}, admin), http.StatusUnprocessableEntity, "validation")
	}
	if n := u.count(`SELECT count(*) FROM spaces WHERE id = ? AND quota_bytes = 1000 AND quota_alert_percent IS NULL AND quota_full_mode IS NULL`, sp.ID); n != 1 {
		t.Error("a refused mode or threshold changed the space")
	}

	// The same for a group: its member gets its alert and its mode.
	rec := u.do(http.MethodPost, groupsPath, map[string]any{
		"name": "IT", "memberIds": []int64{u.alex.ID}, "quota": map[string]any{"bytes": 50, "alertPercent": 75, "fullMode": "block"},
	}, admin)
	wantStatus(t, rec, http.StatusCreated)
	if q := meQuota(t, u.testEnv, u.alexC); q.AlertPercent != 75 || q.FullMode != "block" || !limitIs(q, 50) {
		t.Errorf("member's quota = %+v", q)
	}
}
