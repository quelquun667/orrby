package history

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/db"
	"github.com/quelquun667/orrby/internal/storage"
)

// The fixture. Dates are set by hand (the triggers date by unixepoch()):
// the nodes are written before the spaces are followed, then the history
// lines are written with chosen dates.
//
// Users: 1 alex (owner of the personal space 1, quota 1,000,000), 2 sam
// (read at the root of the shared space 2), 3 an administrator.
// Spaces: 1 personal of alex, 2 shared (narrowed: H and X cut the
// inheritance), 3 mounted, 4 managed and never followed, 5 shared and
// reached whole by sam. Floors: 1000.
//
// Space 2 today:          at 1000 (baseline), then:
//
//	A/              folder  A/ the same
//	  a.txt  f1     k2      a.txt k1; content k2 at 2000 (k1 kept)
//	  new.txt r             old.txt; renamed at 2200
//	  X/     hidden to sam  X/ (in A)
//	    x1.txt              x1.txt (old version kx kept)
//	  w.txt  no access      w.txt (inherit cut, not hidden), version kw kept
//	  t.txt  in the trash   t.txt; trashed at 2600 (old version kt kept)
//	H/       hidden to sam  H/
//	  s.txt                 s.txt was in A; moved into H at 2500
//	F2/      sam: read      F2/ was inside Q at 1000; moved to the root at 1100
//	Q/       no access      Q/ (inherit cut, not hidden)
//	N/                      created at 2700
//	(g.txt)  deleted        g.txt in A, narrowed; deleted for good at 3000
const (
	idA  = "00000000-0000-4000-8000-000000000001"
	idF1 = "00000000-0000-4000-8000-000000000002"
	idH  = "00000000-0000-4000-8000-000000000003"
	idS  = "00000000-0000-4000-8000-000000000004"
	idG  = "00000000-0000-4000-8000-000000000005"
	idR  = "00000000-0000-4000-8000-000000000006"
	idX  = "00000000-0000-4000-8000-000000000007"
	idT  = "00000000-0000-4000-8000-000000000008"
	idN  = "00000000-0000-4000-8000-000000000009"
	idF2 = "00000000-0000-4000-8000-000000000010"
	idQ  = "00000000-0000-4000-8000-000000000011"
	idW  = "00000000-0000-4000-8000-000000000012"
	idX1 = "00000000-0000-4000-8000-000000000013"
	idP  = "00000000-0000-4000-8000-000000000020"
	idP1 = "00000000-0000-4000-8000-000000000021"
	idNo = "00000000-0000-4000-8000-000000000099"
)

const (
	alex  addon.UserID = 1
	samID addon.UserID = 2
	admID addon.UserID = 3
)

type fixture struct {
	t  *testing.T
	db *sql.DB
	st storage.Storage
	r  *Reader
}

var testKey = bytes.Repeat([]byte{7}, 32)

