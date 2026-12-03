package quota

import (
	"encoding/json"
	"maps"
	"testing"
)

func i64(v int64) *int64 { return &v }

func grp(id, bytes int64, mode Mode, alert int64) GroupSettings {
	g := GroupSettings{ID: id, Settings: Settings{Bytes: i64(bytes), Mode: mode}}
	if alert != 0 {
		g.AlertPercent = i64(alert)
	}
	return g
}

func limitOf(e Effective) int64 {
	if e.Limit == nil {
		return -1
	}
	return *e.Limit
}

func TestForPersonOrder(t *testing.T) {
	server := Defaults{DefaultBytes: i64(10), AlertPercent: 80, Mode: Block}
	groups := []GroupSettings{grp(1, 50, "", 0), grp(2, 70, "", 0)}
	cases := []struct {
		name   string
		own    Settings
		groups []GroupSettings
		d      Defaults
		limit  int64
		source Source
		group  int64
	}{
		{"own bytes beat groups", Settings{Bytes: i64(5)}, groups, server, 5, SourceOwn, 0},
		{"own zero is a limit", Settings{Bytes: i64(0)}, groups, server, 0, SourceOwn, 0},
		{"own unlimited beats groups and server", Settings{Unlimited: true}, groups, server, -1, SourceOwn, 0},
		{"largest group wins", Settings{}, groups, server, 70, SourceGroup, 2},
		{"group unlimited wins", Settings{}, append([]GroupSettings{{ID: 9, Settings: Settings{Unlimited: true}}}, groups...), server, -1, SourceGroup, 9},
		{"group without a limit is skipped", Settings{}, []GroupSettings{{ID: 3, Settings: Settings{Mode: Warn}}}, server, 10, SourceServer, 0},
		{"server default", Settings{}, nil, server, 10, SourceServer, 0},
		{"none", Settings{}, nil, Defaults{}, -1, SourceNone, 0},
		{"own alert alone sets no limit", Settings{AlertPercent: i64(50)}, nil, server, 10, SourceServer, 0},
	}
	for _, c := range cases {
		e := ForPerson(c.own, c.groups, c.d)
		if limitOf(e) != c.limit || e.Source != c.source || e.GroupID != c.group {
			t.Errorf("%s: got limit %d source %s group %d, want %d %s %d", c.name, limitOf(e), e.Source, e.GroupID, c.limit, c.source, c.group)
		}
	}
}

func TestForPersonAlertAndModeFromTheLimitsPlace(t *testing.T) {
	d := Defaults{AlertPercent: 80, Mode: Block}
	e := ForPerson(Settings{Bytes: i64(5), AlertPercent: i64(70), Mode: Warn}, nil, d)
	if e.AlertPercent != 70 || e.Mode != Warn {
		t.Errorf("own: %+v", e)
	}
	e = ForPerson(Settings{Bytes: i64(5)}, nil, d)
	if e.AlertPercent != 80 || e.Mode != Block {
		t.Errorf("own without alert: %+v, want the server's", e)
	}
	e = ForPerson(Settings{}, []GroupSettings{grp(1, 5, Warn, 60)}, d)
	if e.AlertPercent != 60 || e.Mode != Warn {
		t.Errorf("group: %+v", e)
	}
	// The own alert does not apply to a group's limit.
	e = ForPerson(Settings{AlertPercent: i64(30), Mode: Warn}, []GroupSettings{grp(1, 5, "", 0)}, d)
	if e.AlertPercent != 80 || e.Mode != Block {
		t.Errorf("group limit with own alert: %+v, want the server's", e)
	}
	// Defaults outside the rules read as the built-in ones.
	e = ForPerson(Settings{}, nil, Defaults{AlertPercent: 0, Mode: "x"})
	if e.AlertPercent != DefaultAlertPercent || e.Mode != Block {
		t.Errorf("bad defaults: %+v", e)
	}
}

func TestForPersonTiesNeverDependOnOrder(t *testing.T) {
	d := Defaults{AlertPercent: 90, Mode: Block}
	cases := []struct {
		name   string
		groups []GroupSettings
		want   int64
	}{
		{"softer mode", []GroupSettings{grp(1, 50, Block, 99), grp(2, 50, Warn, 10)}, 2},
		{"softer mode from the server", []GroupSettings{grp(1, 50, "", 0), grp(2, 50, Warn, 0)}, 2},
		{"higher alert", []GroupSettings{grp(4, 50, Warn, 70), grp(3, 50, Warn, 95)}, 3},
		{"smaller id", []GroupSettings{grp(8, 50, Warn, 90), grp(5, 50, Warn, 90), grp(6, 50, Warn, 90)}, 5},
		{"two unlimited: smaller id", []GroupSettings{{ID: 7, Settings: Settings{Unlimited: true}}, {ID: 4, Settings: Settings{Unlimited: true}}}, 4},
	}
	for _, c := range cases {
		for _, order := range [][]GroupSettings{c.groups, reversed(c.groups)} {
			if e := ForPerson(Settings{}, order, d); e.GroupID != c.want {
				t.Errorf("%s: group %d, want %d", c.name, e.GroupID, c.want)
			}
		}
	}
}

func reversed(in []GroupSettings) []GroupSettings {
	out := make([]GroupSettings, len(in))
	for i, g := range in {
		out[len(in)-1-i] = g
	}
	return out
}

