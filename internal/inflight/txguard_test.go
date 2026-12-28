package inflight

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// txExempt are the functions that open a write transaction themselves
// (BeginTx) without asking Cause or Ended at its head, each with why no
// request whose session ended can write through it (#352). Every other
// transaction goes through Gate.RunTx, which asks.
var txExempt = map[string]string{ //nolint:gosec // function names and their reason, no credential
	// Background work: no request's context reaches them.
	"internal/history/keeper.go:keeperTx":         "the history keeper's own pass",
	"internal/space/index.go:apply":               "a mounted space's scan",
	"internal/addons/videopreviews/queue.go:inTx": "the preview queue",
	// The components' manager and the vault's reset: an administrator's
	// confirmed action, applied to its end (a known limit, listed in #352).
	"internal/addonhost/apply.go:eraseLocked": "an administrator's plan",
	"internal/secrets/secrets.go:eraseAll":    "the vault's reset",
	// The server's start, before it serves: no request exists yet.
	"internal/db/inspect.go:RecordBootOf":                      "the count of a start",
	"internal/api/offsite_restore.go:PauseOffsiteAfterRestore": "the first start of a restored server",
	"internal/api/server_zone.go:noteMachineZone":              "the machine's time zone, noted at a start",
	// The restore at setup writes the database it is about to put in place,
	// not the server's: no account, so no session, exists yet.
	"internal/api/setup_restore.go:markRestoredDB": "the database being restored, at setup",
	// A device's sync: let in by its own device token, never a session.
	"internal/addons/devices/store.go:inTx": "a device token",
	// The components' handlers run on the request's own context, which a
	// change cancels: BeginTx fails.
	"internal/addons/notes/http.go:inTx":     "request context, cancelled",
	"internal/addons/calendar/http.go:inTx":  "request context, cancelled",
	"internal/addons/reminders/http.go:inTx": "request context, cancelled",
}

// isReadOnlyTx reports whether c is BeginTx(_, &sql.TxOptions{ReadOnly: true}).
func isReadOnlyTx(c *ast.CallExpr) bool {
	if len(c.Args) != 2 {
		return false
	}
	u, ok := c.Args[1].(*ast.UnaryExpr)
	if !ok {
		return false
	}
	lit, ok := u.X.(*ast.CompositeLit)
	if !ok {
		return false
	}
	for _, el := range lit.Elts {
		if kv, ok := el.(*ast.KeyValueExpr); ok {
			if k, ok := kv.Key.(*ast.Ident); ok && k.Name == "ReadOnly" {
				if v, ok := kv.Value.(*ast.Ident); ok && v.Name == "true" {
					return true
				}
			}
		}
	}
	return false
}

// TestEveryTransactionAsksWhetherItsRequestEnded reads the source of the
// server: a write transaction is opened by Gate.RunTx, which asks Cause at
// its head under the write lock, or by a function that asks Cause or Ended
// itself, or by one of txExempt. A handler that writes on a context
// detached from its request (context.WithoutCancel) thus writes nothing
// once a change of the account ended the request (#352).
func TestEveryTransactionAsksWhetherItsRequestEnded(t *testing.T) {
	root := repoRoot(t)
	fset := token.NewFileSet()
	seen := map[string]bool{}
	for _, dir := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(root, path)
			rel = filepath.ToSlash(rel)
			if d.IsDir() {
				if rel == "internal/inflight" || rel == "internal/testdata" || rel == "internal/db/store" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			file, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				return err
			}
			for _, decl := range file.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Body == nil {
					continue
				}
				key := rel + ":" + fn.Name.Name
				asks := callsAny(fn.Body, "Cause", "Ended")
				ast.Inspect(fn.Body, func(n ast.Node) bool {
					c, ok := n.(*ast.CallExpr)
					// Begin() of database/sql takes no argument (a provider's
					// Begin of a sign-in does).
					if !ok || (callName(c) != "BeginTx" && (callName(c) != "Begin" || len(c.Args) != 0)) || isReadOnlyTx(c) {
						return true
					}
					seen[key] = true
					if !asks && txExempt[key] == "" {
						t.Errorf("%s:%d (%s): a write transaction that does not ask inflight.Cause at its head: use Gate.RunTx (withSQLTx), or ask it (#352)",
							rel, fset.Position(c.Pos()).Line, fn.Name.Name)
					}
					return true
				})
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	// An exemption that names nothing any more hides nothing: drop it.
	for key := range txExempt {
		if !seen[key] {
			t.Errorf("txExempt names %s, which opens no transaction: update the guard", key)
		}
	}
	if len(seen) < 3 {
		t.Fatalf("only %s transactions found: the walk went wrong", strconv.Itoa(len(seen)))
	}
}
