package quota

import "testing"

func rule(id int64, scope string, owner int64, kind, pattern, effect string) Rule {
	r := Rule{ID: id, Scope: scope, Kind: kind, Pattern: pattern, Effect: effect}
	switch scope {
	case ScopeGroup:
		r.GroupID = owner
	case ScopeSpace:
		r.SpaceID = owner
	}
	return r
}

func TestFileTypeAllowed(t *testing.T) {
	const it, hr = 10, 11 // team spaces
	const itGroup = 5
	team := func(id int64) Place { return Place{SpaceID: id, Team: true, GroupIDs: []int64{itGroup}} }
	personal := func(groups ...int64) Place { return Place{SpaceID: 1, GroupIDs: groups} }
	mounted := Place{SpaceID: 3}
	server := []Rule{rule(1, ScopeServer, 0, KindExtension, "exe", EffectDeny)}
	cases := []struct {
		name  string
		rules []Rule
		file  string
		place Place
		ok    bool
		by    int64
	}{
		{"no rule", nil, "a.exe", personal(), true, 0},
		{"server deny everywhere", server, "A.EXE", personal(), false, 1},
		{"server deny in a team space", server, "a.exe", team(hr), false, 1},
		{"server deny in a mounted space", server, "a.exe", mounted, false, 1},
		{"extension needs the dot", server, "readme-exe", personal(), true, 0},
		{"two-part extension", []Rule{rule(2, ScopeServer, 0, KindExtension, "tar.gz", EffectDeny)}, "b.tar.gz", personal(), false, 2},
		{"server allow never lifts its own deny", append(server, rule(2, ScopeServer, 0, KindExtension, "exe", EffectAllow)), "a.exe", personal(), false, 1},
		{"team space lifts the same pattern", append(server, rule(3, ScopeSpace, it, KindExtension, "exe", EffectAllow)), "a.exe", team(it), true, 0},
		{"another team space does not", append(server, rule(3, ScopeSpace, it, KindExtension, "exe", EffectAllow)), "a.exe", team(hr), false, 1},
		{"group lifts in a member's personal space", append(server, rule(4, ScopeGroup, itGroup, KindExtension, "exe", EffectAllow)), "a.exe", personal(itGroup), true, 0},
		{"group never applies in a team space", append(server, rule(4, ScopeGroup, itGroup, KindExtension, "exe", EffectAllow)), "a.exe", team(hr), false, 1},
		{"group never applies in a mounted space", append(server, rule(4, ScopeGroup, itGroup, KindExtension, "exe", EffectAllow)), "a.exe", mounted, false, 1},
		{"group deny in a team space ignored", []Rule{rule(4, ScopeGroup, itGroup, KindExtension, "exe", EffectDeny)}, "a.exe", team(hr), true, 0},
		{"group deny in a member's space", []Rule{rule(4, ScopeGroup, itGroup, KindExtension, "exe", EffectDeny)}, "a.exe", personal(itGroup), false, 4},
		{"group deny for another group", []Rule{rule(4, ScopeGroup, itGroup, KindExtension, "exe", EffectDeny)}, "a.exe", personal(6), true, 0},
		{"deny wins at one place", []Rule{
			rule(5, ScopeGroup, 6, KindExtension, "exe", EffectAllow), rule(6, ScopeGroup, 7, KindExtension, "exe", EffectDeny),
		}, "a.exe", personal(6, 7), false, 6},
		{"space deny adds to the server", []Rule{rule(7, ScopeSpace, hr, KindMime, "video/*", EffectDeny)}, "film.mp4", team(hr), false, 7},
		{"mime family", []Rule{rule(8, ScopeServer, 0, KindMime, "video/*", EffectDeny)}, "film.MP4", personal(), false, 8},
		{"exact mime", []Rule{rule(9, ScopeServer, 0, KindMime, "application/pdf", EffectDeny)}, "doc.pdf", personal(), false, 9},
		{"mime family never lifts an extension", append(server, rule(10, ScopeSpace, it, KindMime, "application/*", EffectAllow)), "a.exe", team(it), false, 1},
		{"family never lifts an exact type", []Rule{
			rule(11, ScopeServer, 0, KindMime, "video/mp4", EffectDeny), rule(12, ScopeSpace, it, KindMime, "video/*", EffectAllow),
		}, "a.mp4", team(it), false, 11},
		{"a lifted rule leaves the others", append(server,
			rule(13, ScopeServer, 0, KindMime, "video/*", EffectDeny), rule(3, ScopeSpace, it, KindMime, "video/*", EffectAllow)),
			"a.exe", team(it), false, 1},
		{"no type from the name", []Rule{rule(14, ScopeServer, 0, KindMime, "application/*", EffectDeny)}, "noext", personal(), true, 0},
	}
	for _, c := range cases {
		ok, by := FileTypeAllowed(c.rules, c.file, MimeFromName(c.file), c.place)
		var id int64
		if by != nil {
			id = by.ID
		}
		if ok != c.ok || id != c.by {
			t.Errorf("%s: allowed %v by rule %d, want %v by %d", c.name, ok, id, c.ok, c.by)
		}
	}
}

func TestNormalPattern(t *testing.T) {
	good := []struct{ kind, in, want string }{
		{KindExtension, " EXE ", "exe"},
		{KindExtension, "tar.gz", "tar.gz"},
		{KindExtension, "c++", "c++"},
		{KindMime, "Video/*", "video/*"},
		{KindMime, "application/vnd.ms-excel", "application/vnd.ms-excel"},
	}
	for _, c := range good {
		if got, code := NormalPattern(c.kind, c.in); got != c.want || code != "" {
			t.Errorf("%s %q: %q %q", c.kind, c.in, got, code)
		}
	}
	bad := []struct{ kind, in, code string }{
		{KindExtension, "", FieldInvalid},
		{KindExtension, ".exe", FieldInvalid},
		{KindExtension, "exe.", FieldInvalid},
		{KindExtension, "a..b", FieldInvalid},
		{KindExtension, "a/b", FieldInvalid},
		{KindExtension, "a b", FieldInvalid},
		{KindExtension, "abcdefghijklmnopqrstuvwxyzabcdefg", FieldTooLong},
		{KindMime, "video", FieldInvalid},
		{KindMime, "video/", FieldInvalid},
		{KindMime, "*/*", FieldInvalid},
		{KindMime, "a/b/c", FieldInvalid},
		{KindMime, "a/" + string(make([]byte, 130)), FieldTooLong},
		{"other", "exe", FieldInvalid},
	}
	for _, c := range bad {
		if _, code := NormalPattern(c.kind, c.in); code != c.code {
			t.Errorf("%s %q: %q, want %q", c.kind, c.in, code, c.code)
		}
	}
}
