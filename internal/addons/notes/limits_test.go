package notes

import (
	"net/http"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
)

// seed adds n empty notes of one owner, each with a recorded text size of
// bytes (the ceilings read body_bytes, not the text).
func (e *env) seed(owner addon.UserID, n int, bytes int64) {
	e.t.Helper()
	if _, err := e.db.ExecContext(e.t.Context(), `WITH RECURSIVE seq(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM seq WHERE i < ?)
		INSERT INTO a_notes_notes (id, owner_id, body_bytes, created_at, updated_at)
		SELECT 1000000 + i + ?, ?, ?, 0, 0 FROM seq`, n, int64(owner)*100000000, int64(owner), bytes); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) errorCode(who addon.UserID, method, target, body string, want int) string {
	e.t.Helper()
	var out struct {
		Error struct{ Code string } `json:"error"`
	}
	e.must(who, method, target, body, want, &out)
	return out.Error.Code
}

// An account holds at most MaxNotesPerAccount notes: the last one that fits
// is made, the next is refused with a clear code, another account is not
// touched, and deleting a note makes room again.
func TestNoteCountCeiling(t *testing.T) {
	e := newEnv(t)
	e.seed(alex, MaxNotesPerAccount-1, 0)
	last := e.note(alex, `{"title":"la dernière"}`)
	if code := e.errorCode(alex, http.MethodPost, "/notes", `{"title":"de trop"}`, http.StatusConflict); code != "notes_too_many_notes" {
		t.Errorf("code = %q", code)
	}
	e.note(camille, `{"title":"une autre personne"}`)
	e.must(alex, http.MethodDelete, "/notes/"+last.ID, "", http.StatusNoContent, nil)
	e.note(alex, `{"title":"de nouveau de la place"}`)
}

// The text of an account is bounded by the sum of its bodies, on creation
// and on a change that makes a note grow; a change that does not grow it
// still works at the ceiling.
func TestNoteBytesCeiling(t *testing.T) {
	e := newEnv(t)
	small := e.note(alex, `{"body":"abc"}`)
	e.seed(alex, 1, MaxBytesPerAccount-3-MaxBody)
	// 3 + (256 MiB - 3 - 1 MiB) + 1 MiB = the ceiling, to the byte.
	full := e.note(alex, `{"body":"`+strings.Repeat("x", MaxBody)+`"}`)
	if code := e.errorCode(alex, http.MethodPost, "/notes", `{"body":"y"}`, http.StatusConflict); code != "notes_too_much_text" {
		t.Errorf("create over the ceiling: code = %q", code)
	}
	// A note with no text is still a note: the count is the other ceiling.
	e.note(alex, `{"title":"sans texte"}`)
	// Growing a note by one byte is refused, and leaves it as it was.
	if code := e.errorCode(alex, http.MethodPatch, "/notes/"+small.ID, `{"body":"abcd"}`, http.StatusConflict); code != "notes_too_much_text" {
		t.Errorf("grow over the ceiling: code = %q", code)
	}
	var got apiNote
	e.must(alex, http.MethodGet, "/notes/"+small.ID, "", http.StatusOK, &got)
	if *got.Body != "abc" {
		t.Errorf("body after the refusal = %q", *got.Body)
	}
	// What does not grow passes at the ceiling: same size, a title, a
	// shorter text.
	e.must(alex, http.MethodPatch, "/notes/"+small.ID, `{"body":"xyz","title":"t"}`, http.StatusOK, nil)
	e.must(alex, http.MethodPatch, "/notes/"+small.ID, `{"body":"x"}`, http.StatusOK, nil)
	e.must(alex, http.MethodPatch, "/notes/"+full.ID, `{"pinned":true}`, http.StatusOK, nil)
	// The room freed by cutting down is usable again, to the byte.
	e.must(alex, http.MethodPatch, "/notes/"+small.ID, `{"body":"xyz"}`, http.StatusOK, nil)
	e.must(alex, http.MethodPatch, "/notes/"+small.ID, `{"body":"xyzw"}`, http.StatusConflict, nil)
	// Another account has its own ceiling.
	e.note(camille, `{"body":"hello"}`)
}

// A write that makes the data grow is refused when the disk is short of
// room (Host.RequireRoom), on creation and on a change that grows a note;
// one that does not grow works.
func TestNotesRefuseWhenTheDiskIsFull(t *testing.T) {
	e := newEnv(t)
	n := e.note(alex, `{"body":"abcdef"}`)
	room := int64(2 << 10)
	e.h.FreeRoom = &room
	if code := e.errorCode(alex, http.MethodPost, "/notes", `{"title":"x"}`, http.StatusInsufficientStorage); code != "notes_disk_full" {
		t.Errorf("create: code = %q", code)
	}
	if code := e.errorCode(alex, http.MethodPatch, "/notes/"+n.ID, `{"body":"`+strings.Repeat("x", 3<<10)+`"}`, http.StatusInsufficientStorage); code != "notes_disk_full" {
		t.Errorf("grow: code = %q", code)
	}
	// Growing within the room, shrinking and pinning pass.
	e.must(alex, http.MethodPatch, "/notes/"+n.ID, `{"body":"`+strings.Repeat("x", 1<<10)+`"}`, http.StatusOK, nil)
	e.must(alex, http.MethodPatch, "/notes/"+n.ID, `{"body":"x","pinned":true}`, http.StatusOK, nil)
	if got := e.countRows(`SELECT count(*) FROM a_notes_notes WHERE owner_id = ?`, int64(alex)); got != 1 {
		t.Errorf("notes after the refusals = %d, want 1", got)
	}
	room = 1 << 30
	e.note(alex, `{"title":"y"}`)
}
