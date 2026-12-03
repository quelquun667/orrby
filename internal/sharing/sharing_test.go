package sharing

import (
	"errors"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/auth"
)

func TestCreateLinkPermission(t *testing.T) {
	A, F, D := SettingAllowed, SettingForbidden, SettingDefault
	cases := []struct {
		name    string
		admin   bool
		own     Setting
		groups  []Setting
		def     Default
		allowed bool
		source  Source
	}{
		{"admin forbidden everywhere", true, F, []Setting{F}, AllowedOnly, true, SourceAdmin},
		{"own allowed beats a forbidding group", false, A, []Setting{F}, AllowedOnly, true, SourceOwn},
		{"own forbidden beats an allowing group", false, F, []Setting{A}, Everyone, false, SourceOwn},
		{"a forbidding group wins over an allowing one", false, D, []Setting{A, F}, Everyone, false, SourceGroup},
		{"a forbidding group wins, other order", false, D, []Setting{F, A}, Everyone, false, SourceGroup},
		{"an allowing group", false, D, []Setting{D, A}, AllowedOnly, true, SourceGroup},
		{"groups without a setting: the default", false, D, []Setting{D}, AllowedOnly, false, SourceDefault},
		{"no group, everyone", false, D, nil, Everyone, true, SourceDefault},
		{"no group, allowed only", false, D, nil, AllowedOnly, false, SourceDefault},
		{"an unknown default forbids", false, D, nil, "", false, SourceDefault},
		{"an unknown own setting is default", false, "x", nil, Everyone, true, SourceDefault},
	}
	for _, c := range cases {
		allowed, source := CreateLinkPermission(c.admin, c.own, c.groups, c.def)
		if allowed != c.allowed || source != c.source {
			t.Errorf("%s: got (%v, %s), want (%v, %s)", c.name, allowed, source, c.allowed, c.source)
		}
	}
}

func TestParseSetting(t *testing.T) {
	for _, s := range []string{"default", "allowed", "forbidden"} {
		if got, ok := ParseSetting(s); !ok || string(got) != s {
			t.Errorf("ParseSetting(%q) = %q, %v", s, got, ok)
		}
	}
	for _, s := range []string{"", "Allowed", "everyone", "none"} {
		if _, ok := ParseSetting(s); ok {
			t.Errorf("ParseSetting(%q) accepted", s)
		}
	}
}

func TestMayCreate(t *testing.T) {
	folder, file := Item{IsDir: true}, Item{}
	cases := []struct {
		kind  Kind
		level access.Level
		item  Item
		want  error
	}{
		{Share, access.Write, file, nil},
		{Share, access.Full, folder, nil},
		{Share, access.Read, file, ErrForbidden},
		{Share, access.Drop, folder, ErrForbidden},
		{Share, access.None, file, ErrForbidden},
		{Drop, access.Write, folder, nil},
		{Drop, access.Write, file, ErrNotFolder},
		{Drop, access.Read, folder, ErrForbidden},
		{Share, access.Full, Item{Trashed: true}, ErrInTrash},
		{Drop, access.Full, Item{IsDir: true, Trashed: true}, ErrInTrash},
	}
	for _, c := range cases {
		if got := MayCreate(c.kind, c.level, c.item); !errors.Is(got, c.want) || (c.want == nil) != (got == nil) {
			t.Errorf("MayCreate(%s, %s, %+v) = %v, want %v", c.kind, c.level, c.item, got, c.want)
		}
	}
}