func TestForSpace(t *testing.T) {
	d := Defaults{DefaultBytes: i64(10), AlertPercent: 80, Mode: Block}
	e := ForSpace(Settings{}, d)
	if e.Limit != nil || e.Source != SourceNone || e.Mode != Block || e.AlertPercent != 80 {
		t.Errorf("no quota: %+v (a team space never takes the server's default bytes)", e)
	}
	e = ForSpace(Settings{Bytes: i64(30), Mode: Warn, AlertPercent: i64(50)}, d)
	if limitOf(e) != 30 || e.Source != SourceOwn || e.Mode != Warn || e.AlertPercent != 50 {
		t.Errorf("own quota: %+v", e)
	}
	e = ForSpace(Settings{Mode: Warn}, d)
	if e.Limit != nil || e.Mode != Warn {
		t.Errorf("mode without bytes: %+v", e)
	}
}

func TestStateAllowsRoom(t *testing.T) {
	block := Effective{Limit: i64(100), AlertPercent: 90, Mode: Block}
	warn := Effective{Limit: i64(100), AlertPercent: 90, Mode: Warn}
	none := Effective{AlertPercent: 90, Mode: Block}
	states := []struct {
		e    Effective
		used int64
		want State
	}{
		{block, 89, StateOK}, {block, 90, StateAlert}, {block, 99, StateAlert}, {block, 100, StateFull}, {block, 150, StateFull},
		{warn, 89, StateOK}, {warn, 100, StateAlert}, {warn, 101, StateOver},
		{none, 1 << 50, StateOK},
	}
	for _, c := range states {
		if got := c.e.State(c.used); got != c.want {
			t.Errorf("%s used %d: %s, want %s", c.e.Mode, c.used, got, c.want)
		}
	}
	if !block.Allows(50, 30, 20) || block.Allows(50, 30, 21) || block.Allows(0, 0, -1) || block.Allows(-1, 0, 0) {
		t.Error("block: Allows wrong at the edge")
	}
	if !warn.Allows(500, 500, 500) || !none.Allows(1<<60, 0, 1<<60) {
		t.Error("warn or no limit must let everything through")
	}
	if left, limited := block.Room(30); left != 70 || !limited {
		t.Errorf("block room: %d %v", left, limited)
	}
	if left, limited := block.Room(130); left != 0 || !limited {
		t.Errorf("block room past the limit: %d %v", left, limited)
	}
	if _, limited := warn.Room(130); limited {
		t.Error("warn room must be unlimited")
	}
}

func TestParseSettings(t *testing.T) {
	ok := []struct {
		body     string
		forSpace bool
		want     Settings
	}{
		{`{"bytes":null,"unlimited":false,"alertPercent":null,"fullMode":null}`, false, Settings{}},
		{`{"bytes":0,"unlimited":false,"alertPercent":1,"fullMode":"warn"}`, false, Settings{Bytes: i64(0), AlertPercent: i64(1), Mode: Warn}},
		{`{"bytes":9007199254740991,"alertPercent":100,"fullMode":"block"}`, true, Settings{Bytes: i64(MaxBytes), AlertPercent: i64(100), Mode: Block}},
		{`{"bytes":null,"unlimited":true}`, false, Settings{Unlimited: true}},
	}
	for _, c := range ok {
		got, fields := ParseSettings(json.RawMessage(c.body), c.forSpace)
		if fields != nil || limitOf(Effective{Limit: got.Bytes}) != limitOf(Effective{Limit: c.want.Bytes}) ||
			got.Unlimited != c.want.Unlimited || got.Mode != c.want.Mode {
			t.Errorf("%s: %+v %v", c.body, got, fields)
		}
	}
	bad := []struct {
		body     string
		forSpace bool
		want     map[string]string
	}{
		{`{"bytes":-1}`, false, map[string]string{"bytes": "invalid"}},
		{`{"bytes":1.5}`, false, map[string]string{"bytes": "invalid"}},
		{`{"bytes":9007199254740992}`, false, map[string]string{"bytes": "invalid"}},
		{`{"bytes":5,"unlimited":true}`, false, map[string]string{"unlimited": "invalid"}},
		{`{"unlimited":true}`, true, map[string]string{"unlimited": "invalid"}},
		{`{"alertPercent":0}`, false, map[string]string{"alertPercent": "invalid"}},
		{`{"alertPercent":101}`, false, map[string]string{"alertPercent": "invalid"}},
		{`{"fullMode":"stop"}`, false, map[string]string{"fullMode": "invalid"}},
		{`{"other":1}`, false, map[string]string{"": "invalid"}},
		{`[]`, false, map[string]string{"": "invalid"}},
	}
	for _, c := range bad {
		if _, fields := ParseSettings(json.RawMessage(c.body), c.forSpace); !maps.Equal(fields, c.want) {
			t.Errorf("%s: fields %v, want %v", c.body, fields, c.want)
		}
	}
}

func TestSubjectKey(t *testing.T) {
	for _, s := range []Subject{{UserID: 7}, {SpaceID: 3}, {}} {
		if got := SubjectOfKey(s.Key()); got != s {
			t.Errorf("%+v -> %d -> %+v", s, s.Key(), got)
		}
	}
}
