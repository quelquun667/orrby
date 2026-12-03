package videopreviews_test

import (
	"testing"

	"github.com/quelquun667/orrby/internal/addons/all"
	"github.com/quelquun667/orrby/internal/addons/videopreviews"
)

// Video previews ships in every build, asleep until an admin adds it.
func TestVideoPreviewsIsShipped(t *testing.T) {
	n := 0
	for _, a := range all.Addons() {
		if _, ok := a.(*videopreviews.Addon); ok {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("all.Addons() holds %d Video previews addons, want 1", n)
	}
}
