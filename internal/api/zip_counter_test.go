package api

import (
	"errors"
	"math"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/text/unicode/norm"

	"github.com/quelquun667/orrby/internal/db/store"
)

// zipRootOf resolves the item id for alex as zipPlanFor does, without its
// tree.
func (f *filesTest) zipRootOf(id string) (zipRoot, int64) {
	f.t.Helper()
	na, err := accessNode(f.t.Context(), f.srv.q, f.alex, id)
	if err != nil {
		f.t.Fatal(err)
	}
	j, err := f.srv.zipJudge(f.t.Context(), na.Parent.Person, na.Parent.Space)
	if err != nil {
		f.t.Fatal(err)
	}
	return zipRoot{Judge: j, Node: na.Node, Chain: na.Chain, ACL: na.Parent.ACL}, na.Parent.Space.ID
}

// The walk of a tree stops when its budget of rows is spent: a folder of 5
// rows costs 5 of the budget, and a budget of 3 is too little.
func TestZipBudgetStops(t *testing.T) {
	f := newFilesTest(t)
	f.addNode("cap", f.alexSpace, "", "Cap", true)
	addFiles(f, f.alexSpace, "cap", 5)
	root, spaceID := f.zipRootOf("cap")
	sp, err := f.srv.q.GetSpace(t.Context(), spaceID)
	if err != nil {
		t.Fatal(err)
	}
	budget := 3
	if err := f.srv.zipTree(t.Context(), sp, &root, &budget); !errors.Is(err, errZipTooLarge) {
		t.Errorf("budget 3 for 5 rows: err = %v, %d nodes read", err, len(root.Below))
	}
	root, _ = f.zipRootOf("cap")
	budget = 6
	if err := f.srv.zipTree(t.Context(), sp, &root, &budget); err != nil || len(root.Below) != 5 {
		t.Errorf("budget 6 for 5 rows: err = %v, %d nodes read", err, len(root.Below))
	}
}

// The trees of one request share one budget: two folders of 6 rows hidden
// from the caller cost 12 together, though neither lists anything in the
// zip, so a request cannot read as many rows as it has ids.
func TestZipBudgetShared(t *testing.T) {
	f := newFilesTest(t)
	f.exec(`INSERT INTO spaces (id, name, type) VALUES (200, 'Team', 'managed')`)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, NULL, 'user', ?, 'read')`, f.alex.ID)
	for _, id := range []string{"ba", "bb"} {
		f.addNode(id, 200, "", id, true)
		addFiles(f, 200, id, 6)
	}
	f.exec(`UPDATE nodes SET inherit_acl = 0 WHERE parent_id IN ('ba', 'bb')`)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level)
		SELECT 200, id, 'user', ?, 'drop' FROM nodes WHERE parent_id IN ('ba', 'bb')`, f.alex.ID)
	old := defaultZipLimits
	defaultZipLimits = zipLimits{Entries: 10, Bytes: 1 << 20}
	t.Cleanup(func() { defaultZipLimits = old })
	// One folder alone: 6 rows read, none planned.
	if c := zipCheckOf(t, f.zipAsk(f.alexC, "ba")); c.Files != 0 {
		t.Fatalf("one folder: %+v", c)
	}
	// Both: 12 rows read against a budget of 11.
	wantError(t, f.zipAsk(f.alexC, "ba", "bb"), http.StatusUnprocessableEntity, "zip_too_large")
}

// A zip's write deadline never goes past the cap of a week, whatever the
// entry in hand.
func TestZipEntryDeadlineCap(t *testing.T) {
	start := time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC)
	most := downloadDeadline(start, math.MaxInt64)
	if got := zipEntryDeadline(start, start.Add(10*24*time.Hour), 0); !got.Equal(most) {
		t.Errorf("deadline 10 days in = %v; want the cap %v", got, most)
	}
	if got := zipEntryDeadline(start, start.Add(time.Hour), 0); !got.Before(most) || !got.After(start.Add(time.Hour)) {
		t.Errorf("deadline an hour in = %v", got)
	}
}

// Two names clash when they are the same after NFC and lower case: a
// decomposed "Cafe" + accent, a precomposed one and an upper-case one are one
// name on macOS and Windows, so they must come out different in the zip.
func TestZipNamesClash(t *testing.T) {
	names := []string{"Café.txt", "Café.txt", "CAFÉ.TXT", "other.txt"}
	plan, err := planZip([]zipRoot{ztRoot(ztNode("r", "", "Docs", true, 0), zipNodesNamed("r", names), aclIndex{})}, bigLimits)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]string{}
	for _, e := range plan.Entries {
		k := strings.ToLower(norm.NFC.String(e.Path))
		if other, ok := seen[k]; ok {
			t.Errorf("%q and %q are one name to an unzip tool", other, e.Path)
		}
		seen[k] = e.Path
	}
	if len(plan.Entries) != len(names)+1 {
		t.Errorf("%d entries", len(plan.Entries))
	}
}

