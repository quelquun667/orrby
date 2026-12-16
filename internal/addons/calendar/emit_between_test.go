package calendar

import (
	"bytes"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
)

// TestTextAndETagOfOneRead (#76): an event written between the read of a
// list and the read of its texts goes with its new text and its new ETag,
// never the new text with the old ETag; one deleted in between is left out.
// The next token sends both again: the change, and the deletion.
func TestTextAndETagOfOneRead(t *testing.T) {
	e := newEnv(t)
	files := corpus(t)
	a, b := files["count-weekly.ics"], files["floating.ics"]
	if _, err := e.put("a.ics", a, addon.SyncPut{}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.put("b.ics", b, addon.SyncPut{}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.put("c.ics", files["apple-birthday.ics"], addon.SyncPut{}); err != nil {
		t.Fatal(err)
	}
	changed := bytes.Replace(a, []byte("\r\nSUMMARY:"), []byte("\r\nSUMMARY:Changé "), 1)
	var newETag string
	hook := func() {
		beforeTexts = nil // once
		res, err := e.put("a.ics", changed, addon.SyncPut{})
		if err != nil {
			t.Fatal(err)
		}
		newETag = res.ETag
		if err := e.a.Delete(t.Context(), alex, "events", "b.ics", nil); err != nil {
			t.Fatal(err)
		}
		// c.ics named otherwise in between, as a move gives it another name.
		if _, err := e.db.ExecContext(t.Context(), `UPDATE a_calendar_events SET href = 'moved.ics' WHERE href = 'c.ics'`); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { beforeTexts = nil })
	changes := func(tok string) (map[string]addon.SyncChange, string) {
		out := map[string]addon.SyncChange{}
		next, err := e.a.Changes(t.Context(), alex, "events", tok, true, func(c addon.SyncChange) error {
			out[c.Href] = c
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return out, next
	}
	beforeTexts = hook
	got, tok := changes("")
	if c, ok := got["a.ics"]; !ok || !bytes.Equal(c.Item.Data, changed) || c.Item.ETag != newETag {
		t.Errorf("a.ics changed between the reads: found %v, ETag %q, want the new text with %q", ok, c.Item.ETag, newETag)
	} else if c.Item.Size != int64(len(changed)) {
		t.Errorf("a.ics changed between the reads: size %d, want the new text's %d", c.Item.Size, len(changed))
	}
	if len(got) != 1 {
		t.Errorf("%d items sent, want a.ics alone", len(got))
	}
	if _, ok := got["c.ics"]; ok {
		t.Error("c.ics renamed between the reads is sent under its old name")
	}
	if c, ok := got["b.ics"]; ok {
		t.Errorf("b.ics deleted between the reads is sent: %+v", c.Item.ETag)
	}
	again, _ := changes(tok)
	if c := again["a.ics"]; c.Gone || c.Item.ETag != newETag || !bytes.Equal(c.Item.Data, changed) ||
		c.Item.Size != int64(len(changed)) {
		t.Errorf("next token: a.ics = %+v", c.Item.ETag)
	}
	if c, ok := again["b.ics"]; !ok || !c.Gone {
		t.Errorf("next token: b.ics deleted is not said gone: %v %+v", ok, c)
	}

	// A multiget pairs them the same way.
	changed2 := bytes.Replace(changed, []byte("SUMMARY:Changé "), []byte("SUMMARY:Rechangé "), 1)
	beforeTexts = func() {
		beforeTexts = nil
		res, err := e.put("a.ics", changed2, addon.SyncPut{})
		if err != nil {
			t.Fatal(err)
		}
		newETag = res.ETag
	}
	var it addon.SyncItem
	if err := e.a.Get(t.Context(), alex, "events", []string{"a.ics"}, true, func(x addon.SyncItem) error {
		it = x
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(it.Data, changed2) || it.ETag != newETag || it.Size != int64(len(changed2)) {
		t.Errorf("multiget: ETag %q, want the new text with %q", it.ETag, newETag)
	}
}
