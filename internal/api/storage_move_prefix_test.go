package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/checkup"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/storage"
	"github.com/quelquun667/orrby/internal/storagemove"
)

// A move target's prefix typed now: no control character, no "." or ".."
// segment, no "thumbs" or UUID segment (1.10.0 review, F-1 and B-1). Each
// form the review's probe sent; both the check and the start refuse it.
func TestMoveTargetPrefixRules(t *testing.T) {
	e, admin, fm, _ := newMoveEnv(t)
	for _, p := range []string{
		"a/\x1b[31m/", "a/\nb", "a/../b/", "..", "a/./b",
		"thumbs/", "x/thumbs", "x/11111111-1111-4111-8111-111111111111/", "00000000-0000-0000-0000-000000000000",
	} {
		for _, route := range []string{"/api/v1/admin/storage/move/check", "/api/v1/admin/storage/move"} {
			d := wantError(t, e.do(http.MethodPost, route, s3MoveBody(p, true), withCookie(admin)), http.StatusUnprocessableEntity, "validation")
			if d.Fields["target.s3.prefix"] != "invalid" {
				t.Errorf("%s %q: fields = %v", route, p, d.Fields)
			}
		}
	}
	if fm.count("start") != 0 {
		t.Fatal("a refused target started a move")
	}
	// "%2e%2e" is a plain name for S3, and "x/thumbsup" no key's segment.
	for _, p := range []string{"%2e%2e/", "x/thumbsup/"} {
		rec := e.do(http.MethodPost, "/api/v1/admin/storage/move/check", s3MoveBody(p, false), withCookie(admin))
		wantStatus(t, rec, http.StatusOK)
	}
}

// The setup's S3 storage follows the same rule (validateSetup, then
// newStorageS3Config); the backup copy's bucket only the first half.
func TestSetupStoragePrefixRules(t *testing.T) {
	var req setupRequest
	req.Storage.Backend = storage.KindS3
	req.Storage.S3 = &s3Input{Endpoint: "https://s3.example.com", Region: "us-east-1", Bucket: "orrby-files",
		Prefix: "x/thumbs", AccessKey: "a", SecretKey: "b"}
	fields, _ := validateSetup(req, t.TempDir(), t.TempDir())
	if fields["storage.s3.prefix"] != "invalid" {
		t.Errorf("setup x/thumbs: fields = %v", fields)
	}
	e, _, _, _ := newMoveEnv(t)
	in := *req.Storage.S3
	if _, f := e.srv.newStorageS3Config(t.Context(), &in, "storage.s3."); f["storage.s3.prefix"] != "invalid" {
		t.Errorf("newStorageS3Config x/thumbs: %v", f)
	}
	if _, f := e.srv.newS3Config(t.Context(), &in, "s3."); f["s3.prefix"] != "" {
		t.Errorf("newS3Config x/thumbs (a backup copy): %v", f)
	}
	in.Prefix = "a/../b"
	if _, f := e.srv.newS3Config(t.Context(), &in, "s3."); f["s3.prefix"] != "invalid" {
		t.Errorf("newS3Config a/../b: %v", f)
	}
	// The backup copy's settings, by the route: "a/../b" refused,
	// "x/thumbs" kept (archives are not object keys).
	o := newOffsiteEnv(t)
	d := wantError(t, o.put(offsiteBody(true, 1, "a/../b")), http.StatusUnprocessableEntity, "validation")
	if d.Fields["s3.prefix"] != "invalid" {
		t.Errorf("offsite a/../b: fields = %v", d.Fields)
	}
	wantStatus(t, o.put(offsiteBody(true, 1, "x/thumbs")), http.StatusOK)
	// A restore reads where an older copy wrote: Validate alone.
	if _, f := e.srv.s3Config(t.Context(), &in, "s3."); f["s3.prefix"] != "" {
		t.Errorf("s3Config a/../b (a restore): %v", f)
	}
}

