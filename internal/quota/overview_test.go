package quota

import (
	"reflect"
	"testing"
)

func lim(n int64) *int64 { return &n }

func ids(es []Entry) []int64 {
	out := make([]int64, 0, len(es))
	for _, e := range es {
		out = append(out, e.ID)
	}
	return out
}

func TestRank(t *testing.T) {
	in := []Entry{
		{ID: 1, Name: "zoe", Used: 10},
		{ID: 2, Name: "Alex", Used: 50},
		{ID: 3, Name: "alex", Used: 10}, // ties with 1: by name, ignoring case
		{ID: 4, Name: "idle", Used: 0},  // takes no room: not listed
		{ID: 5, Name: "same", Used: 10},
		{ID: 6, Name: "same", Used: 10}, // same name: by id
	}
	before := append([]Entry(nil), in...)
	if got, want := ids(Rank(in, 10)), []int64{2, 3, 5, 6, 1}; !reflect.DeepEqual(got, want) {
		t.Errorf("Rank = %v, want %v", got, want)
	}
	if got, want := ids(Rank(in, 2)), []int64{2, 3}; !reflect.DeepEqual(got, want) {
		t.Errorf("Rank(2) = %v, want %v", got, want)
	}
	if got := Rank(in, 0); len(got) != 0 {
		t.Errorf("Rank(0) = %v", got)
	}
	if got := Rank(in, -3); len(got) != 0 {
		t.Errorf("Rank(-3) = %v", got)
	}
	if got := Rank(nil, 10); got == nil || len(got) != 0 {
		t.Errorf("Rank(nil) = %#v, want an empty list", got)
	}
	if !reflect.DeepEqual(in, before) {
		t.Error("Rank changed its input")
	}
}

func TestRankKeepsTheTenLargest(t *testing.T) {
	var in []Entry
	for i := int64(1); i <= 25; i++ {
		in = append(in, Entry{ID: i, Name: "p", Used: i})
	}
	got := Rank(in, OverviewTop)
	if len(got) != 10 || got[0].ID != 25 || got[9].ID != 16 {
		t.Errorf("Rank = %v", ids(got))
	}
}

func TestWatch(t *testing.T) {
	in := []Entry{
		{Kind: KindUser, ID: 1, Name: "ok", Used: 10, Limit: lim(100), State: StateOK},
		{Kind: KindUser, ID: 2, Name: "alert95", Used: 95, Limit: lim(100), State: StateAlert},
		{Kind: KindUser, ID: 3, Name: "alert91", Used: 91, Limit: lim(100), State: StateAlert},
		{Kind: KindSpace, ID: 4, Name: "full", Used: 100, Limit: lim(100), State: StateFull},
		{Kind: KindUser, ID: 5, Name: "over", Used: 150, Limit: lim(100), State: StateOver},
		{Kind: KindUser, ID: 6, Name: "nolimit", Used: 1000, State: StateAlert}, // no limit: nothing to watch
		{Kind: KindGroup, ID: 7, Name: "group", Used: 1000, Limit: lim(1), State: StateFull},
		{Kind: KindUser, ID: 8, Name: "blank", Used: 99, Limit: lim(100)},
		{Kind: KindUser, ID: 9, Name: "Full", Used: 100, Limit: lim(100), State: StateFull}, // ties with 4: by name, then id
		{Kind: KindUser, ID: 10, Name: "empty", Used: 0, Limit: lim(0), State: StateFull},   // a limit of 0 is full
	}
	// 100 % and more first (the fullest first), then the alerts (the fullest first).
	if got, want := ids(Watch(in)), []int64{10, 5, 4, 9, 2, 3}; !reflect.DeepEqual(got, want) {
		t.Errorf("Watch = %v, want %v", got, want)
	}
	if got := Watch(nil); len(got) != 0 {
		t.Errorf("Watch(nil) = %v", got)
	}
}

func TestWatchFollowsTheStateOfQuota(t *testing.T) {
	// The states come from Effective.State, which this pins to the list.
	e := Effective{Limit: lim(100), AlertPercent: 90, Mode: Block}
	var in []Entry
	for i, used := range []int64{0, 89, 90, 99, 100, 120} {
		in = append(in, Entry{Kind: KindUser, ID: int64(i + 1), Name: "p", Used: used, Limit: e.Limit, State: e.State(used)})
	}
	if got, want := ids(Watch(in)), []int64{6, 5, 4, 3}; !reflect.DeepEqual(got, want) {
		t.Errorf("Watch = %v, want %v", got, want)
	}
}

func TestGroupUsed(t *testing.T) {
	members := map[int64][]int64{
		1: {10, 20},
		2: {20, 30, 30}, // a person twice counts once
		3: {},
		4: {99}, // no bytes known: 0
	}
	used := map[int64]int64{10: 5, 20: 7, 30: 11}
	got := GroupUsed(members, used)
	want := map[int64]int64{1: 12, 2: 18, 4: 0}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("GroupUsed = %v, want %v", got, want)
	}
}
