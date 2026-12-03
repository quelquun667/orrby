package api

import (
	"database/sql"
	"errors"
	"testing"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/db/store"
)

// filesEnv is a set-up instance with the admin, a user "alex", their
// personal spaces, and a mounted read-only space.
type filesEnv struct {
	*testEnv
	admin, alex           store.User
	adminSpace, alexSpace int64
	mountedSpace          int64
}

func newFilesEnv(t *testing.T, opts ...func(*Options)) *filesEnv {
	t.Helper()
	e := newEnv(t, opts...)
	cookie := e.setupAdmin()
	alexID := e.createUser(cookie, "alex", false)
	f := &filesEnv{testEnv: e}
	var err error
	if f.admin, err = e.srv.q.GetUserByUsername(t.Context(), "admin"); err != nil {
		t.Fatal(err)
	}
	if f.alex, err = e.srv.q.GetUserByID(t.Context(), alexID); err != nil {
		t.Fatal(err)
	}
	for _, u := range []struct {
		id  int64
		out *int64
	}{{f.admin.ID, &f.adminSpace}, {alexID, &f.alexSpace}} {
		sp, err := e.srv.q.GetPersonalSpace(t.Context(), sql.NullInt64{Int64: u.id, Valid: true})
		if err != nil {
			t.Fatal(err)
		}
		*u.out = sp.ID
	}
	e.exec(`INSERT INTO spaces (id, name, type, root_path, read_only) VALUES (100, 'Films', 'mounted', '/mnt/films', 1)`)
	f.mountedSpace = 100
	return f
}

// addNode inserts a node directly; parent "" is the space root.
func (f *filesEnv) addNode(id string, space int64, parent, name string, isDir bool) {
	f.t.Helper()
	var p any
	if parent != "" {
		p = parent
	}
	f.exec(`INSERT INTO nodes (id, space_id, parent_id, name, is_dir) VALUES (?, ?, ?, ?, ?)`, id, space, p, name, isDir)
}

func TestAccessFolder(t *testing.T) {
	f := newFilesEnv(t)
	ctx := t.Context()
	q := f.srv.q
	f.addNode("docs", f.alexSpace, "", "Docs", true)
	f.addNode("work", f.alexSpace, "docs", "Work", true)
	f.addNode("cv", f.alexSpace, "work", "cv.pdf", false)
	f.addNode("old", f.alexSpace, "", "Old", true)
	f.exec(`UPDATE nodes SET deleted_at = 1 WHERE id = 'old'`)

	// The owner has full control, at the root and in a folder, with the path.
	fa, err := accessFolder(ctx, q, f.alex, f.alexSpace, "")
	if err != nil || fa.Level != access.Full || fa.Folder != nil || len(fa.Path) != 0 {
		t.Fatalf("root for alex = %+v, %v", fa, err)
	}
	fa, err = accessFolder(ctx, q, f.alex, f.alexSpace, "work")
	if err != nil || fa.Level != access.Full || fa.Folder.ID != "work" {
		t.Fatalf("Docs/Work for alex = %+v, %v", fa, err)
	}
	if len(fa.Path) != 2 || fa.Path[0].ID != "docs" || fa.Path[1].ID != "work" {
		t.Errorf("path = %v, want Docs then Work", fa.Path)
	}
	if len(fa.Chain) != 3 {
		t.Errorf("chain has %d entries, want Work, Docs and the root", len(fa.Chain))
	}

	// Not found: someone else's personal space (admins included), a file, a
	// trashed folder, a folder of another space, unknown ids.
	for _, c := range []struct {
		name   string
		user   store.User
		space  int64
		folder string
	}{
		{"admin in alex's space", f.admin, f.alexSpace, ""},
		{"admin in alex's folder", f.admin, f.alexSpace, "docs"},
		{"a file", f.alex, f.alexSpace, "cv"},
		{"a trashed folder", f.alex, f.alexSpace, "old"},
		{"a folder of another space", f.admin, f.adminSpace, "docs"},
		{"an unknown folder", f.alex, f.alexSpace, "nope"},
		{"an unknown space", f.alex, 999, ""},
		{"a mounted space without access", f.alex, f.mountedSpace, ""},
	} {
		if _, err := accessFolder(ctx, q, c.user, c.space, c.folder); !errors.Is(err, errNodeNotFound) {
			t.Errorf("%s: error = %v, want errNodeNotFound", c.name, err)
		}
	}

	// A read-only space caps even an admin at read.
	fa, err = accessFolder(ctx, q, f.admin, f.mountedSpace, "")
	if err != nil || fa.Level != access.Read {
		t.Errorf("read-only mounted space for the admin = %v, %v; want read", fa.Level, err)
	}
	// An access entry on the root opens a mounted space to a user.
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (100, NULL, 'user', ?, 'write')`, f.alex.ID)
	if fa, err = accessFolder(ctx, q, f.alex, f.mountedSpace, ""); err != nil || fa.Level != access.Read {
		t.Errorf("mounted space with a write entry, read-only = %v, %v; want read", fa.Level, err)
	}
}

// A folder hidden from people without access hides what is inside it too.
func TestAccessFolderHidden(t *testing.T) {
	f := newFilesEnv(t)
	f.exec(`UPDATE spaces SET read_only = 0 WHERE id = 100`)
	f.addNode("pub", f.mountedSpace, "", "Public", true)
	f.addNode("hr", f.mountedSpace, "pub", "HR", true)
	f.addNode("pay", f.mountedSpace, "hr", "Pay", true)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (100, NULL, 'user', ?, 'read')`, f.alex.ID)
	f.exec(`UPDATE nodes SET hidden_without_access = 1, inherit_acl = 0 WHERE id = 'hr'`)

	ctx := t.Context()
	if _, err := accessFolder(ctx, f.srv.q, f.alex, f.mountedSpace, "pub"); err != nil {
		t.Fatalf("Public = %v, want visible", err)
	}
	for _, id := range []string{"hr", "pay"} {
		if _, err := accessFolder(ctx, f.srv.q, f.alex, f.mountedSpace, id); !errors.Is(err, errNodeNotFound) {
			t.Errorf("%s: error = %v, want errNodeNotFound", id, err)
		}
	}
	fa, err := accessFolder(ctx, f.srv.q, f.admin, f.mountedSpace, "pay")
	if err != nil || fa.Level != access.Full {
		t.Errorf("the admin in HR/Pay = %v, %v; want full", fa.Level, err)
	}
}