func corbMinIO(t *testing.T) storage.S3Config {
	t.Helper()
	endpoint := os.Getenv("ORRBY_TEST_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("ORRBY_TEST_S3_ENDPOINT is not set: no S3 service to test against")
	}
	cfg := storage.S3Config{Endpoint: endpoint, Region: "us-east-1", Bucket: "cor-b1100-" + fmt.Sprint(time.Now().UnixNano()),
		PathStyle: true, AccessKey: secrets.NewValue(os.Getenv("ORRBY_TEST_S3_ACCESS_KEY")),
		SecretKey: secrets.NewValue(os.Getenv("ORRBY_TEST_S3_SECRET_KEY"))}
	if err := makeBucket(t, cfg); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func s3At(t *testing.T, cfg storage.S3Config, prefix string) *storage.S3 {
	t.Helper()
	cfg.Prefix = prefix
	st, err := storage.NewS3(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func moveTargetAt(cfg storage.S3Config, prefix string) moveTarget {
	cfg.Prefix = prefix
	id := cfg.Identity()
	return moveTarget{t: storagemove.Target{Kind: storage.KindS3, Endpoint: id.Endpoint, Bucket: id.Bucket, Prefix: id.Prefix}, cfg: &cfg}
}

// B-1 of the 1.10.0 review, on MinIO: another installation lives under
// "x/" (one file, its marker, no thumbnail). A target below it is not empty,
// whatever its name: the marker of a parent prefix is read. The other way
// round, an installation saved before under "y/thumbs/" makes "y/" not
// empty. A new prefix with nothing above stays accepted.
func TestMoveTargetInsideAnotherInstallation(t *testing.T) {
	cfg := corbMinIO(t)
	e, admin, _, _ := newMoveEnv(t)
	e.srv.checker = checkup.Checker{TestS3: storage.TestS3}
	e.srv.newS3 = func(c storage.S3Config) (storage.Storage, error) { return storage.NewS3(c) }
	ctx := t.Context()
	other := s3At(t, cfg, "x/")
	if _, err := other.Put(ctx, "11111111-1111-4111-8111-111111111111", strings.NewReader("their file")); err != nil {
		t.Fatal(err)
	}
	if err := writeSweepMarker(ctx, other, "their-token"); err != nil {
		t.Fatal(err)
	}
	// The review's probe: "x/thumbs/" passed for empty. Called directly,
	// below the prefix rule.
	for _, p := range []string{"x/thumbs/", "x/sub/", "x/sub/deeper/"} {
		pr, err := e.srv.probeMoveTarget(ctx, moveTargetAt(cfg, p))
		if err != nil || !pr.reached || pr.empty {
			t.Errorf("probe %q = reached %v empty %v, %v; want reached, not empty", p, pr.reached, pr.empty, err)
		}
	}
	body := func(prefix string) map[string]any {
		return map[string]any{"target": map[string]any{"backend": "s3", "s3": map[string]any{
			"endpoint": cfg.Endpoint, "region": cfg.Region, "bucket": cfg.Bucket, "prefix": prefix, "pathStyle": true,
			"accessKey": cfg.AccessKey.Reveal(), "secretKey": cfg.SecretKey.Reveal()}}}
	}
	check := func(prefix string) storageMoveCheckJSON {
		t.Helper()
		rec := e.do(http.MethodPost, "/api/v1/admin/storage/move/check", body(prefix), withCookie(admin))
		wantStatus(t, rec, http.StatusOK)
		var chk storageMoveCheckJSON
		if err := json.Unmarshal(rec.Body.Bytes(), &chk); err != nil {
			t.Fatal(err)
		}
		return chk
	}
	if chk := check("x/sub"); chk.Refusal != string(storagemove.RefuseTargetNotEmpty) {
		t.Errorf("check x/sub: refusal %q, want target_not_empty", chk.Refusal)
	}

	// The other way round: an installation saved before 1.10.0 under
	// "y/thumbs/" (NewS3 still takes it), with only its marker so far.
	older := s3At(t, cfg, "y/thumbs/")
	if err := writeSweepMarker(ctx, older, "older-token"); err != nil {
		t.Fatal(err)
	}
	if pr, err := e.srv.probeMoveTarget(ctx, moveTargetAt(cfg, "y/")); err != nil || !pr.reached || pr.empty {
		t.Errorf("probe y/ = reached %v empty %v, %v; want reached, not empty", pr.reached, pr.empty, err)
	}

	// A new prefix with nothing above, one level or more: accepted.
	for _, p := range []string{"fresh", "z/fresh/deeper"} {
		if chk := check(p); chk.Refusal != "" {
			t.Errorf("check %q: refusal %q, want none", p, chk.Refusal)
		}
	}
}
