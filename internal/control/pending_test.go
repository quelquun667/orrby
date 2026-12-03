//go:build linux

package control

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/api"
)

// stoppedFake is the database of a stopped Orrby: sample added, tasks never.
type stoppedFake struct{}

func (stoppedFake) List(context.Context) ([]api.AddonRow, error) {
	return []api.AddonRow{{ID: "sample", Version: "0.1.0", State: "added"}, {ID: "tasks", Version: "0.2.0"}}, nil
}
func (stoppedFake) Known(id string) bool { return id == "sample" || id == "tasks" }

// runAs is `orrby <args>` against dir while it may be stopped, as uid when
// set, in lang.
func runAs(dir, lang string, uid *uint32, stdin string, terminal bool, args ...string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	code = Main(args, Env{DataDir: dir, Stdin: strings.NewReader(stdin), Stdout: &out, Stderr: &errOut,
		Terminal: terminal, Lang: lang, Stopped: stoppedFake{}, uid: uid})
	return code, out.String(), errOut.String()
}

func pendingOf(t *testing.T, dir string) pendingFile {
	t.Helper()
	b, err := os.ReadFile(PendingPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	var f pendingFile
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	return f
}

func applyPending(t *testing.T, dir string, admin Admin, self *uint32) string {
	t.Helper()
	var log bytes.Buffer
	ApplyPending(context.Background(), PendingOptions{DataDir: dir, Admin: admin, selfUID: self,
		Logger: slog.New(slog.NewTextHandler(&log, nil)),
		now:    func() time.Time { return time.Date(2026, 11, 17, 10, 15, 0, 0, time.UTC) }})
	return log.String()
}

// Stopped, install and uninstall save the change (0600, with the uid);
// list shows the database's states and the changes saved; the start applies
// them in order by "pending file uid=<n>", then removes the file.
func TestSavedWhileStoppedThenAppliedAtStart(t *testing.T) {
	dir := shortDir(t)
	uid := uint32(os.Geteuid()) //nolint:gosec // a uid is never negative
	code, out, errOut := runAs(dir, "en", nil, "", false, "install", "sample")
	if code != ExitOK || out != "Orrby is not running: the change is saved and will be applied at the next start.\n" || errOut != "" {
		t.Fatalf("install while stopped = %d %q %q", code, out, errOut)
	}
	code, out, _ = runAs(dir, "fr", nil, "", false, "uninstall", "tasks", "--erase", "--confirm", "tasks")
	if code != ExitOK || !strings.Contains(out, "ce que l'effacement supprime sera compté à son") ||
		!strings.Contains(out, "la modification est enregistrée et sera appliquée au prochain") {
		t.Fatalf("erase while stopped = %d %q", code, out)
	}
	fi, err := os.Lstat(PendingPath(dir))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("pending file %v %v, want 0600", fi, err)
	}
	f := pendingOf(t, dir)
	if f.V != Version || len(f.Changes) != 2 || f.Changes[0].Op != OpInstall || f.Changes[0].UID != uid ||
		!f.Changes[1].Erase || f.Changes[1].Confirm != "tasks" || f.Changes[1].At == "" {
		t.Fatalf("pending file = %+v", f)
	}
	code, out, errOut = runAs(dir, "en", nil, "", false, "list")
	want := "COMPONENT  VERSION  STATE\nsample     0.1.0    added\ntasks      0.2.0    not added\n" +
		"Saved for the next start:\n  orrby install sample (uid "
	if code != ExitOK || !strings.HasPrefix(out, want) || !strings.Contains(out, "  orrby uninstall tasks --erase (uid ") ||
		!strings.HasPrefix(errOut, "Orrby is not running: the states below") {
		t.Fatalf("list while stopped = %d %q %q", code, out, errOut)
	}

	fake := newFake()
	log := applyPending(t, dir, fake, nil)
	actor := fmt.Sprintf("pending file uid=%d", uid)
	if len(fake.actors) != 2 || fake.actors[0] != actor || fake.actors[1] != actor {
		t.Fatalf("actors = %q, want twice %q", fake.actors, actor)
	}
	erase := fake.changes[1][0]
	if fake.changes[0][0].Action != "add" || erase.Action != "remove" || *erase.Data != "erase" || *erase.ConfirmName != "tasks" {
		t.Fatalf("changes = %+v", fake.changes)
	}
	if strings.Count(log, "pending addon change applied") != 2 {
		t.Errorf("log:\n%s", log)
	}
	if _, err := os.Lstat(PendingPath(dir)); !os.IsNotExist(err) {
		t.Errorf("pending file after the start: %v", err)
	}
	// Nothing saved: nothing applied, nothing logged.
	if log := applyPending(t, dir, fake, nil); log != "" || fake.calls() != 2 {
		t.Errorf("second start: %d calls, log %q", fake.calls(), log)
	}
}