func TestUsable(t *testing.T) {
	now := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	live := ItemState{Exists: true}
	ok := CreatorState{Exists: true, Level: access.Write, MayCreateLinks: true}
	share := Link{Kind: Share, NodeID: "n"}
	with := func(f func(*Link)) Link { l := share; f(&l); return l }
	creator := func(f func(*CreatorState)) CreatorState { c := ok; f(&c); return c }
	cases := []struct {
		name    string
		link    Link
		item    ItemState
		creator CreatorState
		want    State
	}{
		{"active", share, live, ok, Active},
		{"full is enough", share, live, creator(func(c *CreatorState) { c.Level = access.Full }), Active},
		{"disabled first", with(func(l *Link) { l.Disabled = true }), ItemState{}, CreatorState{}, Disabled},
		{"creator deleted", share, live, CreatorState{}, Broken},
		{"creator disabled", share, live, creator(func(c *CreatorState) { c.Disabled = true }), Broken},
		{"creator lost write", share, live, creator(func(c *CreatorState) { c.Level = access.Read }), Broken},
		{"creator lost the permission", share, live, creator(func(c *CreatorState) { c.MayCreateLinks = false }), Broken},
		{"broken before deleted", share, ItemState{}, CreatorState{}, Broken},
		{"deleted (level unknown)", share, ItemState{}, creator(func(c *CreatorState) { c.Level = access.None }), Deleted},
		{"trashed (level unknown)", share, ItemState{Exists: true, Trashed: true},
			creator(func(c *CreatorState) { c.Level = access.None }), Trashed},
		{"trashed before expired", with(func(l *Link) { l.ExpiresAt = now.Add(-time.Hour) }),
			ItemState{Exists: true, Trashed: true}, ok, Trashed},
		{"expired at the instant", with(func(l *Link) { l.ExpiresAt = now }), live, ok, Expired},
		{"not yet expired", with(func(l *Link) { l.ExpiresAt = now.Add(time.Second) }), live, ok, Active},
		{"expired before exhausted", with(func(l *Link) {
			l.ExpiresAt = now.Add(-time.Second)
			l.MaxDownloads, l.Downloads = 1, 1
		}), live, ok, Expired},
		{"downloads left", with(func(l *Link) { l.MaxDownloads, l.Downloads = 2, 1 }), live, ok, Active},
		{"downloads reached", with(func(l *Link) { l.MaxDownloads, l.Downloads = 2, 2 }), live, ok, Exhausted},
		{"limit lowered under the count", with(func(l *Link) { l.MaxDownloads, l.Downloads = 1, 3 }), live, ok, Exhausted},
		{"no limit", with(func(l *Link) { l.Downloads = 1e6 }), live, ok, Active},
		{"drop: files reached", Link{Kind: Drop, MaxFiles: 3, FilesReceived: 3}, live, ok, Exhausted},
		{"drop: downloads never count", Link{Kind: Drop, MaxDownloads: 1, Downloads: 5}, live, ok, Active},
		{"share: files never count", with(func(l *Link) { l.MaxFiles, l.FilesReceived = 1, 5 }), live, ok, Active},
	}
	for _, c := range cases {
		if got := Usable(c.link, c.item, c.creator, now); got != c.want {
			t.Errorf("%s: Usable = %s, want %s", c.name, got, c.want)
		}
	}
}