func TestCreateNode(t *testing.T) {
	f := newFilesEnv(t)
	ctx := t.Context()
	q := f.srv.q
	f.addNode("docs", f.alexSpace, "", "Docs", true)
	f.addNode("gone", f.alexSpace, "docs", "photo.jpg", false)
	f.exec(`UPDATE nodes SET deleted_at = 1 WHERE id = 'gone'`)

	base := newNode{SpaceID: f.alexSpace, ParentID: "docs", Name: "photo.jpg", Size: 10, Mime: "image/jpeg",
		ObjectKey: "0b5c2e3a-9f1d-4c6b-8a7e-2d4f6a8c0e1b", UserID: f.alex.ID, Now: f.clock}
	// A trashed file does not hold its name.
	first, err := createNode(ctx, q, base)
	if err != nil || first.Name != "photo.jpg" || first.ParentID.String != "docs" || !first.ObjectKey.Valid {
		t.Fatalf("createNode() = %+v, %v", first, err)
	}
	if _, err := createNode(ctx, q, base); err == nil {
		t.Fatal("createNode() with a used name = nil error")
	} else {
		var ae *apiError
		if !errors.As(err, &ae) || ae.code != "validation" || ae.fields["name"] != "taken" {
			t.Fatalf("createNode() with a used name = %v, want 422 name: taken", err)
		}
	}
	base.Rename = true
	second, err := createNode(ctx, q, base)
	if err != nil || second.Name != "photo (2).jpg" {
		t.Fatalf("createNode(Rename) = %q, %v; want photo (2).jpg", second.Name, err)
	}
	folder, err := createNode(ctx, q, newNode{SpaceID: f.alexSpace, Name: "Docs", IsDir: true, Rename: true, UserID: f.alex.ID, Now: f.clock})
	if err != nil || folder.Name != "Docs (2)" || folder.ParentID.Valid || folder.ObjectKey.Valid {
		t.Fatalf("folder at the root = %+v, %v; want Docs (2)", folder, err)
	}
	if n := f.count(`SELECT count(*) FROM node_events WHERE type = 'create' AND user_id = ?`, f.alex.ID); n != 3 {
		t.Errorf("%d create events, want 3", n)
	}
	if n := f.count(`SELECT count(*) FROM node_events WHERE node_id = ? AND object_key IS NOT NULL AND size = 10`, second.ID); n != 1 {
		t.Errorf("the file's create event lacks its object key or size")
	}
}

func TestNodeJSON(t *testing.T) {
	f := newFilesEnv(t)
	f.addNode("docs", f.alexSpace, "", "Docs", true)
	f.addNode("cv", f.alexSpace, "docs", "cv.pdf", false)
	docs, _ := f.srv.q.GetNode(t.Context(), "docs")
	cv, _ := f.srv.q.GetNode(t.Context(), "cv")
	if j := toNodeJSON(docs, 1); j.ParentID != nil || j.ChildCount == nil || *j.ChildCount != 1 {
		t.Errorf("folder JSON = %+v", j)
	}
	if j := toNodeJSON(cv, 0); j.ParentID == nil || *j.ParentID != "docs" || j.ChildCount != nil {
		t.Errorf("file JSON = %+v", j)
	}
}
