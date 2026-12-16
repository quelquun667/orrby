package reminders

import (
	"bytes"
	"net/http"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
)

// TestTextAndETagOfOneRead (#76): a reminder written between the read of a
// list and the read of its texts goes with its new text and its new ETag,
// never the new text with the old ETag; one deleted in between is left
// out. The next token sends both again: the change, and the deletion. A
// reminder of the web (its text generated) pairs them too.
func TestTextAndETagOfOneRead(t *testing.T) {
	e := newEnv(t)
	a := readCorpus(t, "apple-reminder-advanced.ics")
	e.mustPut(alex, "a.ics", a)
	e.mustPut(alex, "b.ics", readCorpus(t, "thunderbird-todo-subtask.ics"))
	e.mustPut(alex, "c.ics", readCorpus(t, "tasksorg-recurring-todo.ics"))
	var web reminderJSON
	e.must(alex, http.MethodPost, "/reminders", `{"title":"Pain"}`, http.StatusCreated, &web)
	var webHref string
	if err := e.db.QueryRowContext(t.Context(), `SELECT href FROM a_reminders_reminders WHERE id = ?`, web.ID).Scan(&webHref); err != nil {
		t.Fatal(err)
	}
	// Of another length, so that the size tells the two texts apart.
	changed := bytes.Replace(a, []byte("SUMMARY:Arroser les "), []byte("SUMMARY:Arroser toutes les "), 1)
	var newETag string
	beforeTexts = func() {
		beforeTexts = nil // once
		newETag = e.mustPut(alex, "a.ics", changed).ETag
		if err := e.a.Delete(t.Context(), alex, "reminders", "b.ics", nil); err != nil {
			t.Fatal(err)
		}
		e.must(alex, http.MethodPatch, "/reminders/"+web.ID, `{"title":"Pain complet"}`, http.StatusOK, nil)
		// c.ics named otherwise in between, as a move gives it another name.
		if _, err := e.db.ExecContext(t.Context(), `UPDATE a_reminders_reminders SET href = 'moved.ics' WHERE href = 'c.ics'`); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { beforeTexts = nil })
	changes := func(tok string) (map[string]addon.SyncChange, string) {
		out := map[string]addon.SyncChange{}
		next, err := e.a.Changes(t.Context(), alex, "reminders", tok, true, func(c addon.SyncChange) error {
			if c.Gone {
				out[c.Href] = c
			} else {
				out[c.Item.Href] = c
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return out, next
	}
	got, tok := changes("")
	if c, ok := got["a.ics"]; !ok || !bytes.Equal(c.Item.Data, changed) || c.Item.ETag != newETag {
		t.Errorf("a.ics changed between the reads: found %v, ETag %q, want the new text with %q", ok, c.Item.ETag, newETag)
	} else if c.Item.Size != int64(len(changed)) {
		t.Errorf("a.ics changed between the reads: size %d, want the new text's %d", c.Item.Size, len(changed))
	}
	if len(got) != 2 {
		t.Errorf("%d items sent, want a.ics and the web's", len(got))
	}
	if _, ok := got["c.ics"]; ok {
		t.Error("c.ics renamed between the reads is sent under its old name")
	}
	if _, ok := got["b.ics"]; ok {
		t.Error("b.ics deleted between the reads is sent")
	}
	webItem, _ := e.get(alex, webHref)
	if c := got[webHref]; c.Item.ETag != webItem.ETag || !bytes.Equal(c.Item.Data, webItem.Data) ||
		!bytes.Contains(c.Item.Data, []byte("SUMMARY:Pain complet")) {
		t.Errorf("the web's reminder: ETag %q text\n%s\nwant %q", c.Item.ETag, c.Item.Data, webItem.ETag)
	}
	again, _ := changes(tok)
	if c := again["a.ics"]; c.Gone || c.Item.ETag != newETag || !bytes.Equal(c.Item.Data, changed) ||
		c.Item.Size != int64(len(changed)) {
		t.Errorf("next token: a.ics = %q", c.Item.ETag)
	}
	if c, ok := again["b.ics"]; !ok || !c.Gone {
		t.Errorf("next token: b.ics deleted is not said gone: %v %+v", ok, c)
	}

	// A multiget pairs them the same way.
	changed2 := bytes.Replace(changed, []byte("SUMMARY:Arroser toutes les "), []byte("SUMMARY:Arroser nos "), 1)
	beforeTexts = func() {
		beforeTexts = nil
		newETag = e.mustPut(alex, "a.ics", changed2).ETag
	}
	if it, ok := e.get(alex, "a.ics"); !ok || !bytes.Equal(it.Data, changed2) || it.ETag != newETag ||
		it.Size != int64(len(changed2)) {
		t.Errorf("multiget: ETag %q, want the new text with %q", it.ETag, newETag)
	}
}