func TestVisitorSees(t *testing.T) {
	link := Link{Kind: Share, NodeID: "top"}
	steps := func(s ...Step) Child { return Child{Steps: s} }
	top := Step{ID: "top"}
	hiddenTop := Step{ID: "top", Hidden: true}
	cases := []struct {
		name  string
		node  Child
		level access.Level
		want  bool
	}{
		{"the item", steps(top), access.Read, true},
		{"a hidden item its creator chose", steps(hiddenTop), access.Read, true},
		{"below", steps(Step{ID: "a"}, Step{ID: "b"}, top), access.Write, true},
		{"hidden itself", steps(Step{ID: "a", Hidden: true}, top), access.Full, false},
		{"under a hidden folder", steps(Step{ID: "a"}, Step{ID: "b", Hidden: true}, top), access.Full, false},
		{"outside the item", steps(Step{ID: "a"}, Step{ID: "other"}), access.Full, false},
		{"no steps", steps(), access.Full, false},
		{"creator cannot read", steps(Step{ID: "a"}, top), access.Drop, false},
		{"creator has nothing", steps(top), access.None, false},
	}
	for _, c := range cases {
		if got := VisitorSees(link, c.node, c.level); got != c.want {
			t.Errorf("%s: VisitorSees = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestCountsDownload(t *testing.T) {
	share, drop := Link{Kind: Share}, Link{Kind: Drop}
	cases := []struct {
		link Link
		req  DownloadRequest
		want bool
	}{
		{share, DownloadRequest{Kind: WholeFile}, true},
		{share, DownloadRequest{Kind: WholeFile, Ticket: true}, false},
		{share, DownloadRequest{Kind: Preview}, true},
		{share, DownloadRequest{Kind: Preview, Ticket: true}, false},
		{share, DownloadRequest{Kind: Zip}, true},
		{share, DownloadRequest{Kind: Zip, Ticket: true}, true},
		{share, DownloadRequest{Kind: Thumbnail}, false},
		{drop, DownloadRequest{Kind: WholeFile}, false},
		{drop, DownloadRequest{Kind: Preview}, false},
		{drop, DownloadRequest{Kind: Zip}, false},
	}
	for _, c := range cases {
		if got := CountsDownload(c.link, c.req); got != c.want {
			t.Errorf("CountsDownload(%s, %+v) = %v, want %v", c.link.Kind, c.req, got, c.want)
		}
	}
}

func TestTicketServes(t *testing.T) {
	for _, st := range []State{Active, Exhausted, Disabled, Expired, Broken, Trashed, Deleted} {
		want := st == Active || st == Exhausted
		if got := TicketServes(st); got != want {
			t.Errorf("TicketServes(%s) = %v, want %v", st, got, want)
		}
	}
}

func TestItemShown(t *testing.T) {
	cases := []struct {
		item ItemState
		sees bool
		want bool
	}{
		{ItemState{Exists: true}, true, true},
		{ItemState{Exists: true}, false, false},
		{ItemState{Exists: true, Trashed: true}, true, false},
		{ItemState{}, true, false},
	}
	for _, c := range cases {
		if got := ItemShown(c.item, c.sees); got != c.want {
			t.Errorf("ItemShown(%+v, %v) = %v, want %v", c.item, c.sees, got, c.want)
		}
	}
}

func TestMayDrop(t *testing.T) {
	cases := []struct {
		link     Link
		received int64
		size     int64
		want     error
	}{
		{Link{Kind: Drop}, 1e6, 1 << 40, nil},
		{Link{Kind: Drop, MaxFiles: 2}, 1, 10, nil},
		{Link{Kind: Drop, MaxFiles: 2}, 2, 10, ErrUnavailable},
		{Link{Kind: Drop, MaxFileBytes: 10}, 0, 10, nil},
		{Link{Kind: Drop, MaxFileBytes: 10}, 0, 11, ErrTooLarge},
		{Link{Kind: Drop, MaxFiles: 1, MaxFileBytes: 1}, 1, 5, ErrUnavailable},
		{Link{Kind: Share}, 0, 1, ErrUnavailable},
	}
	for _, c := range cases {
		if got := MayDrop(c.link, c.received, c.size); !errors.Is(got, c.want) || (c.want == nil) != (got == nil) {
			t.Errorf("MayDrop(%+v, %d, %d) = %v, want %v", c.link, c.received, c.size, got, c.want)
		}
	}
}

func TestValidateOptions(t *testing.T) {
	now := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	tm := func(d time.Duration) Opt[time.Time] { v := now.Add(d); return Opt[time.Time]{Set: true, Value: &v} }
	at := func(v time.Time) Opt[time.Time] { return Opt[time.Time]{Set: true, Value: &v} }
	str := func(s string) Opt[string] { return Opt[string]{Set: true, Value: &s} }
	num := func(n int64) Opt[int64] { return Opt[int64]{Set: true, Value: &n} }
	null := Opt[int64]{Set: true}
	cases := []struct {
		name string
		kind Kind
		o    Options
		want map[string]string
	}{
		{"nothing", Share, Options{}, map[string]string{}},
		{"never expires", Share, Options{ExpiresAt: Opt[time.Time]{Set: true}}, map[string]string{}},
		{"in a day", Share, Options{ExpiresAt: tm(24 * time.Hour)}, map[string]string{}},
		{"now", Share, Options{ExpiresAt: tm(0)}, map[string]string{"expiresAt": "invalid"}},
		{"past", Drop, Options{ExpiresAt: tm(-time.Hour)}, map[string]string{"expiresAt": "invalid"}},
		{"ten years to the day", Share, Options{ExpiresAt: at(now.AddDate(10, 0, 0))}, map[string]string{}},
		{"three days past ten years", Share, Options{ExpiresAt: at(now.AddDate(10, 0, 3))}, map[string]string{"expiresAt": "too_long"}},
		{"past ten years", Share, Options{ExpiresAt: at(now.AddDate(10, 0, 0).Add(time.Second))}, map[string]string{"expiresAt": "too_long"}},
		{"password 8", Share, Options{Password: str("Abcdé1-x")}, map[string]string{}},
		{"password 7", Share, Options{Password: str("Abcé1-x")}, map[string]string{"password": "too_short"}},
		{"password 7, weak too", Share, Options{Password: str("abcdefg")}, map[string]string{"password": "too_short"}},
		{"password 256", Share, Options{Password: str("Aé1 " + strings.Repeat("é", 252))}, map[string]string{}},
		{"password with no upper-case", Share, Options{Password: str("abcdé1-x")}, map[string]string{"password": "weak"}},
		{"password with no lower-case", Share, Options{Password: str("ABCDÉ1-X")}, map[string]string{"password": "weak"}},
		{"password with no digit", Share, Options{Password: str("Abcdé!-x")}, map[string]string{"password": "weak"}},
		{"password with no special", Share, Options{Password: str("Abcdé1xy")}, map[string]string{"password": "weak"}},
		{"password with a space as special", Share, Options{Password: str("Abcd é1x")}, map[string]string{}},
		{"password 257", Share, Options{Password: str(strings.Repeat("a", 257))}, map[string]string{"password": "too_long"}},
		{"password not UTF-8", Share, Options{Password: str("ab\xffcd")}, map[string]string{"password": "invalid"}},
		{"no password", Share, Options{Password: Opt[string]{Set: true}}, map[string]string{}},
		{"downloads 1", Share, Options{MaxDownloads: num(1)}, map[string]string{}},
		{"downloads 1e6", Share, Options{MaxDownloads: num(MaxCount)}, map[string]string{}},
		{"downloads 0", Share, Options{MaxDownloads: num(0)}, map[string]string{"maxDownloads": "invalid"}},
		{"downloads too many", Share, Options{MaxDownloads: num(MaxCount + 1)}, map[string]string{"maxDownloads": "invalid"}},
		{"downloads on a drop link", Drop, Options{MaxDownloads: num(3)}, map[string]string{"maxDownloads": "invalid"}},
		{"downloads null on a drop link", Drop, Options{MaxDownloads: null}, map[string]string{}},
		{"files on a share link", Share, Options{MaxFiles: num(3), MaxFileBytes: num(3)},
			map[string]string{"maxFiles": "invalid", "maxFileBytes": "invalid"}},
		{"drop limits", Drop, Options{MaxFiles: num(MaxCount), MaxFileBytes: num(MaxFileBytes)}, map[string]string{}},
		{"drop limits out", Drop, Options{MaxFiles: num(-1), MaxFileBytes: num(MaxFileBytes + 1)},
			map[string]string{"maxFiles": "invalid", "maxFileBytes": "invalid"}},
	}
	for _, c := range cases {
		if got := ValidateOptions(c.kind, c.o, auth.DefaultLinkRule, now); !maps.Equal(got, c.want) {
			t.Errorf("%s: ValidateOptions = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestKindValid(t *testing.T) {
	if !Share.Valid() || !Drop.Valid() || Kind("").Valid() || Kind("Share").Valid() {
		t.Error("Kind.Valid")
	}
}
