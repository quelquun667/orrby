package api

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/space"
)

// A copy into a mounted space with "replace" (#110) trashes the item there
// in a transaction of its own, then puts the copy in its place on the disk.
// When the copy does not take the name (its placement fails, or its source
// went meanwhile), the item there comes back to its place, in the index as
// on the disk.

// refusingStager is a copyStager whose stages refuse their final rename and
// whose Write refuses every file, as a full disk would.
type refusingStager struct {
	copyStager
}

type refusingStage struct {
	space.Stage
}

func (s refusingStager) CopyStage(ctx context.Context, dir, id string) (copyStage, error) {
	st, err := s.copyStager.CopyStage(ctx, dir, id)
	if err != nil {
		return st, err
	}
	return refusingStage{Stage: st}, nil
}

func (refusingStage) Commit(string) error { return errors.New("the disk refused the rename") }

func (refusingStager) Write(context.Context, space.Ref, string, io.Reader, space.WriteOptions) (space.Ref, space.Entry, error) {
	return space.Ref{}, space.Entry{}, errors.New("the disk is full")
}

// wantBack checks that the item id is live at rel in the index and on the
// disk with content (a file) or with the file inside/old.txt (a folder),
// that nothing is left in .trash, and that the log says nothing failed.
func (c *copyMountEnv) wantBack(id, rel string, isDir bool, logs *bytes.Buffer) {
	c.t.Helper()
	if c.n(`SELECT count(*) FROM nodes WHERE id = ? AND deleted_at IS NULL AND rel_path = ?`, id, rel) != 1 {
		c.t.Errorf("%s is not live at %q in the index", id, rel)
	}
	if isDir {
		if c.n(`SELECT count(*) FROM nodes WHERE parent_id = ? AND deleted_at IS NULL`, id) != 1 {
			c.t.Errorf("the folder %s does not hold its file in the index", id)
		}
		rel += "/old.txt"
	}
	if b, err := os.ReadFile(filepath.Join(c.dir, rel)); err != nil || string(b) != "the old one" { // #nosec G304 -- a test folder
		c.t.Errorf("%s on the disk: %q, %v; want the old one", rel, b, err)
	}
	for _, f := range filesUnder(filepath.Join(c.dir, space.TrashDir)) {
		if filepath.Base(f) != ".orrby-trash-mark" {
			c.t.Errorf("left in .trash: %s", f)
		}
	}
	if c.n(`SELECT count(*) FROM nodes WHERE space_id = ? AND deleted_at IS NOT NULL`, c.mount) != 0 {
		c.t.Error("the index keeps items of the space in the trash")
	}
	if strings.Contains(logs.String(), "stays in the trash") {
		c.t.Errorf("logged: %s", logs.String())
	}
	c.noStage()
}

func TestCopyReplaceInAMountedSpacePlacementFails(t *testing.T) {
	for _, k := range []string{"folder", "file", "file in a folder"} {
		t.Run(k, func(t *testing.T) {
			var c *copyMountEnv
			isDir := k == "folder"
			name, rel, src := "x.txt", "x.txt", "fx"
			body := map[string]any{}
			switch k {
			case "folder":
				c = newCopyMountEnv(t, map[string]string{"Docs/old.txt": "the old one"})
				c.managedTree()
				name, rel, src = "Docs", "Docs", "docs"
			case "file":
				c = newCopyMountEnv(t, map[string]string{"x.txt": "the old one"})
				c.addFile("fx", c.home, "", "x.txt", "the new one")
			default:
				c = newCopyMountEnv(t, map[string]string{"Dest/x.txt": "the old one"})
				c.addFile("fx", c.home, "", "x.txt", "the new one")
				rel = "Dest/x.txt"
			}
			names := c.m.listNames(spacePath(c.mount))
			if k == "file in a folder" {
				dest := names["Dest"]
				body["parentId"] = dest
				names = c.m.listNames("/api/v1/nodes/" + dest + "/children")
			}
			oldID := names[name]
			if oldID == "" {
				t.Fatalf("no %s in the index: %v", name, names)
			}
			var logs bytes.Buffer
			c.srv.logger = slog.New(slog.NewTextHandler(&logs, nil))
			old := copyStagerFor
			t.Cleanup(func() { copyStagerFor = old })
			copyStagerFor = func(s *Server, id int64) (copyStager, error) {
				st, err := old(s, id)
				if err != nil {
					return nil, err
				}
				return refusingStager{copyStager: st}, nil
			}
			body["ids"], body["spaceId"], body["onConflict"] = []string{src}, c.mount, map[string]string{src: "replace"}
			rec := c.post(c.adminC, body)
			if rec.Code < http.StatusInternalServerError {
				t.Fatalf("copy: %d %s; want a failure", rec.Code, rec.Body)
			}
			c.wantBack(oldID, rel, isDir, &logs)
			if c.n(`SELECT count(*) FROM node_events WHERE node_id = ? AND type = 'restore'`, oldID) != 1 {
				t.Error("no restore in the history of the item that came back")
			}
		})
	}
}

