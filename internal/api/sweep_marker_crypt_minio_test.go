package api

import (
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/filecrypt"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/storage"
)

// markerMinioConfig is a fresh bucket on the test MinIO, under orrby/.
func markerMinioConfig(t *testing.T) storage.S3Config {
	t.Helper()
	endpoint := os.Getenv("ORRBY_TEST_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("ORRBY_TEST_S3_ENDPOINT is not set: no S3 service to test against")
	}
	cfg := storage.S3Config{
		Endpoint: endpoint, Bucket: fmt.Sprint("orrby-marker-", time.Now().UnixNano()), Prefix: "orrby/", PathStyle: true,
		AccessKey: secrets.NewValue(os.Getenv("ORRBY_TEST_S3_ACCESS_KEY")),
		SecretKey: secrets.NewValue(os.Getenv("ORRBY_TEST_S3_SECRET_KEY")),
	}
	if err := makeBucket(t, cfg); err != nil {
		t.Fatal(err)
	}
	return cfg
}

// newMarkerEnv is a server whose managed storage is the factory's S3 on cfg
// (it carries the Crypt), with a key in the ring.
func newMarkerEnv(t *testing.T, cfg storage.S3Config) (*testEnv, *storage.Crypt) {
	t.Helper()
	e, _ := newCryptEnv(t, storage.KindS3, func(f *storage.Factory) storage.Storage {
		s3, err := f.S3(cfg)
		if err != nil {
			t.Fatal(err)
		}
		return s3
	})
	c := e.srv.factory.Crypt()
	cryptRing(t, c)
	return e, c
}

// rawMarker reads the marker as stored, by an S3 without Crypt.
func rawMarker(t *testing.T, cfg storage.S3Config) string {
	t.Helper()
	plain, err := storage.NewS3(cfg)
	if err != nil {
		t.Fatal(err)
	}
	o, err := plain.Open(t.Context(), sweepMarkerKey)
	if err != nil {
		t.Fatalf("raw marker: %v", err)
	}
	defer func() { _ = o.Close() }()
	b, err := io.ReadAll(o)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestSweepMarkerAcrossEncryption (MinIO, M1 of the 1.12.0 review): the
// sweep's marker is plain in every state, written and read. A marker
// written in one state is read in the next one as the same token: the
// sweep goes on after an activation (it used to fail on "not an encrypted
// object" for ever) and after a deactivation (it used to read the sealed
// bytes as another database's token, hold, and renew the CalDAV sync).
func TestSweepMarkerAcrossEncryption(t *testing.T) {
	cases := []struct {
		name     string
		from, to filecrypt.State
	}{
		{"activation", filecrypt.StateOff, filecrypt.StateOn},
		{"deactivation", filecrypt.StateOn, filecrypt.StateOff},
		{"pass start", filecrypt.StateOff, filecrypt.StateEncrypting},
		{"decrypting", filecrypt.StateOn, filecrypt.StateDecrypting},
		{"pass end", filecrypt.StateEncrypting, filecrypt.StateOn},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := markerMinioConfig(t)
			e, c := newMarkerEnv(t, cfg)
			ctx := t.Context()
			st := e.srv.currentStorage()
			c.SetState(tc.from)
			if held, err := e.srv.rollSweepMarker(ctx, st); err != nil || held != "" {
				t.Fatalf("%s: roll = %q, %v", tc.from, held, err)
			}
			tok, _ := e.srv.sweepSetting(ctx, sweepTokenSetting)
			if raw := rawMarker(t, cfg); raw != tok || tok == "" {
				t.Fatalf("%s: marker stored as %q, want the plain token %q", tc.from, raw, tok)
			}
			c.SetState(tc.to)
			if mark, err := readSweepMarker(ctx, st); err != nil || mark != tok {
				t.Fatalf("%s: read = %q, %v; want %q", tc.to, mark, err, tok)
			}
			// The start of the server: a held roll would renew the sync.
			e.srv.markStorageAtStart(ctx)
			if done, _ := e.srv.sweepSetting(ctx, syncRenewedForSetting); done != "" {
				t.Fatalf("%s: the CalDAV sync was renewed for %q", tc.to, done)
			}
			if sw := e.srv.sweepOrphans(ctx); sw.Held != "" {
				t.Fatalf("%s: sweep held: %s", tc.to, sw.Held)
			}
			tok2, _ := e.srv.sweepSetting(ctx, sweepTokenSetting)
			if raw := rawMarker(t, cfg); raw != tok2 || tok2 == tok {
				t.Fatalf("%s: marker stored as %q, token %q (was %q)", tc.to, raw, tok2, tok)
			}
		})
	}
}

