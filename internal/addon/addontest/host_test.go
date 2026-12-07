package addontest_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"testing"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/addontest"
)

func host() *addontest.Host {
	return &addontest.Host{
		AddonID: "notes",
		Files: map[string]addon.Node{
			"dir":  {ID: "dir", Name: "Projects", IsDir: true},
			"file": {ID: "file", ParentID: "dir", Name: "plan.txt"},
		},
		Content: map[string][]byte{"file": []byte("hello")},
		Levels: map[addon.UserID]map[string]access.Level{
			1: {"dir": access.Full, "file": access.Full},
			2: {"dir": access.Read},
		},
		Feed:   []addon.Change{{Seq: 5, NodeID: "file", Kind: addon.ChangeCreated}, {Seq: 6, NodeID: "file", Kind: addon.ChangeContent}},
		Oldest: 5,
	}
}

func TestFakeHostAccessAndNodes(t *testing.T) {
	ctx := context.Background()
	h := host()
	if ok, _ := h.Can(ctx, 2, "file", access.View); ok {
		t.Error("account 2 may view a file it has no level on")
	}
	if _, err := h.Nodes().Get(ctx, 2, "file"); !errors.Is(err, addon.ErrNotFound) {
		t.Errorf("Get without access: %v", err)
	}
	if p, err := h.Nodes().Path(ctx, 1, "file"); err != nil || p != "/Projects/plan.txt" {
		t.Errorf("Path = %q, %v", p, err)
	}
	r, err := h.Nodes().Open(ctx, "file")
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := io.ReadAll(r); string(b) != "hello" {
		t.Errorf("Open read %q", b)
	}
}

func TestFakeHostChangeFeed(t *testing.T) {
	ctx := context.Background()
	h := host()
	got, err := h.Changes(ctx, 5, 10)
	if err != nil || len(got) != 1 || got[0].Seq != 6 {
		t.Errorf("Changes(5) = %v, %v", got, err)
	}
	if _, err := h.Changes(ctx, 3, 10); !errors.Is(err, addon.ErrCursorExpired) {
		t.Errorf("Changes before the oldest kept: %v", err)
	}
	if last, _ := h.LastChange(ctx); last != 6 {
		t.Errorf("LastChange = %d", last)
	}
}

func TestFakeHostLinks(t *testing.T) {
	ctx := context.Background()
	h := host()
	links := h.Links()
	if err := links.Link(ctx, 2, "n1", "file"); !errors.Is(err, addon.ErrNotFound) {
		t.Errorf("linking a node the person cannot read: %v", err)
	}
	if err := links.Link(ctx, 1, "n1", "file"); err != nil {
		t.Fatal(err)
	}
	if err := links.Link(ctx, 1, "n1", "file"); err != nil {
		t.Fatal(err)
	}
	mine, _ := links.OfObject(ctx, 1, "n1")
	if len(mine) != 1 || mine[0].State != addon.LinkLive || mine[0].Path != "/Projects/plan.txt" {
		t.Errorf("OfObject for the owner = %+v", mine)
	}
	other, _ := links.OfObject(ctx, 2, "n1")
	if len(other) != 1 || other[0].State != addon.LinkUnavailable || other[0].Name != "" || other[0].NodeID != "" {
		t.Errorf("OfObject for someone who cannot read the file = %+v", other)
	}
	if err := links.UnlinkObject(ctx, "n1"); err != nil {
		t.Fatal(err)
	}
	if ids, _ := links.OfNode(ctx, 1, "file"); len(ids) != 0 {
		t.Errorf("links left after UnlinkObject: %v", ids)
	}
}

func TestFakeHostUnlink(t *testing.T) {
	ctx := context.Background()
	links := host().Links()
	if err := links.Link(ctx, 1, "n1", "file"); err != nil {
		t.Fatal(err)
	}
	if err := links.Link(ctx, 1, "n2", "file"); err != nil {
		t.Fatal(err)
	}
	mine, _ := links.OfObject(ctx, 1, "n1")
	if len(mine) != 1 {
		t.Fatalf("OfObject = %+v", mine)
	}
	if err := links.Unlink(ctx, "n2", mine[0].LinkID); err != nil {
		t.Fatal(err)
	}
	if ids, _ := links.OfNode(ctx, 1, "file"); len(ids) != 2 {
		t.Errorf("Unlink through another object took a link: %v", ids)
	}
	if err := links.Unlink(ctx, "n1", mine[0].LinkID); err != nil {
		t.Fatal(err)
	}
	if ids, _ := links.OfNode(ctx, 1, "file"); len(ids) != 1 || ids[0] != "n2" {
		t.Errorf("links after Unlink = %v, want n2 only", ids)
	}
}

func TestFakeHostSecrets(t *testing.T) {
	ctx := context.Background()
	s := host().Secrets()
	if err := s.Put(ctx, "token", addon.NewSecret("s3cr3t")); err != nil {
		t.Fatal(err)
	}
	v, err := s.Get(ctx, "token")
	if err != nil || v.Reveal() != "s3cr3t" {
		t.Fatalf("Get = %v, %v", v, err)
	}
	if out := fmt.Sprintf("%v %s %+v %#v", v, v, v, v); out != "[redacted] [redacted] [redacted] [redacted]" {
		t.Errorf("a secret printed as %q", out)
	}
	if err := s.Put(ctx, "../other", addon.NewSecret("x")); err == nil {
		t.Error("a field outside the addon's names was accepted")
	}
	_ = s.Delete(ctx, "token")
	if _, err := s.Get(ctx, "token"); !errors.Is(err, addon.ErrNotFound) {
		t.Errorf("Get after Delete: %v", err)
	}
}

// An account in Closed may no longer use the component (#78): its session
// is no longer alive and it gets no sync source; the others are untouched.
func TestHostClosed(t *testing.T) {
	ctx := t.Context()
	src := addontest.NewSyncSource(addon.SyncEvents)
	h := &addontest.Host{
		AddonID:  "caldav",
		Accounts: map[addon.UserID]addon.Account{1: {ID: 1}, 2: {ID: 2}},
		Sources:  []addon.SyncSource{src},
		Closed:   map[addon.UserID]bool{2: true},
	}
	for id, want := range map[addon.UserID]bool{1: true, 2: false} {
		if ok, err := h.SessionAlive(ctx, id, fmt.Sprintf("session-%d", id)); err != nil || ok != want {
			t.Errorf("SessionAlive(%d) = %v, %v; want %v", id, ok, err, want)
		}
		got, err := h.CalendarSyncFor(ctx, id)
		if err != nil || (len(got) == 1) != want {
			t.Errorf("CalendarSyncFor(%d) = %d sources, %v; want open %v", id, len(got), err, want)
		}
	}
	if got := h.CalendarSync(); len(got) != 1 {
		t.Errorf("CalendarSync = %d sources, want 1: it knows no account", len(got))
	}
}
