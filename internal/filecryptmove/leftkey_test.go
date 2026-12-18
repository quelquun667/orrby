package filecryptmove

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/filecrypt"
	"github.com/quelquun667/orrby/internal/secrets"
)

// toOn encrypts one object: the row on, the files key in the vault.
func (v *env) toOn() {
	v.t.Helper()
	v.file("a-file", 70_000)
	v.start(filecrypt.StateEncrypting)
	v.run(in("on"))
}

// hasKey tells whether files.key.<v.keyID> is in the vault.
func (v *env) hasKey() bool {
	v.t.Helper()
	_, err := v.h.vault.Get(v.ctx, "files.key."+v.keyID)
	if err != nil && !errors.Is(err, secrets.ErrNotFound) {
		v.t.Fatal(err)
	}
	return err == nil
}

// TestPassDecryptEndSurvivesStop: the loop's ctx ends between off written
// and the end of the pass (a server stop): the files key still leaves the
// vault, and the journal line is written on a live ctx.
func TestPassDecryptEndSurvivesStop(t *testing.T) {
	v := newEnv(t)
	v.toOn()
	v.start(filecrypt.StateDecrypting)
	ctx, cancel := context.WithCancel(v.ctx)
	defer cancel()
	var hit atomic.Bool
	v.e.at = func(step, _ string) bool {
		if step == "finished" && hit.CompareAndSwap(false, true) {
			cancel()
		}
		return false
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		v.e.Run(ctx)
	}()
	select {
	case <-done:
	case <-time.After(limit()):
		cancel()
		<-done
		t.Fatalf("the pass did not end: %+v", v.row())
	}
	_ = v.e.waitObjects(v.ctx)
	if !hit.Load() || v.row().State != "off" {
		t.Fatalf("stopped at %v, row %+v", hit.Load(), v.row())
	}
	if v.hasKey() {
		t.Fatal("the files key is still in the vault after a stop at the end")
	}
	if !slices.Contains(v.h.actions(), audit.StorageFilesDecryptionFinished) || len(v.h.lostAudits) != 0 {
		t.Fatalf("journal %v, lines on an ended ctx %v", v.h.actions(), v.h.lostAudits)
	}
}

// TestBootDropsLeftFilesKey: a crash between off written and the key
// removed leaves the key; the next Boot removes it, with an Info line.
func TestBootDropsLeftFilesKey(t *testing.T) {
	v := newEnv(t)
	v.toOn()
	v.e.at = func(step, _ string) bool { return step == "finished" }
	v.start(filecrypt.StateDecrypting)
	v.run(in("off"))
	if !v.hasKey() {
		t.Fatal("the crash point removed the key: the test proves nothing")
	}
	// Put in the same second as the end: still a leftover.
	v.exec(`UPDATE secrets SET updated_at = (SELECT finished_at FROM files_crypt WHERE id = 1) WHERE name = ?`, "files.key."+v.keyID)
	v.e.at = nil
	var logs bytes.Buffer
	v.h.logw = &logs
	v.e.Boot(v.ctx)
	if v.hasKey() {
		t.Fatal("Boot left the files key of the pass towards off in the vault")
	}
	if l := logs.String(); !strings.Contains(l, "level=INFO") || !strings.Contains(l, "removed a files key left") ||
		!strings.Contains(l, v.keyID) {
		t.Fatalf("log %q", l)
	}
}

// TestBootKeepsFilesKeys: Boot removes no key that is not a leftover: the
// key made for an activation not started (off, key_id set), a key put
// after the end of the last pass, a key with no pass ever ended, and any
// key outside state off.
func TestBootKeepsFilesKeys(t *testing.T) {
	now := time.Now().Unix()
	for _, c := range []struct {
		name, state, keyID string
		finished           any
	}{
		{"made for an activation", "off", "own", now + 100},
		{"put after the end", "off", "", now - 100},
		{"no pass ended", "off", "", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			v := newEnv(t)
			id := ""
			if c.keyID == "own" {
				id = v.keyID
			}
			v.exec(`UPDATE files_crypt SET state = ?, key_id = ?, finished_at = ? WHERE id = 1`, c.state, id, c.finished)
			v.e.Boot(v.ctx)
			if !v.hasKey() {
				t.Fatal("Boot removed a files key that no pass left")
			}
		})
	}
	t.Run("state on", func(t *testing.T) {
		// Another key of the ring (a rotation), older than the end: kept
		// outside state off.
		v := newEnv(t)
		v.toOn()
		other := "files.key.0123456789abcdef"
		if err := v.h.vault.Put(v.ctx, other, secrets.NewValue("not a key")); err != nil {
			t.Fatal(err)
		}
		v.exec(`UPDATE files_crypt SET finished_at = ? WHERE id = 1`, now+100)
		v.e.Boot(v.ctx)
		if _, err := v.h.vault.Get(v.ctx, other); err != nil || !v.hasKey() {
			t.Fatalf("Boot removed a key in state on: %v", err)
		}
	})
}
