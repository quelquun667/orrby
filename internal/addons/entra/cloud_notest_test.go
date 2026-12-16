//go:build !entratest

package entra

import "testing"

// TestNoTestCloud: without the build tag entratest (every published build),
// the "test" cloud does not exist, even with its variables set.
func TestNoTestCloud(t *testing.T) {
	t.Setenv("ORRBY_ENTRA_TEST_BASE", "https://127.0.0.1:8443")
	t.Setenv("ORRBY_ENTRA_TEST_CA", "testdata/settings-keys.json")
	if e, ok := CloudEndpoints("test"); ok {
		t.Fatalf("the test cloud exists: %+v", e)
	}
	if _, _, ok := resolveCloud("test"); ok {
		t.Fatal("resolveCloud knows the test cloud")
	}
	if testCloud != nil {
		t.Fatal("testCloud is set")
	}
}
