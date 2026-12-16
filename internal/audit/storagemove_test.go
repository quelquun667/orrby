package audit

import (
	"errors"
	"testing"
	"time"
)

// The actions of the move of the storage (1.10.0): each keeps to its
// detail keys, and none ever takes an endpoint, a prefix, an S3 key or a
// file's name.
func TestCheckStorageMove(t *testing.T) {
	ev := func(a Action, d map[string]any) Event {
		return Event{At: time.Unix(1, 0), Actor: Actor{ID: 1, Name: "alex"}, Action: a,
			Target: Target{Kind: TargetStorage}, Details: d}
	}
	const key = "0f8fad5b-d9cb-469f-a165-70867728950e"
	good := []Event{
		ev(StorageMoveStarted, map[string]any{"from": "local", "to": "s3", "toBucket": "orrby-files", "objects": 12, "bytes": int64(1 << 40)}),
		ev(StorageMoveStarted, map[string]any{"from": "s3", "to": "local", "objects": 0, "bytes": 0}),
		ev(StorageMovePaused, map[string]any{"reason": "freeze_timeout"}),
		ev(StorageMoveResumed, nil),
		ev(StorageMoveProblemsApproved, map[string]any{"problems": 3}),
		ev(StorageMoveCancelled, map[string]any{"by": "admin"}),
		ev(StorageMoveCancelled, map[string]any{"by": "command"}),
		ev(StorageMoveFailed, map[string]any{"reason": "target_mismatch", "key": key}),
		ev(StorageMoveFailed, map[string]any{"reason": "target_refused", "key": "thumbs/" + key}),
		ev(StorageMoveSwitched, map[string]any{"from": "local", "to": "s3", "objects": 9, "bytes": 660, "seconds": 61.5, "problems": 0}),
		ev(StorageOldErased, map[string]any{"kind": "local", "objects": 9}),
		ev(StorageOldForgotten, map[string]any{"kind": "s3", "objects": 9}),
		ev(StorageOldForgotten, map[string]any{"kind": "s3", "objects": 9, "reason": "current_incomplete"}),
	}
	for _, e := range good {
		if err := Check(e); err != nil {
			t.Errorf("%s %v: %v", e.Action, e.Details, err)
		}
	}
	bad := []struct {
		e    Event
		want error
	}{
		{ev(StorageMoveStarted, map[string]any{"from": "local", "to": "s3", "endpoint": "https://s3.example.test"}), ErrDetailKey},
		{ev(StorageMoveStarted, map[string]any{"from": "local", "to": "s3", "prefix": "orrby/"}), ErrDetailKey},
		{ev(StorageMoveSwitched, map[string]any{"toBucket": "orrby-files"}), ErrDetailKey},
		{ev(StorageMoveStarted, map[string]any{"from": "ftp"}), ErrDetailValue},
		{ev(StorageMoveStarted, map[string]any{"objects": "12"}), ErrDetailValue},
		{ev(StorageMovePaused, map[string]any{"reason": "admin", "name": "x"}), ErrDetailKey},
		{ev(StorageMoveResumed, map[string]any{"reason": "admin"}), ErrDetailKey},
		{ev(StorageMoveProblemsApproved, map[string]any{"count": 3}), ErrDetailKey},
		{ev(StorageMoveCancelled, map[string]any{"by": "someone"}), ErrDetailValue},
		{ev(StorageMoveFailed, map[string]any{"key": "Rapport annuel.pdf"}), ErrDetailValue},
		{ev(StorageMoveFailed, map[string]any{"key": "mthumbs/" + key}), ErrDetailValue},
		{ev(StorageMoveFailed, map[string]any{"name": "Rapport annuel.pdf"}), ErrDetailKey},
		{ev(StorageOldErased, map[string]any{"kind": "s3", "bucket": "old"}), ErrDetailKey},
		{ev(StorageOldForgotten, map[string]any{"kind": "s3", "objects": 2, "key": key}), ErrDetailKey},
		{ev(StorageOldForgotten, map[string]any{"kind": true}), ErrDetailValue},
		// The reason is a known word, never a file's name (#125).
		{ev(StorageOldForgotten, map[string]any{"kind": "s3", "objects": 1, "reason": "Rapport annuel.pdf"}), ErrDetailValue},
		{ev(StorageOldForgotten, map[string]any{"kind": "s3", "objects": 1, "reason": ""}), ErrDetailValue},
		{ev(StorageMovePaused, map[string]any{"reason": "no such reason"}), ErrDetailValue},
		{ev(StorageMoveFailed, map[string]any{"reason": "Vacances 2025.mov"}), ErrDetailValue},
	}
	for _, c := range bad {
		if err := Check(c.e); !errors.Is(err, c.want) {
			t.Errorf("%s %v: %v, want %v", c.e.Action, c.e.Details, err, c.want)
		}
	}
	// The older storage action keeps its own rules.
	if err := Check(ev(StorageUpdate, map[string]any{"endpoint": "https://s3.example.test"})); err != nil {
		t.Errorf("storage.update: %v", err)
	}
	for a := range storageMoveDetails {
		if a.Area() != "storage" {
			t.Errorf("%s is not in the storage area", a)
		}
	}
	if len(storageMoveDetails) != 9 {
		t.Errorf("%d actions of the move, want 9", len(storageMoveDetails))
	}
}
