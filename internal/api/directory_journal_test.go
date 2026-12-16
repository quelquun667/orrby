package api

import (
	"net/http"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
)

// "Link" is its own line in the journal, with the directory's name and the
// local account, not a bare user.update.
func TestDirectoryLinkIsJournaledAsALink(t *testing.T) {
	e, admin := newDirEnv(t, &fakeDirectory{verify: dirOK("g-lou", "lou", true)})
	e.createUser(admin, "sam", false)
	e.exec(`INSERT INTO directory_conflicts (kind, source, external_id, wanted_name, local_id, found_at)
		SELECT 'user', 'ldap', 'g-sam', 'sam', id, 1 FROM users WHERE username = 'sam'`)
	id := e.count(`SELECT id FROM directory_conflicts`)
	wantStatus(t, e.do(http.MethodPost, "/api/v1/admin/directory/conflicts/"+dirItoa(id)+"/link", map[string]any{}, withCookie(admin)),
		http.StatusNoContent)
	if e.count(`SELECT count(*) FROM audit_log WHERE action = 'directory.conflict_linked' AND target_label = 'sam'
		AND actor_name = 'admin' AND json_extract(details, '$.name') = 'sam'`) != 1 {
		t.Error("the link is not in the journal as directory.conflict_linked")
	}
	if e.count(`SELECT count(*) FROM audit_log WHERE action = 'user.update' AND target_label = 'sam'`) != 0 {
		t.Error("the link is still a bare user.update")
	}
}

// A sync run by hand is written with the report's counts, and only them. A
// held sync applied nothing: its line says held, with no counts, even when the
// report carries the preview of what it would do (1.11.0).
func TestDirectorySyncRunIsJournaledWithItsCounts(t *testing.T) {
	e, _ := newDirEnv(t, &fakeDirectory{verify: dirOK("g-lou", "lou", true)})
	record := func(rep addon.SyncReport) {
		t.Helper()
		if err := e.srv.DirectoryLayer().RecordAdminAction(t.Context(),
			addon.DirectoryEvent{Action: addon.DirectorySyncRun, Report: &rep}); err != nil {
			t.Fatal(err)
		}
	}
	record(addon.SyncReport{Created: 3, Updated: 2, Disabled: 1, GroupsUpdated: 4})
	if e.count(`SELECT count(*) FROM audit_log WHERE action = 'directory.sync_run'
		AND json_extract(details, '$.created') = 3 AND json_extract(details, '$.updated') = 2
		AND json_extract(details, '$.disabled') = 1 AND json_extract(details, '$.groups_updated') = 4
		AND json_extract(details, '$.held') = 0 AND json_extract(details, '$.missing') = 0`) != 1 {
		t.Error("the sync is not in the journal with its counts")
	}
	record(addon.SyncReport{Created: 5, Conflicts: 2, GroupsCreated: 1, Held: true, HeldFor: []string{"would disable lou"}})
	if e.count(`SELECT count(*) FROM audit_log WHERE action = 'directory.sync_run'
		AND json_extract(details, '$.held') = 1 AND json_extract(details, '$.created') = 0
		AND json_extract(details, '$.conflicts') = 0 AND json_extract(details, '$.groups_created') = 0`) != 1 {
		t.Error("the held sync is not in the journal as held, with no counts")
	}
	if e.count(`SELECT count(*) FROM audit_log WHERE action = 'directory.sync_run' AND details LIKE '%would disable%'`) != 0 {
		t.Error("the journal holds the report's lists")
	}
}