func zipNodesNamed(parent string, names []string) []store.Node {
	out := make([]store.Node, len(names))
	for i, n := range names {
		out[i] = ztNode(string(rune('a'+i)), parent, n, false, 1)
	}
	return out
}

// Tickets of links never followed are dropped by the one purge timer when
// their life is over, and it is armed again while some are kept: the plans
// do not stay in memory.
func TestZipTicketTimer(t *testing.T) {
	old := zipSweepAfter
	zipSweepAfter = 30 * time.Millisecond
	t.Cleanup(func() { zipSweepAfter = old })
	f := newFilesTest(t)
	f.addFile("a", f.alexSpace, "", "a.txt", "alpha")
	var mu sync.Mutex
	clock := f.clock
	f.srv.now = func() time.Time { mu.Lock(); defer mu.Unlock(); return clock }
	z := &f.srv.zipTickets
	pending := func() bool { z.mu.Lock(); defer z.mu.Unlock(); return z.timer != nil }

	for range 3 {
		f.zipToken(f.alexC, "a")
	}
	// Still alive when the timer fires: kept, timer armed again.
	time.Sleep(100 * time.Millisecond)
	if n := z.len(); n == 0 || !pending() {
		t.Fatalf("%d tickets, timer pending %v; want some kept and the timer armed", n, pending())
	}
	mu.Lock()
	clock = clock.Add(zipTicketLife)
	mu.Unlock()
	if !settled(func() bool { return z.len() == 0 && !pending() }) {
		t.Errorf("%d tickets, timer pending %v after their life", z.len(), pending())
	}
}

// The entries of all the plans kept are bounded (200,000 in plain digits,
// not the constant a mutation would change): four plans of 50,000 fill it,
// a fifth account is refused, an account at its cap that replaces its own
// oldest ticket frees that one's entries first, and what is taken or
// expired gives room back.
func TestZipTicketEntriesCap(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	big := func(user int64, at time.Time) *zipTicket {
		return &zipTicket{user: user, session: []byte{1}, plan: zipPlan{Entries: make([]zipEntry, 50_000)}, made: at}
	}
	var z zipTickets
	tokens := make([]string, 0, 5)
	for u := int64(1); u <= 4; u++ {
		tok, err := z.put(big(u, now))
		if err != nil {
			t.Fatalf("plan %d of 50,000 refused: %v", u, err)
		}
		tokens = append(tokens, tok)
	}
	if _, err := z.put(big(5, now)); !errors.Is(err, errZipTicketsFull) {
		t.Errorf("a fifth plan of 50,000 (250,000 entries kept): err = %v", err)
	}
	if n := z.len(); n != 4 {
		t.Errorf("%d tickets kept after a refusal, want 4", n)
	}
	// A small plan does not fit either: the cap is on the entries kept.
	small := &zipTicket{user: 5, session: []byte{1}, plan: zipPlan{Entries: make([]zipEntry, 1)}, made: now}
	if _, err := z.put(small); !errors.Is(err, errZipTicketsFull) {
		t.Errorf("one more entry past 200,000: err = %v", err)
	}
	// Taking a ticket gives its room back.
	if _, ok := z.take(tokens[0], 1, []byte{1}, now); !ok {
		t.Fatal("take failed")
	}
	if _, err := z.put(small); err != nil {
		t.Errorf("after a take: %v", err)
	}
	// The expired give room back too.
	later := now.Add(zipTicketLife)
	if _, err := z.put(big(6, later)); err != nil {
		t.Errorf("after the others expired: %v", err)
	}
}

// What the ticket keeps is the plan and the judges, not the trees read to
// make it: Below is nil in every kept root, so a plan of 50,000 entries is
// not held twice.
func TestZipTicketKeepsNoTree(t *testing.T) {
	f := newFilesTest(t)
	f.addNode("d", f.alexSpace, "", "D", true)
	addFiles(f, f.alexSpace, "d", 3)
	f.zipToken(f.alexC, "d")
	z := &f.srv.zipTickets
	z.mu.Lock()
	defer z.mu.Unlock()
	if len(z.m) != 1 {
		t.Fatalf("%d tickets kept, want 1", len(z.m))
	}
	for _, tk := range z.m {
		if len(tk.plan.Entries) != 4 {
			t.Errorf("plan holds %d entries, want 4 (the folder and 3 files)", len(tk.plan.Entries))
		}
		for _, r := range tk.roots {
			if r.Below != nil {
				t.Errorf("root %s keeps %d nodes of its tree", r.Node.ID, len(r.Below))
			}
		}
	}
}