// An erase whose name typed is not the component's is refused at the start
// as by the page, and the next change still runs.
func TestPendingEraseWithoutNameRefusedAtStart(t *testing.T) {
	dir := shortDir(t)
	content := `{"v":1,"changes":[{"op":"uninstall","id":"sample","erase":true,"uid":0,"at":"x"},` +
		`{"op":"install","id":"tasks","uid":0,"at":"y"}]}`
	if err := os.WriteFile(PendingPath(dir), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	fake := newFake()
	log := applyPending(t, dir, fake, nil)
	rows, _ := fake.List(context.Background())
	if rows[0].State != "" || rows[1].State != "added" || !strings.Contains(log, "pending addon change not applied") ||
		!strings.Contains(log, `by="pending file uid=0"`) {
		t.Fatalf("rows %+v; log:\n%s", rows, log)
	}
}

// A file of another uid, wider than 0600, a link, a directory or unreadable
// is set aside and logged, nothing of it applied, and the start goes on.
func TestPendingFileRefusedAtStart(t *testing.T) {
	good := `{"v":1,"changes":[{"op":"install","id":"sample","uid":1000,"at":"x"}]}`
	other := uint32(os.Geteuid()) + 1 //nolint:gosec // a uid is never negative
	cases := []struct {
		name, content, reason string
		mode                  os.FileMode
		self                  *uint32
		prepare               func(dir string)
	}{
		{"other uid", good, "owned by uid", 0o600, &other, nil},
		{"0640", good, "mode 0640, wider than 0600", 0o640, nil, nil},
		{"0700", good, "mode 0700, wider than 0600", 0o700, nil, nil},
		{"not JSON", `{"v":1,"changes":[`, "not the expected JSON", 0o600, nil, nil},
		{"unknown field", `{"v":1,"changes":[{"op":"install","id":"sample","code":"x"}]}`, "unknown field", 0o600, nil, nil},
		{"version", `{"v":2,"changes":[]}`, "version 2", 0o600, nil, nil},
		{"two objects", good + good, "data after the object", 0o600, nil, nil},
		{"confirm without erase", `{"v":1,"changes":[{"op":"uninstall","id":"sample","confirm":"sample"}]}`, "confirm with erase only", 0o600, nil, nil},
		{"link", "", "a symbolic link", 0, nil, func(dir string) {
			_ = os.WriteFile(filepath.Join(dir, "elsewhere"), []byte(good), 0o600)
			_ = os.Symlink(filepath.Join(dir, "elsewhere"), PendingPath(dir))
		}},
		{"directory", "", "not a regular file", 0, nil, func(dir string) { _ = os.Mkdir(PendingPath(dir), 0o700) }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := shortDir(t)
			if c.prepare != nil {
				c.prepare(dir)
			} else {
				if err := os.WriteFile(PendingPath(dir), []byte(c.content), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(PendingPath(dir), c.mode); err != nil {
					t.Fatal(err)
				}
			}
			fake := newFake()
			log := applyPending(t, dir, fake, c.self)
			if fake.calls() != 0 || !strings.Contains(log, "pending addon changes refused") || !strings.Contains(log, c.reason) {
				t.Fatalf("%d calls; log:\n%s", fake.calls(), log)
			}
			if _, err := os.Lstat(PendingPath(dir) + ".refused-20261117T101500Z"); err != nil {
				t.Errorf("not set aside: %v", err)
			}
			if _, err := os.Lstat(PendingPath(dir)); !os.IsNotExist(err) {
				t.Errorf("still there: %v", err)
			}
		})
	}
}

// What the command checks before saving: a component of this build, no
// settings, the name typed, the uid; nothing is saved when one fails.
func TestNothingSavedWhenRefused(t *testing.T) {
	dir := shortDir(t)
	other := uint32(os.Geteuid()) + 1 //nolint:gosec // a uid is never negative
	cases := []struct {
		args []string
		uid  *uint32
		code int
		want string
	}{
		{[]string{"install", "nope"}, nil, ExitFailed, `No component "nope" in this build`},
		{[]string{"install", "sample", "--config", "-"}, nil, ExitFailed, "settings can only be given to a running Orrby"},
		{[]string{"uninstall", "sample", "--erase", "--confirm", "sampel"}, nil, ExitFailed, "The name typed is not sample"},
		{[]string{"uninstall", "sample", "--erase"}, nil, ExitUsage, "add --confirm sample"},
		{[]string{"install", "sample"}, &other, ExitFailed, "Only the user Orrby runs as (uid "},
	}
	for _, c := range cases {
		code, _, errOut := runAs(dir, "en", c.uid, "{}", false, c.args...)
		if code != c.code || !strings.Contains(errOut, c.want) {
			t.Errorf("%q = %d %q, want %d %q", c.args, code, errOut, c.code, c.want)
		}
	}
	if _, err := os.Lstat(PendingPath(dir)); !os.IsNotExist(err) {
		t.Errorf("a refused change was saved: %v", err)
	}
	// Typed at the prompt, wrong: refused too.
	if code, _, errOut := runAs(dir, "en", nil, "sampel\n", true, "uninstall", "sample", "--erase"); code != ExitFailed ||
		!strings.Contains(errOut, "Type the component's name to erase its data: The name typed is not sample") {
		t.Errorf("prompt answered wrong = %d %q", code, errOut)
	}
	// An unreadable list is not overwritten.
	if err := os.WriteFile(PendingPath(dir), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, errOut := runAs(dir, "en", nil, "", false, "install", "sample"); code != ExitFailed || !strings.Contains(errOut, "cannot be read") {
		t.Errorf("over an unreadable file = %d %q", code, errOut)
	}
	if b, _ := os.ReadFile(PendingPath(dir)); string(b) != "{" {
		t.Errorf("the unreadable file was changed: %q", b)
	}
}

// A starting Orrby holds the lock: the command waits, then finds the
// socket and sends the change to it instead of saving it; a lock held too
// long says that Orrby is starting.
func TestCommandWaitsForAStartingOrrby(t *testing.T) {
	saved := lockWait
	t.Cleanup(func() { lockWait = saved })
	dir := shortDir(t)
	unlock, err := lockDir(dir, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	lockWait = 200 * time.Millisecond
	if code, _, errOut := runAs(dir, "en", nil, "", false, "install", "sample"); code != ExitNotRunning || !strings.Contains(errOut, "Orrby is starting") {
		t.Fatalf("lock held = %d %q", code, errOut)
	}
	lockWait = 10 * time.Second
	type result struct {
		code     int
		out, err string
	}
	done := make(chan result, 1)
	go func() {
		code, out, errOut := runAs(dir, "en", nil, "", false, "install", "sample")
		done <- result{code, out, errOut}
	}()
	time.Sleep(300 * time.Millisecond)
	fake := newFake()
	srv, err := Start(Options{Path: SocketPath(dir), Admin: fake, Lang: "en", Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	unlock()
	r := <-done
	if r.code != ExitOK || r.out != "sample added.\n" || fake.calls() != 1 || !strings.HasPrefix(fake.actors[0], "local socket uid=") {
		t.Fatalf("after the start = %+v, actors %q", r, fake.actors)
	}
	if _, err := os.Lstat(PendingPath(dir)); !os.IsNotExist(err) {
		t.Errorf("saved although Orrby answered: %v", err)
	}
}

// impactAdmin answers the impact of the removal dialog.
type impactAdmin struct{ *fakeAdmin }

func (impactAdmin) Impact(_ context.Context, id string) (api.AddonImpact, error) {
	if id != "sample" {
		return api.AddonImpact{}, api.ErrAddonNotFound
	}
	return api.AddonImpact{ID: id, Counts: []api.AddonImpactCount{
		{LabelKey: "addon_sample_impact_items", Count: 3}, {LabelKey: "addons_impact_links", Count: 2}},
		Warnings: []string{"addons_impact_warning_tasks"}}, nil
}

// Running, an erase shows the counts of the page's dialog before the name
// is asked, and with --confirm too, in the instance's language.
func TestEraseShowsWhatItDeletes(t *testing.T) {
	dir := shortDir(t)
	fake := newFake()
	srv, err := Start(Options{Path: SocketPath(dir), Admin: impactAdmin{fake}, Lang: "fr", Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	code, out, errOut := runAs(dir, "en", nil, "sample\n", true, "uninstall", "sample", "--erase")
	want := "Effacer sample supprime :\n  items : 3\n  liens vers des fichiers et des dossiers : 2\nSes tâches de fond s'arrêteront.\n"
	if code != ExitOK || !strings.HasPrefix(out, want) || !strings.HasPrefix(errOut, "Ceci efface les données de sample") {
		t.Fatalf("erase at the prompt = %d %q %q", code, out, errOut)
	}
	code, out, _ = runAs(dir, "en", nil, "", false, "uninstall", "sample", "--erase", "--confirm", "sample")
	if code != ExitOK || !strings.HasPrefix(out, want) || !strings.Contains(out, "sample retiré et ses données effacées") {
		t.Fatalf("erase with --confirm = %d %q", code, out)
	}
	if code, _, errOut := runAs(dir, "en", nil, "", false, "uninstall", "nope", "--erase", "--confirm", "nope"); code != ExitFailed ||
		!strings.Contains(errOut, "Aucun composant « nope »") || fake.calls() != 2 {
		t.Fatalf("erase of an unknown component = %d %q, %d changes", code, errOut, fake.calls())
	}
}

// watchAdmin records, at each Apply, whether the pending file was still at
// its path and whether it was at applyingPath.
type watchAdmin struct {
	*fakeAdmin
	dir                       string
	pendingSeen, applyingSeen []bool
}

func (w *watchAdmin) Apply(ctx context.Context, actor string, changes []api.AddonChange) ([]api.AddonRow, error) {
	_, err := os.Lstat(PendingPath(w.dir))
	w.pendingSeen = append(w.pendingSeen, err == nil)
	_, err = os.Lstat(applyingPath(w.dir))
	w.applyingSeen = append(w.applyingSeen, err == nil)
	return w.fakeAdmin.Apply(ctx, actor, changes)
}

func writePending(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// Each change runs at most once: the file leaves its path before the first
// change is applied, so a stop in the middle cannot apply it again.
func TestPendingMovedBeforeApplying(t *testing.T) {
	dir := shortDir(t)
	writePending(t, PendingPath(dir), `{"v":1,"changes":[{"op":"install","id":"sample","uid":0,"at":"x"},`+
		`{"op":"install","id":"tasks","uid":0,"at":"y"}]}`)
	w := &watchAdmin{fakeAdmin: newFake(), dir: dir}
	applyPending(t, dir, w, nil)
	if len(w.pendingSeen) != 2 || w.pendingSeen[0] || w.pendingSeen[1] || !w.applyingSeen[0] || !w.applyingSeen[1] {
		t.Fatalf("during the changes: pending file at its path %v, at %s %v; want false and true twice",
			w.pendingSeen, applyingPath(dir), w.applyingSeen)
	}
	for _, p := range []string{PendingPath(dir), applyingPath(dir)} {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Errorf("%s after the start: %v", p, err)
		}
	}
}

// A file left at applyingPath by a start that stopped midway is set aside
// and logged, nothing of it applied; the changes saved since run.
func TestPendingInterruptedNotAppliedAgain(t *testing.T) {
	dir := shortDir(t)
	writePending(t, applyingPath(dir), `{"v":1,"changes":[{"op":"uninstall","id":"tasks","erase":true,"confirm":"tasks","uid":0,"at":"x"}]}`)
	writePending(t, PendingPath(dir), `{"v":1,"changes":[{"op":"install","id":"sample","uid":0,"at":"y"}]}`)
	fake := newFake()
	log := applyPending(t, dir, fake, nil)
	if fake.calls() != 1 || fake.changes[0][0].ID != "sample" || fake.changes[0][0].Action != "add" {
		t.Fatalf("changes applied = %+v, want only add sample", fake.changes)
	}
	aside := PendingPath(dir) + ".interrupted-20261117T101500Z"
	if b, err := os.ReadFile(aside); err != nil || !strings.Contains(string(b), `"erase":true`) { //nolint:gosec // a path of the test's directory
		t.Fatalf("interrupted file kept as %s: %q %v", aside, b, err)
	}
	if !strings.Contains(log, "a previous start stopped while applying them; none of them is applied again") ||
		!strings.Contains(log, "pending addon change applied") {
		t.Errorf("log:\n%s", log)
	}
	if _, err := os.Lstat(applyingPath(dir)); !os.IsNotExist(err) {
		t.Errorf("%s after the start: %v", applyingPath(dir), err)
	}
}

// When the interrupted file cannot be set aside, nothing runs: moving the
// new file would replace it. Both files stay for the next start.
func TestPendingWaitsWhileInterruptedStays(t *testing.T) {
	dir := shortDir(t)
	writePending(t, applyingPath(dir), `{"v":1,"changes":[{"op":"install","id":"tasks","uid":0,"at":"x"}]}`)
	writePending(t, PendingPath(dir), `{"v":1,"changes":[{"op":"install","id":"sample","uid":0,"at":"y"}]}`)
	blocker := PendingPath(dir) + ".interrupted-20261117T101500Z"
	if err := os.MkdirAll(filepath.Join(blocker, "full"), 0o700); err != nil {
		t.Fatal(err)
	}
	fake := newFake()
	log := applyPending(t, dir, fake, nil)
	if fake.calls() != 0 {
		t.Fatalf("changes applied = %+v, want none", fake.changes)
	}
	for _, p := range []string{PendingPath(dir), applyingPath(dir)} {
		if _, err := os.Lstat(p); err != nil {
			t.Errorf("%s after the start: %v, want kept", p, err)
		}
	}
	if !strings.Contains(log, "could not be set aside; none of them is applied again, and the changes saved since then wait") {
		t.Errorf("log:\n%s", log)
	}
}

// When the file cannot be moved before applying, nothing runs and it waits.
func TestPendingNotMovedNotApplied(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root renames in a read-only directory")
	}
	dir := shortDir(t)
	writePending(t, PendingPath(dir), `{"v":1,"changes":[{"op":"install","id":"sample","uid":0,"at":"y"}]}`)
	if err := os.Chmod(dir, 0o500); err != nil { //nolint:gosec // a directory mode under test
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) }) //nolint:gosec // the directory back to its mode
	fake := newFake()
	log := applyPending(t, dir, fake, nil)
	if fake.calls() != 0 {
		t.Fatalf("changes applied = %+v, want none", fake.changes)
	}
	if _, err := os.Lstat(PendingPath(dir)); err != nil {
		t.Errorf("pending file after the start: %v, want kept", err)
	}
	if !strings.Contains(log, "could not be moved before applying them; they wait for the next start") {
		t.Errorf("log:\n%s", log)
	}
}