// TestSweepMarkerMoveTarget (MinIO): the marker a storage move writes on
// its target (freeze.go, WriteSweepMarker through the factory's S3, which
// carries the Crypt) is plain in state on, and read back as the token once
// the encryption is turned off.
func TestSweepMarkerMoveTarget(t *testing.T) {
	cfg := markerMinioConfig(t)
	e, c := newMarkerEnv(t, cfg)
	ctx := t.Context()
	tcfg := cfg
	tcfg.Prefix = "target/"
	target, err := e.srv.newS3(tcfg)
	if err != nil {
		t.Fatal(err)
	}
	c.SetState(filecrypt.StateOn)
	if err := (moveHost{s: e.srv}).WriteSweepMarker(ctx, target, "move-token"); err != nil {
		t.Fatal(err)
	}
	if raw := rawMarker(t, tcfg); raw != "move-token" {
		t.Fatalf("target marker stored as %q, want plain", raw)
	}
	for _, st := range []filecrypt.State{filecrypt.StateOn, filecrypt.StateOff, filecrypt.StateDecrypting} {
		c.SetState(st)
		if mark, err := readSweepMarker(ctx, target); err != nil || mark != "move-token" {
			t.Fatalf("%s: read = %q, %v", st, mark, err)
		}
	}
}

// TestParentMarkedEncrypted (MinIO): in state on, another installation's
// plain marker at a parent prefix still says "inside another installation"
// instead of failing to decrypt it.
func TestParentMarkedEncrypted(t *testing.T) {
	cfg := markerMinioConfig(t)
	e, c := newMarkerEnv(t, cfg)
	ctx := t.Context()
	other := cfg
	other.Prefix = "other/"
	plain, err := storage.NewS3(other)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := plain.Put(ctx, sweepMarkerKey, strings.NewReader("their-token")); err != nil {
		t.Fatal(err)
	}
	child := cfg
	child.Prefix = "other/inner/"
	for _, st := range []filecrypt.State{filecrypt.StateOn, filecrypt.StateEncrypting, filecrypt.StateOff} {
		c.SetState(st)
		marked, err := e.srv.parentMarked(ctx, child, "our-token")
		if err != nil || !marked {
			t.Fatalf("%s: parentMarked = %v, %v; want true", st, marked, err)
		}
		if marked, err := e.srv.parentMarked(ctx, child, "their-token"); err != nil || marked {
			t.Fatalf("%s: our own token: parentMarked = %v, %v; want false", st, marked, err)
		}
	}
}

// TestRenewSyncReadsPlainMarker (MinIO): renewSyncForOlderDatabase records
// the token of a marker written in state on, read in state off, not the
// bytes of a sealed object.
func TestRenewSyncReadsPlainMarker(t *testing.T) {
	cfg := markerMinioConfig(t)
	e, c := newMarkerEnv(t, cfg)
	ctx := t.Context()
	st := e.srv.currentStorage()
	c.SetState(filecrypt.StateOn)
	if err := writeSweepMarker(ctx, st, "older-token"); err != nil {
		t.Fatal(err)
	}
	c.SetState(filecrypt.StateOff)
	e.srv.renewSyncForOlderDatabase(ctx, st)
	if done, _ := e.srv.sweepSetting(ctx, syncRenewedForSetting); done != "older-token" {
		t.Fatalf("renewed for %q, want older-token", done)
	}
}
