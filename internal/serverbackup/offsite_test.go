package serverbackup

import (
	"math/rand/v2"
	"slices"
	"testing"
	"time"
)

// day0 is the date of the oldest archive of these tests.
var day0 = time.Date(2026, 11, 1, 3, 0, 0, 0, time.UTC)

// archivesFor returns n archives, one per day from day0, of size 100+i.
func archivesFor(n int) []ArchiveEntry {
	out := make([]ArchiveEntry, n)
	for i := range n {
		out[i] = ArchiveEntry{Name: FileName(day0.AddDate(0, 0, i)), Size: int64(100 + i)}
	}
	return out
}

// nameOn is the archive of day i.
func nameOn(i int) string { return FileName(day0.AddDate(0, 0, i)) }

// namesOn is the archives of days from down to to, newest first.
func namesOn(from, to int) []string {
	var out []string
	for i := from; i >= to; i-- {
		out = append(out, nameOn(i))
	}
	return out
}

// applyPlan is the bucket after the plan ran: the removals gone, the sent
// names at the folder's size.
func applyPlan(folder, bucket []ArchiveEntry, p OffsitePlan) []ArchiveEntry {
	folderSize := map[string]int64{}
	for _, e := range folder {
		if _, ok := folderSize[e.Name]; !ok {
			folderSize[e.Name] = e.Size
		}
	}
	var out []ArchiveEntry
	for _, e := range bucket {
		if slices.Contains(p.Remove, e.Name) || slices.Contains(p.Send, e.Name) {
			continue
		}
		out = append(out, e)
	}
	for _, n := range p.Send {
		out = append(out, ArchiveEntry{n, folderSize[n]})
	}
	return out
}

func emptyPlan(p OffsitePlan) bool { return len(p.Send) == 0 && len(p.Remove) == 0 }

// TestPlanOffsiteFolderKeepsMore: a folder of 30 and a bucket keeping 14:
// the 14 newest are sent, newest first, none of the 16 older; the next plan
// on the bucket obtained does nothing.
func TestPlanOffsiteFolderKeepsMore(t *testing.T) {
	t.Parallel()
	folder := archivesFor(30)
	p := PlanOffsite(folder, nil, 14)
	if want := namesOn(29, 16); !slices.Equal(p.Send, want) || !slices.Equal(p.Target, want) {
		t.Fatalf("Send %v, Target %v; want %v", p.Send, p.Target, want)
	}
	if len(p.Remove) != 0 {
		t.Errorf("Remove = %v, want none", p.Remove)
	}
	if next := PlanOffsite(folder, applyPlan(folder, nil, p), 14); !emptyPlan(next) {
		t.Errorf("second plan = %+v, want nothing to do", next)
	}
}

// TestPlanOffsiteBucketKeepsMore: a folder of 7 (its rotation keeps 7), a
// bucket of 30 with keep 30: the older archives of the bucket stay.
func TestPlanOffsiteBucketKeepsMore(t *testing.T) {
	t.Parallel()
	all := archivesFor(30)
	folder := all[23:]
	bucket := all[:29] // the newest is not sent yet
	p := PlanOffsite(folder, bucket, 30)
	if !slices.Equal(p.Send, []string{nameOn(29)}) || len(p.Remove) != 0 {
		t.Fatalf("plan = %+v; want only the newest sent", p)
	}
	// One more backup: the folder rotates out day 23, the bucket keeps 30.
	next := append(append([]ArchiveEntry{}, all[24:]...), ArchiveEntry{nameOn(30), 130})
	p = PlanOffsite(next, applyPlan(folder, bucket, p), 30)
	if !slices.Equal(p.Send, []string{nameOn(30)}) || !slices.Equal(p.Remove, []string{nameOn(0)}) {
		t.Errorf("plan = %+v; want day 30 sent and only day 0 removed", p)
	}
}