func newFixture(t *testing.T) *fixture {
	t.Helper()
	conn, err := db.Open(filepath.Join(t.TempDir(), "orrby.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if _, err := db.Migrate(t.Context(), conn, t.TempDir(), nil); err != nil {
		t.Fatal(err)
	}
	local, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	st := shortKeys{local}
	f := &fixture{t: t, db: conn, st: st}
	f.r = f.reader(testKey)
	f.exec(
		`INSERT INTO users (id, username, password_hash, quota_bytes) VALUES (1, 'alex', 'h', 1000000)`,
		`INSERT INTO users (id, username, password_hash) VALUES (2, 'sam', 'h')`,
		`INSERT INTO users (id, username, password_hash, is_admin) VALUES (3, 'root', 'h', 1)`,
		`INSERT INTO spaces (id, name, type, owner_id) VALUES (1, 'Alex', 'managed', 1)`,
		`INSERT INTO spaces (id, name, type) VALUES (2, 'Shared', 'managed')`,
		`INSERT INTO spaces (id, name, type, root_path) VALUES (3, 'Disk', 'mounted', '/mnt/disk')`,
		`INSERT INTO mounts (space_id) VALUES (3)`,
		`INSERT INTO spaces (id, name, type) VALUES (4, 'Other', 'managed')`,
		`INSERT INTO spaces (id, name, type) VALUES (5, 'Open', 'managed')`,
		`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (2, NULL, 'user', 2, 'read')`,
		`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (3, NULL, 'user', 2, 'read')`,
		`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (4, NULL, 'user', 2, 'read')`,
		`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (5, NULL, 'user', 2, 'read')`,
	)
	f.node(idA, 2, "", "A", true, "", 0, 1, 0)
	f.node(idF1, 2, idA, "a.txt", false, "k2", 3, 1, 0)
	f.node(idX, 2, idA, "X", true, "", 0, 0, 1)
	f.node(idX1, 2, idX, "x1.txt", false, "kx2", 3, 1, 0)
	f.node(idR, 2, idA, "new.txt", false, "kr", 3, 1, 0)
	f.node(idW, 2, idA, "w.txt", false, "kw2", 3, 0, 0)
	f.node(idT, 2, idA, "t.txt", false, "kt2", 3, 1, 0)
	f.node(idH, 2, "", "H", true, "", 0, 0, 1)
	f.node(idS, 2, idH, "s.txt", false, "ks", 3, 1, 0)
	f.node(idF2, 2, "", "F2", true, "", 0, 1, 0)
	f.node(idQ, 2, "", "Q", true, "", 0, 0, 0)
	f.node(idN, 2, "", "N", true, "", 0, 1, 0)
	f.node(idP, 1, "", "P", true, "", 0, 1, 0)
	f.node(idP1, 1, idP, "p.txt", false, "kp2", 3, 1, 0)
	f.exec(
		`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (2, '`+idF2+`', 'user', 2, 'read')`,
		`UPDATE nodes SET deleted_at = 2600, trash_batch = 'b1' WHERE id = '`+idT+`'`,
	)
	// Lines: the baseline at 1000, then the gestures.
	for _, l := range []string{
		line(idA, 2, 1000, "baseline", "", "A", true, "", false, false),
		line(idF1, 2, 1000, "baseline", idA, "a.txt", false, "k1", false, false),
		line(idX, 2, 1000, "baseline", idA, "X", true, "", false, true),
		line(idX1, 2, 1000, "baseline", idX, "x1.txt", false, "kx2", false, false),
		line(idR, 2, 1000, "baseline", idA, "old.txt", false, "kr", false, false),
		line(idW, 2, 1000, "baseline", idA, "w.txt", false, "kw", false, true),
		line(idT, 2, 1000, "baseline", idA, "t.txt", false, "kt2", false, false),
		line(idH, 2, 1000, "baseline", "", "H", true, "", false, true),
		line(idS, 2, 1000, "baseline", idA, "s.txt", false, "ks", false, false),
		line(idG, 2, 1000, "baseline", idA, "g.txt", false, "kg", false, true),
		line(idQ, 2, 1000, "baseline", "", "Q", true, "", false, true),
		line(idF2, 2, 1000, "baseline", idQ, "F2", true, "", false, false),
		line(idF2, 2, 1100, "move", "", "F2", true, "", false, false),
		line(idF1, 2, 2000, "content", idA, "a.txt", false, "k2", false, false),
		line(idW, 2, 2100, "content", idA, "w.txt", false, "kw2", false, true),
		line(idR, 2, 2200, "move", idA, "new.txt", false, "kr", false, false),
		line(idS, 2, 2500, "move", idH, "s.txt", false, "ks", false, false),
		line(idT, 2, 2600, "trash", idA, "t.txt", false, "kt2", true, false),
		line(idN, 2, 2700, "create", "", "N", true, "", false, false),
		line(idG, 2, 3000, "gone", idA, "g.txt", false, "", false, true),
		line(idP, 1, 1000, "baseline", "", "P", true, "", false, false),
		line(idP1, 1, 1000, "baseline", idP, "p.txt", false, "kp", false, false),
		line(idP1, 1, 2000, "content", idP, "p.txt", false, "kp2", false, false),
	} {
		f.exec(l)
	}
	f.exec(
		`UPDATE node_history SET prev_parent_id = '`+idA+`' WHERE node_id IN ('`+idR+`', '`+idS+`') AND kind = 'move'`,
		`UPDATE node_history SET prev_parent_id = '`+idQ+`' WHERE node_id = '`+idF2+`' AND kind = 'move'`,
		`INSERT INTO history_blobs (object_key, node_id, space_id, size, released_at) VALUES
			('k1', '`+idF1+`', 2, 100, 2000), ('kx', '`+idX1+`', 2, 7, 1500), ('kw', '`+idW+`', 2, 9, 2100),
			('kt', '`+idT+`', 2, 11, 1500), ('kp', '`+idP1+`', 1, 500, 2000)`,
		`INSERT INTO history_spaces (space_id, recording, floor_at) VALUES (1, 1, 1000), (2, 1, 1000), (5, 1, 1000)`,
		`INSERT INTO node_events (node_id, space_id, type, object_key, size, at, user_id) VALUES ('`+idF1+`', 2, 'update', 'k2', 3, 2000, 1)`,
	)
	for key, body := range map[string]string{"k1": "old", "kw": "w-old", "k2": "new"} {
		if _, err := st.Put(t.Context(), storeKey(key), strings.NewReader(body)); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

// shortKeys lets the fixture name objects "k1", "kw"...: the storage
// takes UUID keys, made from the short ones.
type shortKeys struct{ storage.Storage }

func storeKey(k string) string { return uuid.NewSHA1(uuid.NameSpaceOID, []byte(k)).String() }

func (s shortKeys) Open(ctx context.Context, key string) (storage.Object, error) {
	return s.Storage.Open(ctx, storeKey(key))
}

func (f *fixture) reader(key []byte) *Reader {
	r, err := NewReader(Config{DB: f.db, Storage: f.st, VersionKey: key, Now: func() time.Time { return time.Unix(5000, 0) }})
	if err != nil {
		f.t.Fatal(err)
	}
	return r
}

func (f *fixture) exec(stmts ...string) {
	f.t.Helper()
	for _, s := range stmts {
		if _, err := f.db.ExecContext(f.t.Context(), s); err != nil {
			f.t.Fatalf("%s: %v", s, err)
		}
	}
}

func (f *fixture) node(id string, space int64, parent, name string, dir bool, key string, size, inherit, hidden int) {
	f.t.Helper()
	_, err := f.db.ExecContext(f.t.Context(), `INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size, mime, object_key,
		created_at, updated_at, inherit_acl, hidden_without_access) VALUES (?, ?, ?, ?, ?, ?, ?, ?, 900, 900, ?, ?)`,
		id, space, nullID(parent), name, dir, size, mimeOf(dir), sql.NullString{String: key, Valid: key != ""}, inherit, hidden)
	if err != nil {
		f.t.Fatal(err)
	}
}

func mimeOf(dir bool) string {
	if dir {
		return ""
	}
	return "text/plain"
}

func line(id string, space int64, at int64, kind, parent, name string, dir bool, key string, trashed, narrowed bool) string {
	p, k := "NULL", "NULL"
	if parent != "" {
		p = "'" + parent + "'"
	}
	if key != "" {
		k = "'" + key + "'"
	}
	return fmt.Sprintf(`INSERT INTO node_history (node_id, space_id, at, kind, parent_id, name, is_dir, size, mime, object_key,
		created_at, modified_at, trashed, narrowed) VALUES ('%s', %d, %d, '%s', %s, '%s', %v, 3, '%s', %s, 900, %d, %v, %v)`,
		id, space, at, kind, p, name, dir, mimeOf(dir), k, at, trashed, narrowed)
}

func at(s int64) time.Time { return time.Unix(s, 0) }

func names(items []addon.HistoryItem) string {
	var out []string
	for _, it := range items {
		s := it.Name + ":" + string(it.Now)
		if it.NowName != "" {
			s += ">" + it.NowName
		}
		out = append(out, s)
	}
	return strings.Join(out, ",")
}

func TestChildrenAsReader(t *testing.T) {
	f := newFixture(t)
	got, err := f.r.Children(t.Context(), samID, 2, idA, at(1500))
	if err != nil {
		t.Fatal(err)
	}
	// X is hidden from sam today, g was narrowed and is gone: neither shows,
	// not even counted. s went under H, which sam cannot see: no name now.
	want := "a.txt:content,old.txt:renamed>new.txt,s.txt:elsewhere,t.txt:trashed,w.txt:content"
	if names(got.Items) != want {
		t.Errorf("items = %s, want %s", names(got.Items), want)
	}
	if got.Folder == nil || got.Folder.ChildCount != 5 || got.Folder.Name != "A" || len(got.Path) != 0 {
		t.Errorf("folder = %+v, path %+v", got.Folder, got.Path)
	}
	if !got.At.Equal(at(1500)) || !got.Floor.Equal(at(1000)) || len(got.AddedSince) != 0 {
		t.Errorf("at %v floor %v added %v", got.At, got.Floor, got.AddedSince)
	}
	for _, it := range got.Items {
		switch it.Name {
		case "a.txt":
			if !it.Restorable || it.SameContent {
				t.Errorf("a.txt: %+v", it)
			}
		case "s.txt":
			if it.SameContent || it.NowName != "" {
				t.Errorf("elsewhere tells too much: %+v", it)
			}
		}
	}
}

func TestChildrenAsAdmin(t *testing.T) {
	f := newFixture(t)
	got, err := f.r.Children(t.Context(), admID, 2, idA, at(1500))
	if err != nil {
		t.Fatal(err)
	}
	want := "X:same,a.txt:content,g.txt:gone,old.txt:renamed>new.txt,s.txt:moved>s.txt,t.txt:trashed,w.txt:content"
	if names(got.Items) != want {
		t.Errorf("items = %s, want %s", names(got.Items), want)
	}
	for _, it := range got.Items {
		if it.Name == "g.txt" && it.Restorable {
			t.Error("g.txt: its content is not kept")
		}
	}
}

func TestChildrenDates(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	for _, tt := range []struct {
		at   int64
		want string
	}{
		{1000, "a.txt:content"}, // the floor itself
		{1999, "a.txt:content"},
		{2000, "a.txt:same"},  // the exact instant of the change
		{99999, "a.txt:same"}, // after now: read as now
	} {
		got, err := f.r.Children(ctx, samID, 2, idA, at(tt.at))
		if err != nil {
			t.Fatal(err)
		}
		if names(got.Items[:1]) != tt.want {
			t.Errorf("at %d: %s, want %s", tt.at, names(got.Items[:1]), tt.want)
		}
		if tt.at == 2000 && !got.Items[0].SameContent {
			t.Error("at 2000: same content as now")
		}
		if tt.at == 99999 && !got.At.Equal(at(5000)) {
			t.Errorf("after now: at = %v", got.At)
		}
	}
	got, _ := f.r.Children(ctx, samID, 2, idA, at(2200))
	if names(got.Items) != "a.txt:same,new.txt:same,s.txt:elsewhere,t.txt:trashed,w.txt:same" {
		t.Errorf("at 2200: %s", names(got.Items))
	}
	_, err := f.r.Children(ctx, samID, 2, idA, at(999))
	var bf *addon.BeforeFloorError
	if !errors.As(err, &bf) || !bf.Floor.Equal(at(1000)) || !errors.Is(err, addon.ErrBeforeFloor) {
		t.Errorf("before the floor: %v", err)
	}
}

func TestChildrenRefusals(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	for _, tt := range []struct {
		name   string
		viewer addon.UserID
		space  int64
		folder string
		at     time.Time
		want   error
	}{
		{"zero date", samID, 2, idA, time.Time{}, addon.ErrInvalidRequest},
		{"not a uuid", samID, 2, "A", at(1500), addon.ErrInvalidRequest},
		{"root without a space", samID, 0, "", at(1500), addon.ErrInvalidRequest},
		{"unknown folder", samID, 2, idNo, at(1500), addon.ErrNotFound},
		{"a file", samID, 2, idF1, at(1500), addon.ErrNotFound},
		{"folder hidden today", samID, 2, idH, at(1500), addon.ErrNotFound},
		{"folder of another space", samID, 1, idA, at(1500), addon.ErrNotFound},
		{"another's personal space", samID, 1, "", at(1500), addon.ErrNotFound},
		{"admin, another's personal space", admID, 1, idP, at(1500), addon.ErrNotFound},
		// The space sam cannot reach is not found before its floor is told.
		{"before the floor of a space out of reach", samID, 1, "", at(1), addon.ErrNotFound},
		{"before the floor of a hidden folder", samID, 2, idH, at(1), addon.ErrNotFound},
		{"in the trash", admID, 2, idT, at(1500), addon.ErrNotFound},
		{"mounted", samID, 3, "", at(1500), addon.ErrHistoryUnavailable},
		{"never followed", samID, 4, "", at(1500), addon.ErrHistoryUnavailable},
		{"unknown viewer", 42, 2, idA, at(1500), addon.ErrNotFound},
	} {
		_, err := f.r.Children(ctx, tt.viewer, tt.space, tt.folder, tt.at)
		if !errors.Is(err, tt.want) {
			t.Errorf("%s: %v, want %v", tt.name, err, tt.want)
		}
		if errors.Is(err, addon.ErrBeforeFloor) && !errors.Is(tt.want, addon.ErrBeforeFloor) {
			t.Errorf("%s: tells the floor", tt.name)
		}
	}
}

func TestChildrenRootAndPath(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	got, err := f.r.Children(ctx, samID, 2, "", at(1050))
	if err != nil {
		t.Fatal(err)
	}
	// H is hidden from sam today; Q is listed (not hidden) though sam has no
	// access in it, as a listing of today shows it; N did not exist yet.
	if names(got.Items) != "A:same,Q:same" || got.Folder != nil {
		t.Errorf("root at 1050: %s", names(got.Items))
	}
	if strings.Join(got.AddedSince, ",") != idF2+","+idN {
		t.Errorf("added since: %v", got.AddedSince)
	}
	// F2 was inside Q at 1050: Q, which sam may not list, is left out of the
	// path; the administrator gets it.
	got, err = f.r.Children(ctx, samID, 2, idF2, at(1050))
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Path) != 0 || got.Folder.ParentID != idQ {
		t.Errorf("sam: path %+v folder %+v", got.Path, got.Folder)
	}
	got, _ = f.r.Children(ctx, admID, 2, idF2, at(1050))
	if len(got.Path) != 1 || got.Path[0].Name != "Q" {
		t.Errorf("admin: path %+v", got.Path)
	}
	// N was not there at 1500: the folder as it is now, nothing in it.
	got, err = f.r.Children(ctx, samID, 2, idN, at(1500))
	if err != nil || got.Folder == nil || got.Folder.Name != "N" || len(got.Items) != 0 {
		t.Errorf("not there then: %+v %v", got, err)
	}
}

func TestVersions(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	got, err := f.r.Versions(ctx, samID, idF1)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Versions) != 2 || !got.Floor.Equal(at(1000)) {
		t.Fatalf("versions = %+v", got)
	}
	cur, old := got.Versions[0], got.Versions[1]
	if !cur.Current || !cur.Until.IsZero() || !cur.At.Equal(at(2000)) || cur.ByName != "alex" || cur.By != alex {
		t.Errorf("current = %+v", cur)
	}
	if old.Current || !old.Until.Equal(at(2000)) || !old.Available || old.ID == cur.ID || old.By != 0 {
		t.Errorf("old = %+v", old)
	}
	again, _ := f.r.Versions(ctx, samID, idF1)
	if again.Versions[1].ID != old.ID {
		t.Error("a version keeps its id")
	}
	if f.reader(testKey).sealVersion(idF1, 1) != f.r.sealVersion(idF1, 1) {
		t.Error("an id survives a restart")
	}
	for _, tt := range []struct {
		name   string
		viewer addon.UserID
		id     string
		want   error
	}{
		{"not a uuid", samID, "x", addon.ErrInvalidRequest},
		{"a folder", samID, idA, addon.ErrNotFound},
		{"hidden today", samID, idX1, addon.ErrNotFound},
		{"no view", samID, idW, addon.ErrNotFound},
		{"another's personal space", samID, idP1, addon.ErrNotFound},
		{"admin, another's personal space", admID, idP1, addon.ErrNotFound},
		{"in the trash, read only", samID, idT, addon.ErrNotFound},
	} {
		if _, err := f.r.Versions(ctx, tt.viewer, tt.id); !errors.Is(err, tt.want) {
			t.Errorf("%s: %v, want %v", tt.name, err, tt.want)
		}
	}
	if got, err := f.r.Versions(ctx, admID, idT); err != nil || len(got.Versions) != 1 {
		t.Errorf("admin, file in the trash: %+v %v", got, err)
	}
	// kp is listed in history_blobs but not stored: available by the
	// database, ErrVersionGone when served (TestServeVersion).
	if got, err := f.r.Versions(ctx, alex, idP1); err != nil || len(got.Versions) != 2 || !got.Versions[1].Available {
		t.Errorf("owner: %+v %v", got, err)
	}
}

func TestOpenVersion(t *testing.T) {
	f := newFixture(t)
	id := f.r.sealVersion(idF1, 12)
	if got, err := f.r.OpenVersion(idF1, id); err != nil || got != 12 {
		t.Errorf("open = %d %v", got, err)
	}
	if _, err := f.r.OpenVersion(idR, id); !errors.Is(err, addon.ErrNotFound) {
		t.Errorf("another node: %v", err)
	}
	if _, err := f.reader(bytes.Repeat([]byte{8}, 32)).OpenVersion(idF1, id); !errors.Is(err, addon.ErrNotFound) {
		t.Errorf("another key: %v", err)
	}
	b := []byte(id)
	b[3] ^= 1
	for _, bad := range []string{"", "zz", string(b), id + "A"} {
		if _, err := f.r.OpenVersion(idF1, bad); !errors.Is(err, addon.ErrNotFound) {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

// serve runs ServeVersion and returns its error and answer.
func (f *fixture) serve(viewer addon.UserID, node, version string, download bool, query string, hdr map[string]string) (*httptest.ResponseRecorder, error) {
	req := httptest.NewRequestWithContext(f.t.Context(), http.MethodGet, "/x"+query, nil)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	return rec, f.r.ServeVersion(rec, req, viewer, node, version, download)
}

func versionAt(t *testing.T, f *fixture, viewer addon.UserID, node string, i int) string {
	t.Helper()
	got, err := f.r.Versions(t.Context(), viewer, node)
	if err != nil || len(got.Versions) <= i {
		t.Fatalf("versions of %s: %+v %v", node, got, err)
	}
	return got.Versions[i].ID
}

func TestServeVersion(t *testing.T) {
	f := newFixture(t)
	old := versionAt(t, f, samID, idF1, 1)
	rec, err := f.serve(samID, idF1, old, false, "", nil)
	if err != nil || rec.Body.String() != "old" {
		t.Fatalf("content: %v %q", err, rec.Body.String())
	}
	h := rec.Header()
	if h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Content-Security-Policy") != "sandbox; default-src 'none'" ||
		h.Get("Last-Modified") != at(1000).UTC().Format(http.TimeFormat) || !strings.Contains(h.Get("Content-Disposition"), "a.txt") ||
		h.Get("Cache-Control") != "private, no-cache" {
		t.Errorf("headers: %v", h)
	}
	rec, err = f.serve(samID, idF1, old, true, "?as=bogus", nil)
	if err != nil || h.Get("Content-Type") == "" || rec.Header().Get("Content-Type") != "application/octet-stream" ||
		!strings.HasPrefix(rec.Header().Get("Content-Disposition"), "attachment") || rec.Header().Get("Content-Security-Policy") != "sandbox" {
		t.Errorf("download: %v %v", err, rec.Header())
	}
	rec, err = f.serve(samID, idF1, old, false, "", map[string]string{"If-Modified-Since": at(1000).UTC().Format(http.TimeFormat)})
	if err != nil || rec.Code != http.StatusNotModified {
		t.Errorf("conditional: %v %d", err, rec.Code)
	}
	rec, err = f.serve(samID, idF1, old, false, "", map[string]string{"Range": "bytes=1-1"})
	if err != nil || rec.Code != http.StatusPartialContent || rec.Body.String() != "l" {
		t.Errorf("range: %v %d %q", err, rec.Code, rec.Body.String())
	}

	// w.txt: sam sees it listed (inherit cut, not hidden) but may not view it.
	wv := versionAt(t, f, admID, idW, 1)
	for _, tt := range []struct {
		name     string
		viewer   addon.UserID
		node, v  string
		download bool
		query    string
		want     error
	}{
		{"bad as", samID, idF1, old, false, "?as=html", addon.ErrInvalidRequest},
		{"not svg", samID, idF1, old, false, "?as=svg", addon.ErrInvalidRequest},
		{"empty id", samID, idF1, "", false, "", addon.ErrInvalidRequest},
		{"id of another node", samID, idR, old, false, "", addon.ErrNotFound},
		{"made-up id", samID, idF1, "AAAA", false, "", addon.ErrNotFound},
		{"content without view", samID, idW, wv, false, "", addon.ErrNotFound},
		{"download without view", samID, idW, wv, true, "", addon.ErrForbidden},
		{"hidden today", samID, idX1, wv, true, "", addon.ErrNotFound},
		{"another's personal space", admID, idP1, old, true, "", addon.ErrNotFound},
		{"line gone", samID, idF1, f.r.sealVersion(idF1, 99999), false, "", addon.ErrNotFound},
	} {
		if _, err := f.serve(tt.viewer, tt.node, tt.v, tt.download, tt.query, nil); !errors.Is(err, tt.want) {
			t.Errorf("%s: %v, want %v", tt.name, err, tt.want)
		}
	}
	if rec, err := f.serve(admID, idW, wv, true, "", nil); err != nil || rec.Body.String() != "w-old" {
		t.Errorf("admin download: %v", err)
	}
	// The content of p.txt's old version is listed but not stored.
	pv := versionAt(t, f, alex, idP1, 1)
	if _, err := f.serve(alex, idP1, pv, true, "", nil); !errors.Is(err, addon.ErrVersionGone) {
		t.Errorf("missing object: %v", err)
	}
	f.exec(`DELETE FROM history_blobs WHERE object_key = 'k1'`)
	if _, err := f.serve(samID, idF1, old, false, "", nil); !errors.Is(err, addon.ErrVersionGone) {
		t.Errorf("purged: %v", err)
	}
}

func TestActivity(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	points := func(a addon.HistoryActivity) string {
		var out []string
		for _, p := range a.Changes {
			out = append(out, fmt.Sprintf("%d:%d", p.At.Unix(), p.N))
		}
		return strings.Join(out, ",")
	}
	got, err := f.r.Activity(ctx, samID, 2, idA, time.Time{}, time.Time{}, 100)
	if err != nil {
		t.Fatal(err)
	}
	// g (narrowed, gone at 3000) is not sam's to see; w is (listed).
	if points(got) != "2000:1,2100:1,2200:1,2500:1,2600:1" || got.More || !got.Floor.Equal(at(1000)) {
		t.Errorf("sam: %s more %v", points(got), got.More)
	}
	got, _ = f.r.Activity(ctx, admID, 2, idA, time.Time{}, time.Time{}, 100)
	if points(got) != "2000:1,2100:1,2200:1,2500:1,2600:1,3000:1" {
		t.Errorf("admin: %s", points(got))
	}
	got, _ = f.r.Activity(ctx, samID, 2, idA, at(1), at(2200), 2)
	if points(got) != "2000:1,2100:1" || !got.More {
		t.Errorf("limit: %s more %v", points(got), got.More)
	}
	got, _ = f.r.Activity(ctx, samID, 2, idA, at(2200), at(2200), 10)
	if points(got) != "2200:1" || got.More {
		t.Errorf("one instant: %s", points(got))
	}
	got, _ = f.r.Activity(ctx, samID, 2, "", time.Time{}, time.Time{}, 10)
	if points(got) != "1100:1,2700:1" {
		t.Errorf("root: %s", points(got))
	}
	for _, tt := range []struct {
		name     string
		viewer   addon.UserID
		space    int64
		folder   string
		from, to time.Time
		limit    int
		want     error
	}{
		{"limit 0", samID, 2, idA, time.Time{}, time.Time{}, 0, addon.ErrInvalidRequest},
		{"limit too high", samID, 2, idA, time.Time{}, time.Time{}, 10001, addon.ErrInvalidRequest},
		{"to before from", samID, 2, idA, at(2000), at(1999), 10, addon.ErrInvalidRequest},
		{"hidden folder", samID, 2, idH, time.Time{}, time.Time{}, 10, addon.ErrNotFound},
		{"another's personal space", admID, 1, "", time.Time{}, time.Time{}, 10, addon.ErrNotFound},
		{"mounted", samID, 3, "", time.Time{}, time.Time{}, 10, addon.ErrHistoryUnavailable},
	} {
		if _, err := f.r.Activity(ctx, tt.viewer, tt.space, tt.folder, tt.from, tt.to, tt.limit); !errors.Is(err, tt.want) {
			t.Errorf("%s: %v, want %v", tt.name, err, tt.want)
		}
	}
}

func TestCounts(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	count := func(viewer addon.UserID, ids ...string) addon.HistoryCounts {
		t.Helper()
		c, err := f.r.Counts(ctx, viewer, ids)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	// sam reads only: "Delete forever" is not his, nothing counts, and his
	// trash is empty.
	if c := count(samID, idF1, idA); c != (addon.HistoryCounts{}) {
		t.Errorf("a.txt and A, sam reading: %+v", c)
	}
	if c, err := f.r.CountTrash(ctx, samID); err != nil || c != (addon.HistoryCounts{}) {
		t.Errorf("trash, sam (read only): %+v %v", c, err)
	}
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (2, '` + idA + `', 'user', 2, 'write')`)
	if c := count(samID, idF1); c.Versions != 1 || c.Bytes != 100 || c.Lines != 2 {
		t.Errorf("a.txt: %+v", c)
	}
	// A as sam, writing in A: a.txt (k1) and t.txt (kt, in the trash under
	// A: deleting A erases it too); not w.txt (not his to change), nor X's
	// x1.txt (X is hidden from sam).
	if c := count(samID, idA); c.Versions != 2 || c.Bytes != 111 || c.Lines != 7 {
		t.Errorf("A, sam: %+v", c)
	}
	if c := count(admID, idA); c.Versions != 4 || c.Bytes != 127 {
		t.Errorf("A, admin: %+v", c)
	}
	for _, ids := range [][]string{{idX}, {idX1}, {idP1}, {idNo}} {
		if c := count(samID, ids...); c != (addon.HistoryCounts{}) {
			t.Errorf("%v as sam: %+v", ids, c)
		}
	}
	if c := count(admID, idP1); c != (addon.HistoryCounts{}) {
		t.Errorf("admin, another's personal space: %+v", c)
	}
	if c := count(alex, idP1, idP1, idP); c.Versions != 1 || c.Bytes != 500 {
		t.Errorf("owner: %+v", c)
	}
	many := make([]string, addon.MaxCountIDs+1)
	for i := range many {
		many[i] = idNo
	}
	for _, ids := range [][]string{nil, many, {"x"}} {
		if _, err := f.r.Counts(ctx, samID, ids); !errors.Is(err, addon.ErrInvalidRequest) {
			t.Errorf("%d ids: %v", len(ids), err)
		}
	}
	if c, err := f.r.CountTrash(ctx, samID); err != nil || c.Versions != 1 || c.Bytes != 11 {
		t.Errorf("trash, sam writing in A: %+v %v", c, err)
	}
	if c, err := f.r.CountTrash(ctx, admID); err != nil || c.Versions != 1 || c.Bytes != 11 {
		t.Errorf("trash, admin: %+v %v", c, err)
	}
	if c, err := f.r.CountAll(ctx); err != nil || c.Versions != 5 || c.Bytes != 627 || c.Lines != 23 {
		t.Errorf("all: %+v %v", c, err)
	}
}

func TestUsage(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	show := func(u addon.HistoryUsage) string {
		var out []string
		for _, s := range u.Spaces {
			v := "-"
			if s.Versions != nil && s.Floor != nil {
				v = fmt.Sprintf("%d@%d", *s.Versions, s.Floor.Unix())
			}
			out = append(out, fmt.Sprintf("%d:%d:%s:%d", s.SpaceID, s.Bytes, v, s.CapBytes))
		}
		return strings.Join(out, ",")
	}
	u, err := f.r.Usage(ctx, admID)
	if err != nil {
		t.Fatal(err)
	}
	if show(u) != "1:500:-:500000,2:127:4@1000:0,5:0:0@1000:0" || u.UnquotedBytes == nil || *u.UnquotedBytes != 127 ||
		u.UnquotedMaxBytes == nil || *u.UnquotedMaxBytes != 0 {
		t.Errorf("admin: %s", show(u))
	}
	// sam: not alex's space, not the shared space 2 (narrowed), the open
	// space 5; no total.
	u, _ = f.r.Usage(ctx, samID)
	if show(u) != "5:0:0@1000:0" || u.UnquotedBytes != nil || u.UnquotedMaxBytes != nil {
		t.Errorf("sam: %s", show(u))
	}
	u, _ = f.r.Usage(ctx, alex)
	if show(u) != "1:500:1@1000:500000" {
		t.Errorf("alex: %s", show(u))
	}
	f.r.unquotedCap = func(context.Context) (int64, error) { return 42, nil }
	if u, _ := f.r.Usage(ctx, admID); *u.UnquotedMaxBytes != 42 {
		t.Error("the cap resolver")
	}
}

// TestCapsFollowTheEffectiveQuota: the cap of the old versions comes from
// the effective quota (#274), not only from the owner's own: a quota
// inherited from a group caps a personal space, a team space's own quota
// caps it.
func TestCapsFollowTheEffectiveQuota(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	f.exec(
		`UPDATE users SET quota_bytes = NULL WHERE id = 1`,
		`INSERT INTO groups (id, name, quota_bytes) VALUES (1, 'HR', 1000)`,
		`INSERT INTO group_members (group_id, user_id) VALUES (1, 1)`,
		`UPDATE spaces SET quota_bytes = 2000 WHERE id = 2`,
	)
	k := NewKeeper(Options{DB: f.db})
	room, err := k.Room(ctx)
	if err != nil {
		t.Fatal(err)
	}
	u, err := f.r.Usage(ctx, admID)
	if err != nil {
		t.Fatal(err)
	}
	want := map[int64]int64{1: quotaCap(1000), 2: quotaCap(2000)}
	got := map[int64]int64{}
	for _, s := range room.Spaces {
		got[s.SpaceID] = s.CapBytes
		if w, ok := want[s.SpaceID]; ok && s.HasQuota != (w != 0) {
			t.Errorf("room, space %d: HasQuota %v", s.SpaceID, s.HasQuota)
		}
	}
	shown := map[int64]int64{}
	for _, s := range u.Spaces {
		shown[s.SpaceID] = s.CapBytes
	}
	for id, w := range want {
		if c, ok := got[id]; !ok || c != w {
			t.Errorf("room, space %d: cap %d (listed %v), want %d", id, c, ok, w)
		}
		if c, ok := shown[id]; !ok || c != w {
			t.Errorf("usage, space %d: cap %d (listed %v), want %d", id, c, ok, w)
		}
	}
}

// TestUsageMatchesTheKeepersRoom: wired as D wires it, Usage shows the caps
// the purge applies (Keeper.Room): the default resolved for the spaces
// without a quota, and quotaCap for a quota too large for the plain
// formula.
func TestUsageMatchesTheKeepersRoom(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	f.exec(`UPDATE users SET quota_bytes = 9000000000000000000 WHERE id = 1`)
	k := NewKeeper(Options{DB: f.db, DefaultUnquotedMaxBytes: func(context.Context) int64 { return 7_000_000_000 }})
	f.r.unquotedCap = k.UnquotedCap
	room, err := k.Room(ctx)
	if err != nil {
		t.Fatal(err)
	}
	u, err := f.r.Usage(ctx, admID)
	if err != nil {
		t.Fatal(err)
	}
	if u.UnquotedMaxBytes == nil || *u.UnquotedMaxBytes != room.UnquotedMaxBytes || room.UnquotedMaxBytes != 7_000_000_000 {
		t.Errorf("common cap: usage %v, room %d", u.UnquotedMaxBytes, room.UnquotedMaxBytes)
	}
	caps := map[int64]int64{}
	for _, s := range room.Spaces {
		caps[s.SpaceID] = s.CapBytes
	}
	if len(u.Spaces) != len(room.Spaces) {
		t.Fatalf("spaces: usage %d, room %d", len(u.Spaces), len(room.Spaces))
	}
	for _, s := range u.Spaces {
		if s.CapBytes != caps[s.SpaceID] {
			t.Errorf("space %d: usage cap %d, room cap %d", s.SpaceID, s.CapBytes, caps[s.SpaceID])
		}
	}
	if caps[1] != 4_500_000_000_000_000_000 {
		t.Errorf("space 1: cap %d", caps[1])
	}
}
