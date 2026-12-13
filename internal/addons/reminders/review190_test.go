package reminders

import (
	"net/http"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addonshare"
)

// TestHomeZoneOwnerOnly: the zone of a list (home_tz) is a setting of the
// list: a person at Edit sends homeTz without changing it, the owner
// changes it.
func TestHomeZoneOwnerOnly(t *testing.T) {
	e := newEnv(t)
	def := e.legacyInfo(alex)
	e.share(def.ID, alex, user(camille, addonshare.Edit))
	var r remJSON
	e.must(camille, http.MethodPost, "/reminders", `{"title":"A","listId":"`+def.ID+`","homeTz":"Asia/Tokyo"}`, http.StatusCreated, &r)
	e.must(camille, http.MethodPatch, "/reminders/"+r.ID, `{"title":"B","homeTz":"Asia/Tokyo"}`, http.StatusOK, nil)
	if got := e.homeTZ(); got != "" {
		t.Fatalf("home_tz after an Edit sent homeTz = %q, want it unchanged", got)
	}
	e.must(alex, http.MethodPatch, "/reminders/"+r.ID, `{"title":"C","homeTz":"Asia/Tokyo"}`, http.StatusOK, nil)
	if got := e.homeTZ(); got != "Asia/Tokyo" {
		t.Fatalf("home_tz after the owner sent homeTz = %q, want Asia/Tokyo", got)
	}
}

// TestSharedCountHidden: the number of entries of a list's share is the
// owner's alone: a person at Read or Edit reads 0 (S6).
func TestSharedCountHidden(t *testing.T) {
	e := newEnv(t)
	club := e.newList(alex, "Club")
	find := func(who addon.UserID) listInfo {
		t.Helper()
		for _, l := range e.lists(who) {
			if l.ID == club.ID {
				return l
			}
		}
		t.Fatalf("no list %s for %d", club.ID, who)
		return listInfo{}
	}
	for _, level := range []addonshare.Level{addonshare.Read, addonshare.Edit} {
		e.share(club.ID, alex, user(camille, level))
		if l := find(camille); l.Shared != 0 || l.Level == "owner" {
			t.Fatalf("at %v: level %s, shared %d, want shared 0", level, l.Level, l.Shared)
		}
		if l := find(alex); l.Shared != 1 {
			t.Fatalf("as the owner (camille at %v): shared %d, want 1", level, l.Shared)
		}
	}
}

// TestMoveRefusals: a move the caller may not make answers as the Calendar
// and the contract: 422 listId other_owner to a list of another owner or one
// seen at Read; a list the caller does not see stays 404, as an unknown id
// (S2).
func TestMoveRefusals(t *testing.T) {
	e := newEnv(t)
	secret := e.newList(alex, "Secret")
	readOnly := e.newList(alex, "Autre")
	hidden := e.newList(alex, "Privée")
	mine := e.newList(camille, "Mienne")
	e.share(secret.ID, alex, user(camille, addonshare.Edit))
	e.share(readOnly.ID, alex, user(camille, addonshare.Read))
	r := e.add(camille, secret.ID, "Rapport")
	for _, to := range []string{readOnly.ID, mine.ID} {
		rec := e.do(camille, http.MethodPatch, "/reminders/"+r.ID, `{"listId":"`+to+`"}`)
		if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), `"listId":"other_owner"`) {
			t.Errorf("move to %s = %d %s, want 422 other_owner", to, rec.Code, rec.Body)
		}
	}
	for _, to := range []string{hidden.ID, "12345"} {
		e.expect(camille, http.MethodPatch, "/reminders/"+r.ID, `{"listId":"`+to+`"}`, http.StatusNotFound, "not_found")
	}
}
