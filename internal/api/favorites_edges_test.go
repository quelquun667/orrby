package api

import (
	"errors"
	"net/http"
	"testing"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/space"
)

// canReadNode is the second line of defence behind accessNode: a level that
// does not read the node refuses it, whatever accessNode returned.
func TestCanReadNode(t *testing.T) {
	for _, c := range []struct {
		name  string
		isDir bool
		level access.Level
		want  bool
	}{
		{"file, no access", false, access.None, false},
		{"file, drop", false, access.Drop, false},
		{"file, read", false, access.Read, true},
		{"file, write", false, access.Write, true},
		{"folder, no access", true, access.None, false},
		{"folder, drop", true, access.Drop, false},
		{"folder, read", true, access.Read, true},
		{"folder, full", true, access.Full, true},
	} {
		na := nodeAccess{Node: store.Node{IsDir: c.isDir}, Level: c.level}
		if got := canReadNode(na); got != c.want {
			t.Errorf("%s: canReadNode = %v, want %v", c.name, got, c.want)
		}
	}
}

// The recent files of the home page carry the star at once: the memo of the
// home page's answer is dropped when a star changes.
func TestFavoriteStarShowsOnHomeRecent(t *testing.T) {
	f := newFilesTest(t)
	f.addFile("a", f.alexSpace, "", "a.txt", "a")
	starOf := func() bool {
		t.Helper()
		home := decodeAs[homeBody](t, f.do(http.MethodGet, "/api/v1/home?recent=5", nil, withCookie(f.alexC)))
		if len(home.Recent) != 1 {
			t.Fatalf("home recent = %s, want a.txt", recentNames(home.Recent))
		}
		return home.Recent[0].Favorite
	}
	if starOf() {
		t.Fatal("a star on a file nobody starred")
	}
	f.star("a") // within the home memo's time to live
	if !starOf() {
		t.Error("home page after the star: no star (stale answer)")
	}
	wantStatus(t, f.do(http.MethodDelete, "/api/v1/favorites/a", nil, withCookie(f.alexC)), http.StatusNoContent)
	if starOf() {
		t.Error("home page after the unstar: still starred (stale answer)")
	}
}

// Favorites in a mounted space follow its availability and its hidden
// names; a lone file in the trash is back with a restore; access removed,
// a deleted space and the admin's own view are judged per person.
func TestFavoritesMountedTrashSpaceAndAdmin(t *testing.T) {
	f := newFilesTest(t)
	f.exec(`INSERT INTO spaces (id, name, type, root_path) VALUES (300, 'Films', 'mounted', '/mnt/films')`)
	f.exec(`INSERT OR IGNORE INTO mounts (space_id, state) VALUES (300, 'ready')`)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (300, NULL, 'user', ?, 'read')`, f.alex.ID)
	f.exec(`INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size, mime, rel_path, mtime) VALUES
		('film', 300, NULL, 'film.mkv', 0, 5, 'video/x-matroska', 'film.mkv', 1),
		('dot', 300, NULL, '.hidden.mkv', 0, 5, 'video/x-matroska', '.hidden.mkv', 1)`)
	f.addFile("mine", f.alexSpace, "", "mine.txt", "m")
	f.addFile("solo", f.alexSpace, "", "solo.txt", "s")
	f.exec(`INSERT INTO favorites (user_id, node_id, created_at) VALUES (?, 'film', 1), (?, 'dot', 2), (?, 'mine', 3)`,
		f.alex.ID, f.alex.ID, f.alex.ID)
	f.star("solo")
	f.exec(`UPDATE favorites SET created_at = 4 WHERE node_id = 'solo'`)

	// Offline (no mounts manager, then a mount that does not open): the
	// mounted space's favorites are left out, the others stay.
	if names := favoriteNames(f.favorites()); names != "solo.txt,mine.txt" {
		t.Errorf("offline = %s, want solo.txt,mine.txt", names)
	}
	f.srv.openMount = func(int64) (space.Space, error) { return nil, errors.New("offline") }
	if names := favoriteNames(f.favorites()); names != "solo.txt,mine.txt" {
		t.Errorf("offline by error = %s", names)
	}
	// Online: the name starting with a dot stays hidden.
	f.srv.openMount = func(int64) (space.Space, error) { return nil, nil }
	if names := favoriteNames(f.favorites()); names != "solo.txt,mine.txt,film.mkv" {
		t.Errorf("online = %s, want solo.txt,mine.txt,film.mkv", names)
	}
	// Unless the mount shows its hidden names.
	f.exec(`UPDATE mounts SET show_hidden = 1 WHERE space_id = 300`)
	if names := favoriteNames(f.favorites()); names != "solo.txt,mine.txt,.hidden.mkv,film.mkv" {
		t.Errorf("show_hidden = %s", names)
	}
	f.exec(`UPDATE mounts SET show_hidden = 0 WHERE space_id = 300`)

	// A lone file in the trash is hidden, and back with its restore.
	wantStatus(t, f.do(http.MethodDelete, "/api/v1/nodes/solo", nil, withCookie(f.alexC)), http.StatusNoContent)
	if names := favoriteNames(f.favorites()); names != "mine.txt,film.mkv" {
		t.Errorf("solo in the trash = %s", names)
	}
	wantStatus(t, f.do(http.MethodPost, "/api/v1/nodes/solo/restore", nil, withCookie(f.alexC)), http.StatusOK)
	if names := favoriteNames(f.favorites()); names != "solo.txt,mine.txt,film.mkv" {
		t.Errorf("solo restored = %s", names)
	}

	// The admin: a stranger's personal space is out of reach (404, no star),
	// the mounted space he reads is his to star, and his stars are his own.
	wantError(t, f.do(http.MethodPut, "/api/v1/favorites/mine", nil, withCookie(f.adminC)), http.StatusNotFound, "not_found")
	wantStatus(t, f.do(http.MethodPut, "/api/v1/favorites/film", nil, withCookie(f.adminC)), http.StatusNoContent)
	rec := f.do(http.MethodGet, "/api/v1/favorites", nil, withCookie(f.adminC))
	wantStatus(t, rec, http.StatusOK)
	if names := favoriteNames(decodeAs[favoritesBody](t, rec).Favorites); names != "film.mkv" {
		t.Errorf("admin favorites = %s, want film.mkv", names)
	}

	// Access removed: the mounted favorite leaves alex's list, kept in the base.
	f.exec(`DELETE FROM acl_entries WHERE space_id = 300`)
	if names := favoriteNames(f.favorites()); names != "solo.txt,mine.txt" {
		t.Errorf("without access = %s", names)
	}
	if n := f.count(`SELECT count(*) FROM favorites WHERE user_id = ?`, f.alex.ID); n != 4 {
		t.Errorf("%d favorites kept, want 4", n)
	}

	// A space deleted for good takes its nodes and their favorites.
	f.exec(`DELETE FROM spaces WHERE id = 300`)
	if n := f.count(`SELECT count(*) FROM favorites WHERE node_id IN ('film', 'dot')`); n != 0 {
		t.Errorf("%d favorites of a deleted space left", n)
	}
	if names := favoriteNames(f.favorites()); names != "solo.txt,mine.txt" {
		t.Errorf("space deleted = %s", names)
	}
}
