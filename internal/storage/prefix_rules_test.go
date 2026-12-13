package storage

import (
	"slices"
	"testing"

	"github.com/quelquun667/orrby/internal/secrets"
)

func prefixCfg(prefix string) S3Config {
	return S3Config{Endpoint: "https://s3.example.com", Region: "us-east-1", Bucket: "orrby-files", Prefix: prefix,
		AccessKey: secrets.NewValue("access-example"), SecretKey: secrets.NewValue("secret-example")}
}

// The prefix rules of a config typed now (1.10.0 review, B-1 and F-1):
// ValidateNew refuses control characters and "." or ".." segments,
// ValidateNewStorage also a "thumbs" or UUID segment. Validate accepts them
// all: a config saved before keeps starting (NewS3).
func TestNewPrefixRules(t *testing.T) {
	for _, tc := range []struct {
		prefix           string
		newOK, storageOK bool
	}{
		{"orrby/", true, true},
		{"", true, true},
		{"a/b/", true, true},
		{"x/thumbsup/", true, true},
		{"x/thumbs-old/", true, true},
		{"%2e%2e/", true, true}, // S3 does not decode it: a plain name
		{"a/\x1b[31m/", false, false},
		{"a/\nb/", false, false},
		{"a/\u0085b/", false, false},
		{"a/../b/", false, false},
		{"../", false, false},
		{"./", false, false},
		{"a/./b/", false, false},
		{"a/../", false, false},
		{"thumbs/", true, false},
		{"x/thumbs/", true, false},
		{"x/Thumbs/", true, false},
		{"x/thumbs/y/", true, false},
		{"x/11111111-1111-4111-8111-111111111111/", true, false},
		{"00000000-0000-0000-0000-000000000000/", true, false},
		{"x/ABCDEF01-2345-4789-8abc-def012345678/", true, false},
	} {
		cfg := prefixCfg(tc.prefix)
		if got := cfg.Validate(); len(got) != 0 {
			t.Errorf("Validate(%q) = %v, want nothing (a saved config keeps starting)", tc.prefix, got)
		}
		if _, err := NewS3(cfg); err != nil {
			t.Errorf("NewS3(%q) = %v, want a storage", tc.prefix, err)
		}
		if got := cfg.ValidateNew(); (len(got) == 0) != tc.newOK || (!tc.newOK && got["prefix"] != fieldInvalid) {
			t.Errorf("ValidateNew(%q) = %v, want ok=%v", tc.prefix, got, tc.newOK)
		}
		if got := cfg.ValidateNewStorage(); (len(got) == 0) != tc.storageOK || (!tc.storageOK && got["prefix"] != fieldInvalid) {
			t.Errorf("ValidateNewStorage(%q) = %v, want ok=%v", tc.prefix, got, tc.storageOK)
		}
	}
	// The other fields are still judged.
	bad := prefixCfg("x/thumbs/")
	bad.Bucket = ""
	if got := bad.ValidateNewStorage(); got["bucket"] != fieldRequired || got["prefix"] != fieldInvalid {
		t.Errorf("ValidateNewStorage(no bucket) = %v", got)
	}
}

func TestParentPrefixes(t *testing.T) {
	for _, tc := range []struct {
		prefix string
		want   []string
	}{
		{"", nil},
		{"a/", []string{""}},
		{"a/b/", []string{"a/", ""}},
		{"x/y/z/", []string{"x/y/", "x/", ""}},
	} {
		if got := ParentPrefixes(tc.prefix); !slices.Equal(got, tc.want) {
			t.Errorf("ParentPrefixes(%q) = %q, want %q", tc.prefix, got, tc.want)
		}
	}
}
