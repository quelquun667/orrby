package history

import (
	"strings"
	"testing"
	"time"
)

const idG3 = "00000000-0000-4000-8000-000000000030"

// A file created open in A, then hidden (narrowed) at 2000, then deleted
// for good at 3000. Had it survived, sam would not see it today (hidden):
// a node deleted for good is judged by its last line (the study, section
// 6), at every date.
func TestGoneJudgedByLastLine(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	f.exec(
		line(idG3, 2, 1200, "create", idA, "secret.txt", false, "ks3", false, false),
		line(idG3, 2, 2000, "move", idA, "secret.txt", false, "ks3", false, true),
		line(idG3, 2, 3000, "gone", idA, "secret.txt", false, "", false, true),
	)
	got, err := f.r.Children(ctx, samID, 2, idA, at(1500))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(names(got.Items), "secret") {
		t.Errorf("Children shows a node hidden before its deletion: %s", names(got.Items))
	}
	act, err := f.r.Activity(ctx, samID, 2, idA, time.Time{}, time.Time{}, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range act.Changes {
		if c.At.Unix() == 1200 {
			t.Errorf("Activity counts the creation of a node hidden before its deletion: %+v", c)
		}
	}
}

// N, live today at the root, was inside G3 at 1500. G3 was hidden from sam
// at 2000, then deleted for good: G3 is judged by its last line, so what N
// held at 1500 is not shown to sam.
func TestGoneFolderOfChainJudgedByLastLine(t *testing.T) {
	f := newFixture(t)
	f.exec(
		line(idG3, 2, 1100, "create", "", "Old", true, "", false, false),
		line(idG3, 2, 2000, "move", "", "Old", true, "", false, true),
		line(idG3, 2, 3000, "gone", "", "Old", true, "", false, true),
		line(idN, 2, 1150, "create", idG3, "N", true, "", false, false),
		line(idU, 2, 1300, "create", idN, "inner.txt", false, "ki", false, false),
		line(idU, 2, 2400, "gone", idN, "inner.txt", false, "", false, false),
	)
	got, err := f.r.Children(t.Context(), samID, 2, idN, at(1500))
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Items) != 0 {
		t.Errorf("Children shows what a folder hidden before its deletion held: %s", names(got.Items))
	}
}
