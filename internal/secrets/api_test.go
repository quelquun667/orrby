package secrets

import (
	"context"
	"errors"
	"os"
	"reflect"
	"testing"
	"time"
)

func names(entries []Entry) []string {
	out := []string{}
	for _, e := range entries {
		out = append(out, e.Name)
	}
	return out
}

func TestList(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	s := e.open(t)
	start := time.Now().Add(-time.Second)
	for _, n := range []string{"s3.b.secret", "s3.a.key", "s3x.a.key", "addon.oidc.secret"} {
		mustDo(t, s.Put(ctx, n, NewValue(plain)))
	}

	all, err := s.List(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"addon.oidc.secret", "s3.a.key", "s3.b.secret", "s3x.a.key"}; !reflect.DeepEqual(names(all), want) {
		t.Errorf("List(\"\") = %v, want %v (never the check)", names(all), want)
	}
	for _, en := range all {
		if en.UpdatedAt.Before(start) || en.UpdatedAt.After(time.Now().Add(time.Second)) {
			t.Errorf("%s UpdatedAt = %v", en.Name, en.UpdatedAt)
		}
	}
	if got, _ := s.List(ctx, "s3."); !reflect.DeepEqual(names(got), []string{"s3.a.key", "s3.b.secret"}) {
		t.Errorf("List(s3.) = %v", names(got))
	}
	if got, _ := s.List(ctx, "nothing."); len(got) != 0 || got == nil {
		t.Errorf("List(nothing.) = %#v, want an empty slice", got)
	}
	for _, p := range []string{"_", "_key", "S3", "a b"} {
		if _, err := s.List(ctx, p); err == nil {
			t.Errorf("List(%q) accepted", p)
		}
	}

	// Names are not secret: a locked store still lists them.
	mustDo(t, os.Remove(e.keyPath))
	locked := e.open(t)
	if !locked.Locked() {
		t.Fatal("not locked")
	}
	if got, err := locked.List(ctx, ""); err != nil || len(got) != 4 {
		t.Errorf("List() on a locked store = %v, %v", names(got), err)
	}
}

func TestPutTxFollowsTheCallersTransaction(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	s := e.open(t)

	tx, err := e.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	mustDo(t, s.PutTx(ctx, tx, "s3.main.secret", NewValue(plain)))
	mustDo(t, tx.Rollback())
	if _, err := s.Get(ctx, "s3.main.secret"); !errors.Is(err, ErrNotFound) {
		t.Errorf("after rollback: Get() error = %v, want ErrNotFound", err)
	}

	tx, err = e.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	mustDo(t, s.PutTx(ctx, tx, "s3.main.secret", NewValue(plain)))
	if err := s.PutTx(ctx, tx, "_key_check", NewValue("x")); !errors.Is(err, ErrReservedName) {
		t.Errorf("PutTx(_key_check) error = %v", err)
	}
	mustDo(t, tx.Commit())
	if got, err := s.Get(ctx, "s3.main.secret"); err != nil || got.Reveal() != plain {
		t.Errorf("after commit: Get() = %v", err)
	}

	writeKey(t, e.keyPath, keySize)
	locked := e.open(t)
	tx, err = e.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := locked.PutTx(ctx, tx, "s3.main.other", NewValue("x")); !errors.Is(err, ErrWrongKey) {
		t.Errorf("PutTx() on a locked store error = %v, want ErrWrongKey", err)
	}
}

func TestDeletePrefix(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	s := e.open(t)
	for _, n := range []string{"addon.oidc.secret", "addon.oidc.key", "addon.oidcx.secret", "addon.ldap.password"} {
		mustDo(t, s.Put(ctx, n, NewValue(plain)))
	}

	for _, p := range []string{"", "_", "_key_check", "addon.oidc", "Addon."} {
		if n, err := s.DeletePrefix(ctx, p); err == nil || n != 0 {
			t.Errorf("DeletePrefix(%q) = %d, %v; want refused", p, n, err)
		}
	}
	if _, err := s.DeletePrefix(ctx, ""); !errors.Is(err, ErrInvalidName) {
		t.Errorf("DeletePrefix(\"\") error = %v, want ErrInvalidName", err)
	}
	if _, err := s.DeletePrefix(ctx, "_"); !errors.Is(err, ErrReservedName) {
		t.Errorf("DeletePrefix(_) error = %v, want ErrReservedName", err)
	}

	// Inside a transaction that rolls back, nothing goes.
	tx, err := e.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := s.DeletePrefixTx(ctx, tx, "addon.oidc."); err != nil || n != 2 {
		t.Errorf("DeletePrefixTx() = %d, %v; want 2", n, err)
	}
	mustDo(t, tx.Rollback())
	if got, _ := s.List(ctx, "addon."); len(got) != 4 {
		t.Errorf("after rollback: %v", names(got))
	}

	// On a locked store too, and the check stays.
	writeKey(t, e.keyPath, keySize)
	locked := e.open(t)
	if !locked.Locked() {
		t.Fatal("not locked")
	}
	if n, err := locked.DeletePrefix(ctx, "addon.oidc."); err != nil || n != 2 {
		t.Errorf("DeletePrefix() = %d, %v; want 2", n, err)
	}
	if got, _ := s.List(ctx, ""); !reflect.DeepEqual(names(got), []string{"addon.ldap.password", "addon.oidcx.secret"}) {
		t.Errorf("left %v", names(got))
	}
	if checkRow(t, e) == nil {
		t.Error("the check was deleted")
	}
}
