package api

import (
	"context"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/preview"
	"github.com/quelquun667/orrby/internal/scheduler"
)

// The preview workers take a heavy-job slot for each job: while the only
// slot is held elsewhere (an addon hashing a file), no job is even claimed;
// once it is given back, the jobs run.
func TestPreviewWorkersWaitForAHeavySlot(t *testing.T) {
	p := newPreviewEnv(t)
	p.addImage("a", p.alexSpace, "a.png", testPNG(t, 300, 300, 0xff), preview.PNG)
	p.addImage("b", p.alexSpace, "b.png", testPNG(t, 300, 300, 0xff), preview.PNG)
	slots := scheduler.NewSlots(1)
	srv, err := NewServer(Options{Logger: p.srv.logger, DB: p.db, Storage: p.st, UploadDir: t.TempDir(),
		PasswordParams: p.srv.params, HeavySlots: slots})
	if err != nil {
		t.Fatal(err)
	}
	srv.now = p.srv.now
	srv.storage = p.st
	held, err := slots.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); srv.RunPreviews(ctx) }()
	defer func() {
		cancel()
		<-done
	}()

	time.Sleep(300 * time.Millisecond)
	// A job that ran is deleted: both must still be there, never claimed.
	if n := p.count(`SELECT count(*) FROM preview_jobs WHERE running = 0 AND attempts = 0`); n != 2 {
		t.Fatalf("%d of 2 jobs left unclaimed while the only heavy slot was held", n)
	}
	held()
	deadline := time.Now().Add(10 * time.Second)
	for p.count(`SELECT count(*) FROM preview_jobs`) > 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	for _, id := range []string{"a", "b"} {
		if n := p.node(id); n.ThumbState != preview.StateReady {
			t.Errorf("%s = %q once the slot was free, want ready", id, n.ThumbState)
		}
	}
}
