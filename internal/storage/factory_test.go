package storage

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// moduleRoot is the folder of go.mod, above the test's folder.
func moduleRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		up := filepath.Dir(dir)
		if up == dir {
			t.Fatal("no go.mod above the test")
		}
		dir = up
	}
}

// parsedFile is a non-test Go file of the module.
type parsedFile struct {
	rel  string // slash path from the module root
	file *ast.File
}

// moduleFiles parses every non-test Go file of the module.
func moduleFiles(t *testing.T) []parsedFile {
	t.Helper()
	root := moduleRoot(t)
	var out []parsedFile
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", "testdata":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		out = append(out, parsedFile{rel: filepath.ToSlash(rel), file: f})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(out) < 100 {
		t.Fatalf("only %d Go files found: the walk missed the module", len(out))
	}
	return out
}

// eachInFunc calls fn for each node of f with the name of the function
// that holds it ("" at the top level).
func eachInFunc(f *ast.File, fn func(n ast.Node, funcName string)) {
	for _, decl := range f.Decls {
		name := ""
		if fd, ok := decl.(*ast.FuncDecl); ok {
			name = fd.Name.Name
		}
		ast.Inspect(decl, func(n ast.Node) bool {
			if n != nil {
				fn(n, name)
			}
			return true
		})
	}
}

// TestStorageBuiltByFactory: no file builds a storage outside the factory,
// but the places named here (owner's decision, 2026-12-17): the thumbnails
// of the mounted spaces, the probe object, and the factory itself.
func TestStorageBuiltByFactory(t *testing.T) {
	t.Parallel()
	allowed := []string{
		"internal/api/previews.go:mountedStore",
		"internal/storage/s3probe.go:ProbeThroughput",
		"internal/storage/select.go:*",
		"internal/storage/factory.go:*",
	}
	builders := []string{"NewLocal", "NewS3", "Select"}
	found := 0
	for _, pf := range moduleFiles(t) {
		inStorage := strings.HasPrefix(pf.rel, "internal/storage/") && !strings.Contains(strings.TrimPrefix(pf.rel, "internal/storage/"), "/")
		eachInFunc(pf.file, func(n ast.Node, fn string) {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return
			}
			name := ""
			switch f := call.Fun.(type) {
			case *ast.SelectorExpr:
				if x, ok := f.X.(*ast.Ident); ok && x.Name == "storage" {
					name = f.Sel.Name
				}
			case *ast.Ident:
				if inStorage {
					name = f.Name
				}
			}
			if !slices.Contains(builders, name) {
				return
			}
			found++
			if slices.Contains(allowed, pf.rel+":"+fn) || slices.Contains(allowed, pf.rel+":*") {
				return
			}
			t.Errorf("%s (func %s) calls storage.%s: build every storage through storage.Factory", pf.rel, fn, name)
		})
	}
	if found < 4 {
		t.Fatalf("found %d calls, want at least the 4 allowed: the search is broken", found)
	}
}
