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

// assertedType names the type of a type assertion: "storage.X" for
// storage.X or *storage.X, "X" for X or *X; "" otherwise.
func assertedType(e ast.Expr) string {
	if s, ok := e.(*ast.StarExpr); ok {
		e = s.X
	}
	switch t := e.(type) {
	case *ast.SelectorExpr:
		if x, ok := t.X.(*ast.Ident); ok && x.Name == "storage" {
			return "storage." + t.Sel.Name
		}
	case *ast.Ident:
		return t.Name
	}
	return ""
}

// TestStorageAssertionsCount: the type assertions that see a storage are
// those the contract of 1.12.0 went through, one by one, for what they
// see of an encrypted S3 (issue #138): 26 to a storage type outside the
// package, 3 to an exported type inside it, 4 to a local interface that has
// a method of *storage.S3. Two of them are RawProvider on purpose: the pass
// of filecryptmove reads and writes the raw bytes, and a restore
// (api/files_crypt_restore.go) reads the raw header of each object to keep
// only what the restored key encrypts. The contract counted 22 and
// 6 with git grep: its pattern missed the two .(*storage.S3) of
// storagemove/freeze.go (a digit in the name), which only call AbortStale,
// unchanged in every state; and copyStager and rootPather (api) have no
// method of *storage.S3: an S3 fails them in every state, as in 1.11.1.
func TestStorageAssertionsCount(t *testing.T) {
	t.Parallel()
	files := moduleFiles(t)
	s3Methods := map[string]bool{}
	interfaces := map[string]map[string][]string{} // folder -> type -> methods
	for _, pf := range files {
		dir := filepath.Dir(pf.rel)
		for _, decl := range pf.file.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if dir == "internal/storage" && d.Recv != nil && len(d.Recv.List) == 1 && assertedType(d.Recv.List[0].Type) == "S3" {
					s3Methods[d.Name.Name] = true
				}
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					ts, ok := spec.(*ast.TypeSpec)
					if !ok {
						continue
					}
					it, ok := ts.Type.(*ast.InterfaceType)
					if !ok {
						continue
					}
					var names []string
					for _, m := range it.Methods.List {
						for _, n := range m.Names {
							names = append(names, n.Name)
						}
					}
					if interfaces[dir] == nil {
						interfaces[dir] = map[string][]string{}
					}
					interfaces[dir][ts.Name.Name] = names
				}
			}
		}
	}
	var outside, inside, local []string
	for _, pf := range files {
		dir := filepath.Dir(pf.rel)
		ast.Inspect(pf.file, func(n ast.Node) bool {
			ta, ok := n.(*ast.TypeAssertExpr)
			if !ok || ta.Type == nil {
				return true
			}
			name := assertedType(ta.Type)
			switch {
			case strings.HasPrefix(name, "storage.") && dir != "internal/storage":
				outside = append(outside, pf.rel+" "+name)
			case dir == "internal/storage" && name != "" && name[0] >= 'A' && name[0] <= 'Z':
				inside = append(inside, pf.rel+" "+name)
			case name != "" && name[0] >= 'a' && name[0] <= 'z':
				for _, m := range interfaces[dir][name] {
					if s3Methods[m] {
						local = append(local, pf.rel+" "+name)
						break
					}
				}
			}
			return true
		})
	}
	for _, c := range []struct {
		what  string
		found []string
		want  int
	}{
		{"to a storage type outside internal/storage", outside, 26},
		{"to an exported type inside internal/storage", inside, 3},
		{"to a local interface with a method of *storage.S3", local, 4},
	} {
		if len(c.found) != c.want {
			t.Errorf("%d type assertions %s, want %d: a new assertion: say in the PR what it sees of an encrypted S3\n%s",
				len(c.found), c.what, c.want, strings.Join(c.found, "\n"))
		}
	}
}