// TestPlanOffsiteFutureNameInBucket: with keep 1, a name "from the future"
// in the bucket (the clock went back) does not keep the newest of the
// folder out: it is sent, the future one removed.
func TestPlanOffsiteFutureNameInBucket(t *testing.T) {
	t.Parallel()
	folder := []ArchiveEntry{{nameOn(3), 10}}
	bucket := []ArchiveEntry{{nameOn(400), 99}, {nameOn(2), 9}}
	p := PlanOffsite(folder, bucket, 1)
	want := OffsitePlan{Target: []string{nameOn(3)}, Send: []string{nameOn(3)}, Remove: []string{nameOn(400), nameOn(2)}}
	if !slices.Equal(p.Target, want.Target) || !slices.Equal(p.Send, want.Send) || !slices.Equal(p.Remove, want.Remove) {
		t.Errorf("plan = %+v, want %+v", p, want)
	}
	// keep 2: the future one stays beside it.
	p = PlanOffsite(folder, bucket, 2)
	if !slices.Equal(p.Target, []string{nameOn(400), nameOn(3)}) || !slices.Equal(p.Remove, []string{nameOn(2)}) {
		t.Errorf("keep 2: plan = %+v", p)
	}
}

// TestPlanOffsiteSizes: a name of the folder with another size in the
// bucket is sent again; a name the folder does not have, whatever its
// size, is kept as it is.
func TestPlanOffsiteSizes(t *testing.T) {
	t.Parallel()
	folder := []ArchiveEntry{{nameOn(5), 50}, {nameOn(4), 40}}
	bucket := []ArchiveEntry{{nameOn(5), 49}, {nameOn(4), 40}, {nameOn(3), 1}}
	p := PlanOffsite(folder, bucket, 3)
	if !slices.Equal(p.Send, []string{nameOn(5)}) || len(p.Remove) != 0 {
		t.Errorf("plan = %+v; want day 5 sent again, nothing removed", p)
	}
}

// TestPlanOffsiteOddLists: names repeated, names ParseName refuses (a name
// by hand, a path, a leftover), empty lists, a keep below 1.
func TestPlanOffsiteOddLists(t *testing.T) {
	t.Parallel()
	odd := []ArchiveEntry{
		{"manual.orrby", 5}, {"orrby-backup-20261301T000000Z.orrby", 5}, {"dir/" + nameOn(9), 5},
		{nameOn(9) + ".tmp", 5}, {"", 0}, {"." + nameOn(9), 5},
	}
	if p := PlanOffsite(nil, nil, 14); !emptyPlan(p) || len(p.Target) != 0 {
		t.Errorf("empty lists: %+v", p)
	}
	if p := PlanOffsite(odd, odd, 1); !emptyPlan(p) || len(p.Target) != 0 {
		t.Errorf("only odd names: %+v; want them ignored on both sides", p)
	}
	folder := append([]ArchiveEntry{{nameOn(2), 20}, {nameOn(2), 21}, {nameOn(1), 10}}, odd...)
	bucket := append([]ArchiveEntry{{nameOn(1), 10}, {nameOn(1), 10}, {nameOn(0), 1}, {nameOn(0), 1}}, odd...)
	p := PlanOffsite(folder, bucket, 0) // counts as 1
	if !slices.Equal(p.Target, []string{nameOn(2)}) || !slices.Equal(p.Send, []string{nameOn(2)}) ||
		!slices.Equal(p.Remove, []string{nameOn(1), nameOn(0)}) {
		t.Errorf("plan = %+v; want day 2 sent once, days 1 and 0 removed once", p)
	}
	// An empty folder: the bucket keeps its keep newest, nothing is sent.
	p = PlanOffsite(nil, archivesFor(5), 2)
	if len(p.Send) != 0 || !slices.Equal(p.Remove, namesOn(2, 0)) {
		t.Errorf("empty folder: %+v", p)
	}
}