// The source of the copy went between the plan and its placement: nothing
// takes the name, and the item there comes back.
func TestCopyReplaceInAMountedSpaceSourceGone(t *testing.T) {
	c := newCopyMountEnv(t, map[string]string{"x.txt": "the old one"})
	c.addFile("fx", c.home, "", "x.txt", "the new one")
	oldID := c.m.listNames(spacePath(c.mount))["x.txt"]
	var logs bytes.Buffer
	c.srv.logger = slog.New(slog.NewTextHandler(&logs, nil))
	copyBeforeCommit = func(context.Context, int) {
		c.m.exec(`DELETE FROM nodes WHERE id = 'fx'`)
	}
	t.Cleanup(func() { copyBeforeCommit = nil })
	rec := c.post(c.adminC, map[string]any{"ids": []string{"fx"}, "spaceId": c.mount, "onConflict": map[string]string{"fx": "replace"}})
	if rec.Code >= http.StatusInternalServerError {
		t.Fatalf("copy: %d %s", rec.Code, rec.Body)
	}
	c.wantBack(oldID, "x.txt", false, &logs)
}

// When the item there cannot come back (its name was taken on the disk
// meanwhile), it stays in the trash on both sides, and the log says so.
func TestCopyReplaceInAMountedSpaceCannotComeBack(t *testing.T) {
	c := newCopyMountEnv(t, map[string]string{"x.txt": "the old one"})
	c.addFile("fx", c.home, "", "x.txt", "the new one")
	oldID := c.m.listNames(spacePath(c.mount))["x.txt"]
	var logs bytes.Buffer
	c.srv.logger = slog.New(slog.NewTextHandler(&logs, nil))
	old := copyStagerFor
	t.Cleanup(func() { copyStagerFor = old })
	copyStagerFor = func(s *Server, id int64) (copyStager, error) {
		st, err := old(s, id)
		if err != nil {
			return nil, err
		}
		return takeNameStager{refusingStager{copyStager: st}, filepath.Join(c.dir, "x.txt")}, nil
	}
	rec := c.post(c.adminC, map[string]any{"ids": []string{"fx"}, "spaceId": c.mount, "onConflict": map[string]string{"fx": "replace"}})
	if rec.Code < http.StatusInternalServerError {
		t.Fatalf("copy: %d %s; want a failure", rec.Code, rec.Body)
	}
	if c.n(`SELECT count(*) FROM nodes WHERE id = ? AND deleted_at IS NOT NULL`, oldID) != 1 {
		t.Error("the item there is not in the trash of the index")
	}
	if b, err := os.ReadFile(filepath.Join(c.dir, "x.txt")); err != nil || string(b) != "someone else's" { // #nosec G304 -- a test folder
		t.Errorf("x.txt on the disk: %q, %v; want the file that took the name", b, err)
	}
	if !strings.Contains(logs.String(), "the replaced file stays in the trash") || !strings.Contains(logs.String(), "node="+oldID) {
		t.Errorf("the log does not say the item stays in the trash: %s", logs.String())
	}
}

// takeNameStager refuses as refusingStager does, after a file took the
// name at path on the disk.
type takeNameStager struct {
	refusingStager
	path string
}

func (s takeNameStager) Write(ctx context.Context, dir space.Ref, name string, r io.Reader, o space.WriteOptions) (space.Ref, space.Entry, error) {
	if err := os.WriteFile(s.path, []byte("someone else's"), 0o600); err != nil {
		return space.Ref{}, space.Entry{}, err
	}
	return s.refusingStager.Write(ctx, dir, name, r, o)
}
