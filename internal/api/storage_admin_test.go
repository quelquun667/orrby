package api

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/checkup"
	"github.com/quelquun667/orrby/internal/storage"
)

// jsonKeys returns the top-level keys v encodes to, sorted.
func jsonKeys(t *testing.T, v any) []string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// TestPhase3ContractShapes pins the JSON names web/src/lib/api/types.ts
// relies on (TestStorageResponse, AdminStorage, S3KeysResponse...).
func TestPhase3ContractShapes(t *testing.T) {
	for _, tc := range []struct {
		name string
		v    any
		want string
	}{
		{"s3 input", s3Input{}, "accessKey bucket endpoint pathStyle prefix region secretKey"},
		{"test storage request", testStorageRequest{}, "s3"},
		{"test storage response", testStorageResponse{}, "findings ok"},
		{"setup checkup request", setupCheckupRequest{S3: &s3Input{}}, "backend s3"},
		{"admin storage", adminStorageResponse{S3: &adminS3JSON{}}, "availableMounts backend dataDir encryption mode mounts move old s3 state vault"},
		{"admin s3", adminS3JSON{}, "accessKeySet bucket endpoint pathStyle prefix region secretKeySet"},
		{"vault", vaultJSON{}, "fingerprint keyPath locked reason secrets"},
		{"vault entry", vaultEntryJSON{}, "name updatedAt"},
		{"s3 keys request", s3KeysRequest{}, "accessKey secretKey"},
		{"s3 keys response", s3KeysResponse{}, "findings saved storage"},
		{"vault reset request", vaultResetRequest{}, "confirm fingerprint"},
		{"checkup report", checkup.Report{}, "checkedAt findings"},
		{"finding", checkup.Finding{Reason: "low", Params: map[string]any{"a": 1}}, "id params reason status"},
	} {
		if got := strings.Join(jsonKeys(t, tc.v), " "); got != tc.want {
			t.Errorf("%s: keys %q, want %q", tc.name, got, tc.want)
		}
	}
}

// TestAdminS3HasNoKeyField makes sure no field of the admin answer can carry
// a key: only the two booleans say whether the keys are stored.
func TestAdminS3HasNoKeyField(t *testing.T) {
	typ := reflect.TypeFor[adminS3JSON]()
	for i := range typ.NumField() {
		f := typ.Field(i)
		if strings.Contains(strings.ToLower(f.Name), "key") && f.Type.Kind() != reflect.Bool {
			t.Errorf("field %s (%s) could carry a key", f.Name, f.Type)
		}
	}
}

func TestS3InputConfig(t *testing.T) {
	cfg := s3Input{Endpoint: "http://minio:9000", Bucket: "orrby", Prefix: "/files", PathStyle: true,
		AccessKey: "ak", SecretKey: "sk"}.config()
	if cfg.Prefix != "files/" || cfg.AccessKey.Reveal() != "ak" || cfg.SecretKey.Reveal() != "sk" || !cfg.PathStyle {
		t.Errorf("config = %+v", cfg)
	}
	if fields := cfg.Validate(); len(fields) != 0 {
		t.Errorf("Validate() = %v", fields)
	}
	if _, ok := any(storage.Unavailable{}).(storage.Storage); !ok {
		t.Error("Unavailable must be a Storage")
	}
}