// TestPlanOffsiteProperties: on lists drawn at random (fixed seed), no name
// is both sent and removed, every sent name is in the folder and in Target,
// every removed one in the bucket and not in Target, Target holds the
// newest of the folder and at most keep names, and the plan applied once
// leaves a second plan with nothing to do.
func TestPlanOffsiteProperties(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewPCG(54, 2026)) //nolint:gosec // a fixed sequence for the test
	draw := func(n int) []ArchiveEntry {
		var out []ArchiveEntry
		for range rng.IntN(n) {
			day := rng.IntN(60)
			out = append(out, ArchiveEntry{nameOn(day), int64(100 + day + rng.IntN(2))})
			if rng.IntN(10) == 0 {
				out = append(out, ArchiveEntry{"other-" + nameOn(day), 1})
			}
		}
		return out
	}
	for i := range 2000 {
		folder, bucket, keep := draw(20), draw(40), rng.IntN(20)
		p := PlanOffsite(folder, bucket, keep)
		has := func(list []ArchiveEntry, n string) bool {
			return slices.ContainsFunc(list, func(e ArchiveEntry) bool { return e.Name == n })
		}
		for _, n := range p.Send {
			if slices.Contains(p.Remove, n) || !slices.Contains(p.Target, n) || !has(folder, n) {
				t.Fatalf("case %d: %s sent but removed, outside Target or not in the folder: %+v", i, n, p)
			}
		}
		for _, n := range p.Remove {
			if slices.Contains(p.Target, n) || !has(bucket, n) {
				t.Fatalf("case %d: %s removed but in Target or not in the bucket: %+v", i, n, p)
			}
		}
		if len(p.Target) > max(keep, 1) {
			t.Fatalf("case %d: %d names in Target for keep %d", i, len(p.Target), keep)
		}
		if newest := newestOf(folder); newest != "" && !slices.Contains(p.Target, newest) {
			t.Fatalf("case %d: the newest of the folder %s is not in Target %v", i, newest, p.Target)
		}
		if next := PlanOffsite(folder, applyPlan(folder, bucket, p), keep); !emptyPlan(next) {
			t.Fatalf("case %d: second plan %+v after %+v", i, next, p)
		}
	}
}

func newestOf(list []ArchiveEntry) string {
	newest, at := "", time.Time{}
	for _, e := range list {
		if t, ok := ParseName(e.Name); ok && t.After(at) {
			newest, at = e.Name, t
		}
	}
	return newest
}

// TestPlanOffsiteWrittenFromThePast: the clock went back, so the folder
// holds a name "from the future" beside the backup just written. With keep
// 1, the one just written is still in Target and sent; the future one is
// not removed from the bucket, and nothing is sent and removed at once.
func TestPlanOffsiteWrittenFromThePast(t *testing.T) {
	t.Parallel()
	future, today := nameOn(400), nameOn(3)
	folder := []ArchiveEntry{{future, 99}, {today, 10}}
	bucket := []ArchiveEntry{{future, 99}, {nameOn(2), 9}}
	p := PlanOffsiteWith(folder, bucket, 1, today)
	if !slices.Equal(p.Target, []string{future, today}) || !slices.Equal(p.Send, []string{today}) ||
		!slices.Equal(p.Remove, []string{nameOn(2)}) {
		t.Errorf("plan = %+v; want %s sent, %s kept", p, today, future)
	}
	// Without the name written, the future one alone is kept: what the
	// copies of the other triggers do.
	if p := PlanOffsite(folder, bucket, 1); len(p.Send) != 0 {
		t.Errorf("plan without written = %+v", p)
	}
	// A name written that the folder no longer has, or the newest itself,
	// changes nothing.
	for _, w := range []string{nameOn(1), future} {
		if p := PlanOffsiteWith(folder, bucket, 1, w); !slices.Equal(p.Target, []string{future}) {
			t.Errorf("written %s: plan = %+v", w, p)
		}
	}
	// keep 3: the protected names take their places, one more goes in.
	folder = append(folder, ArchiveEntry{nameOn(1), 8})
	if p := PlanOffsiteWith(folder, bucket, 3, today); !slices.Equal(p.Target, []string{future, today, nameOn(2)}) {
		t.Errorf("keep 3: plan = %+v", p)
	}
}
