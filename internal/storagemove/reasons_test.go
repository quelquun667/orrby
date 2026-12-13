package storagemove

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The reasons the engine writes are the web's StorageMoveReason, word for
// word: a reason the web lacks shows no sentence (source_refused did).
func TestReasonsMatchWeb(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "web", "src", "lib", "api", "types.ts"))
	if err != nil {
		t.Fatal(err)
	}
	block := regexp.MustCompile(`(?s)export type StorageMoveReason =(.*?);`).FindSubmatch(b)
	if block == nil {
		t.Fatal("no StorageMoveReason in types.ts")
	}
	var web []string
	for _, m := range regexp.MustCompile(`'([a-z_]*)'`).FindAllSubmatch(block[1], -1) {
		web = append(web, string(m[1]))
	}
	goList := slices.Clone(Reasons)
	slices.Sort(web)
	slices.Sort(goList)
	if !slices.Equal(web, goList) {
		t.Fatalf("web %s, Go %s", strings.Join(web, ","), strings.Join(goList, ","))
	}
	if !slices.Contains(Reasons, "source_refused") {
		t.Fatal("source_refused, written by the copy, is not a reason")
	}
}
