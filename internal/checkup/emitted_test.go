package checkup

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"flag"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/filecrypt"
	"github.com/quelquun667/orrby/internal/space"
	"github.com/quelquun667/orrby/internal/storage"
)

// The interface writes the text of a finding from its (id, status, reason):
// a combination it has no text for reads "Unknown finding ()". This test
// lists every combination the checks can emit, by running each of them over
// the inputs that make it say something different, and compares the list to
// testdata/emitted.json. The web test web/src/lib/storage/checkup-emitted.
// test.ts reads the same file and requires a text, in both languages, for
// each line. So a new reason cannot ship without its text: this test fails
// until the file is regenerated (go test ./internal/checkup -run TestEmitted
// -update), and then the web test fails until the text is written.

var update = flag.Bool("update", false, "rewrite testdata/emitted.json")

// emitted is one combination. Backend is the disk.free param that picks its
// text (local or s3), empty for every other finding.
type emitted struct {
	ID      string `json:"id"`
	Status  Status `json:"status"`
	Reason  string `json:"reason"`
	Backend string `json:"backend,omitempty"`
}

func collect(set map[emitted]bool, findings ...Finding) {
	for _, f := range findings {
		e := emitted{ID: f.ID, Status: f.Status, Reason: f.Reason}
		if b, ok := f.Params["backend"].(string); ok {
			e.Backend = b
		}
		set[e] = true
	}
}

func emitAll(t *testing.T) []emitted {
	t.Helper()
	set := map[emitted]bool{}
	ctx := context.Background()

	// disk.free and disk.size, local and S3, from plenty to nothing, and a
	// partition that cannot be measured.
	for _, local := range []bool{true, false} {
		for _, u := range []DiskUsage{
			{Total: 500 * GiB, Free: 400 * GiB},
			{Total: 500 * GiB, Free: 9 * GiB},
			{Total: 500 * GiB, Free: GiB},
			{Total: 20 * GiB, Free: 15 * GiB},
		} {
			collect(set, DiskFindings(u, "/data", local)...)
		}
	}
	for _, kind := range []string{storage.KindLocal, storage.KindS3} {
		fail := Checker{Disk: func(string) (DiskUsage, error) { return DiskUsage{}, errors.New("no") }}
		collect(set, fail.checkDisk(Input{DataDir: "/data", Storage: storage.Status{Kind: kind}})...)
	}

	// data.writable and data.owner: no folder, a good one, one that is not
	// there, and every owner case.
	dir := t.TempDir()
	collect(set, checkDataDir(Input{})...)
	collect(set, checkDataDir(Input{DataDir: dir})...)
	collect(set, checkDataDir(Input{DataDir: filepath.Join(dir, "absent")})...)
	for _, o := range []FileOwner{{UID: 1000, Mode: 0o750}, {UID: 0, Mode: 0o750}, {UID: 1000, Mode: 0o755}} {
		collect(set, OwnerFinding("/data", o, ProcessIDs{UID: 1000, GID: 1000}))
	}

	// s3.*: every step ends ok, failed with each reason, or skipped; the
	// clock has its own cases; s3.keys follows the storage state. A reason
	// is tried on every step, which is more than the storage layer gives.
	steps := []storage.S3Step{storage.S3StepReach, storage.S3StepClock, storage.S3StepCredentials,
		storage.S3StepBucket, storage.S3StepWrite, storage.S3StepRead, storage.S3StepDelete}
	reasons := []string{storage.S3ReasonDNS, storage.S3ReasonRefused, storage.S3ReasonTimeout, storage.S3ReasonTLS,
		storage.S3ReasonNotS3, storage.S3ReasonNoDate, storage.S3ReasonAccessKey, storage.S3ReasonSignature,
		storage.S3ReasonTimeSkewed, storage.S3ReasonNoBucket, storage.S3ReasonWrongRegion, storage.S3ReasonDenied,
		storage.S3ReasonMismatch, storage.S3ReasonOther}
	for _, outcome := range []storage.S3Outcome{storage.S3OK, storage.S3Skipped} {
		rep := storage.S3TestReport{ClockKnown: true}
		for _, s := range steps {
			rep.Steps = append(rep.Steps, storage.S3StepResult{Step: s, Outcome: outcome})
		}
		collect(set, S3Findings(rep)...)
	}
	for _, reason := range reasons {
		for _, s := range steps {
			if reason == storage.S3ReasonNoDate && s != storage.S3StepClock {
				continue // no_date is the clock's alone
			}
			rep := storage.S3TestReport{ClockKnown: true, Steps: []storage.S3StepResult{
				{Step: s, Outcome: storage.S3Failed, Reason: reason}}}
			collect(set, S3Findings(rep)...)
		}
	}
	// The off-site copy lists the bucket: keys that may not are a problem.
	denied := storage.S3TestReport{ClockKnown: true, ListDenied: true}
	for _, s := range steps {
		denied.Steps = append(denied.Steps, storage.S3StepResult{Step: s, Outcome: storage.S3OK})
	}
	collect(set, OffsiteS3Findings(denied)...)
	for _, skew := range []time.Duration{0, -2 * time.Minute, 11 * time.Minute} {
		collect(set, S3Findings(storage.S3TestReport{ClockKnown: true, ClockSkew: skew,
			Steps: []storage.S3StepResult{{Step: storage.S3StepClock, Outcome: storage.S3OK}}})...)
	}
	collect(set, S3Findings(storage.S3TestReport{
		Steps: []storage.S3StepResult{{Step: storage.S3StepClock, Outcome: storage.S3OK}}})...)
	for _, state := range []storage.State{storage.StateVaultLocked, storage.StateKeysMissing, storage.StateMisconfigured, storage.StateReady} {
		// Ready without a config is "misconfigured" too.
		collect(set, Checker{}.checkS3(ctx, Input{Storage: storage.Status{Kind: storage.KindS3, State: state}})...)
	}

	// s3.encryption and s3.versions: every state, pause and guard that
	// changes what they say.
	guards := []storage.BucketGuards{
		{Versioning: "off", ObjectLock: "off", Replication: "off"},
		{Versioning: "enabled", ObjectLock: "off", Replication: "off"},
		{Versioning: "enabled", ObjectLock: "off", Replication: "off", CanDeleteVersions: true},
		{Versioning: "unknown", ObjectLock: "unknown", Replication: "unknown"},
	}
	for _, state := range []filecrypt.State{filecrypt.StateOff, filecrypt.StateEncrypting, filecrypt.StateOn, filecrypt.StateDecrypting} {
		for _, key := range []bool{false, true} {
			for _, shown := range []bool{false, true} {
				for _, reason := range []filecrypt.PauseReason{"", filecrypt.PauseAdmin, filecrypt.PauseProblems} {
					for _, problems := range []int64{0, 2} {
						fc := FilesCrypt{State: state, KeyPrepared: key, RecoveryShown: shown,
							Paused: reason != "", PauseReason: reason, Problems: problems}
						for i := range guards {
							collect(set, FilesCryptFindings(fc, &guards[i])...)
						}
					}
				}
			}
		}
	}

	// secrets.key
	for _, in := range []Input{
		{}, {SecretCount: 2}, {Storage: storage.Status{Kind: storage.KindS3}}, {VaultLocked: true, VaultReason: "x"},
	} {
		collect(set, SecretKeyFinding(in))
	}

	// https.certificate: every way the address and the chain can go.
	ca := newCA(t)
	day := 24 * time.Hour
	chain := func(names []string, from, to time.Duration, signed bool) []*x509.Certificate {
		var issuer *testCA
		if signed {
			issuer = &ca
		}
		c, _ := leaf(t, issuer, names, certNow.Add(from), certNow.Add(to))
		return []*x509.Certificate{c}
	}
	for _, c := range [][]*x509.Certificate{
		nil,
		chain([]string{"orrby.example"}, -60*day, 60*day, true),
		chain([]string{"orrby.example"}, -60*day, 10*day, true),
		chain([]string{"orrby.example"}, -60*day, 3*day, true),
		chain([]string{"orrby.example"}, -90*day, -day, true),
		chain([]string{"other.example"}, -60*day, 60*day, true),
		chain([]string{"orrby.example"}, -60*day, 60*day, false),
		chain([]string{"orrby.example"}, 30*day, 120*day, true),
	} {
		collect(set, CertFinding(c, "orrby.example", ca.pool, certNow))
	}
	dial := func(context.Context, string, string) ([]*x509.Certificate, error) { return nil, errors.New("down") }
	for _, base := range []string{"", "http://orrby.example", "https://orrby.example", "::bad"} {
		collect(set, Checker{DialTLS: dial}.checkCertificate(ctx, Input{BaseURL: base}, certNow))
	}

	// proxy.trusted
	trusted := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	collect(set, ProxyFinding(nil, ProxyPeer{}),
		ProxyFinding(trusted, ProxyPeer{}),
		ProxyFinding(nil, ProxyPeer{Addr: "10.0.0.1", Requests: ProxyMinRequests, LastSeen: certNow}))

	// Mounted spaces: the probe, the status and the flags, in every
	// combination that changes what a check says.
	roots := []space.RootReason{"", space.RootBadPath, space.RootMissing, space.RootNotDir,
		space.RootNotUnderMounts, space.RootIsData, space.RootContainsData, space.RootInsideData, space.RootUnverified}
	states := []space.State{"", space.StatePending, space.StateScanning, space.StateReady,
		space.StateOffline, space.StateSuspectEmpty, space.StateError}
	watches := []space.WatchState{space.WatchOn, space.WatchPartial, space.WatchUnsupported, space.WatchOff, ""}
	probes := []space.Probe{
		{Readable: true, WriteTried: true, Writable: true},
		{Readable: true},
		{ReadErr: "EACCES"},
		{Readable: true, WriteTried: true, FSReadOnly: true},
		{Readable: true, WriteTried: true, Writable: true, DataDirInside: true},
		{Readable: true, WriteTried: true, Writable: true, TrashTaken: true},
	}
	flags := []struct{ readOnly, planned bool }{{false, false}, {true, false}, {false, true}}
	for _, root := range roots {
		for _, offline := range []bool{false, true} {
			for _, st := range states {
				for _, errText := range []string{"", "replaced"} {
					for _, w := range watches {
						for _, skipped := range []map[space.SkipReason]int64{nil, {space.SkipBadName: 2}} {
							for _, p := range probes {
								for _, fl := range flags {
									p.Root, p.Offline = root, offline
									collect(set, MountFindings(MountInput{SpaceID: 7, Name: "photos", Probe: p,
										ReadOnly: fl.readOnly, Planned: fl.planned, WatchLimit: 8192,
										Status: space.Status{Watch: w, Progress: space.Progress{State: st, Error: errText, Skipped: skipped}}})...)
								}
							}
						}
					}
				}
			}
		}
	}

	out := make([]emitted, 0, len(set))
	for e := range set {
		out = append(out, e)
	}
	key := func(e emitted) string {
		return strings.Join([]string{e.ID, string(e.Status), e.Reason, e.Backend}, "\x00")
	}
	sort.Slice(out, func(i, j int) bool { return key(out[i]) < key(out[j]) })
	return out
}

func TestEmittedFindingsAreListedForTheInterface(t *testing.T) {
	got, err := json.MarshalIndent(emitAll(t), "", "\t")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	const path = "testdata/emitted.json"
	if *update {
		if err := os.MkdirAll("testdata", 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path) //nolint:gosec // G304: a fixed path of this package
	if err != nil {
		t.Fatalf("%v: run go test ./internal/checkup -run TestEmitted -update", err)
	}
	if string(want) != string(got) {
		t.Errorf("the findings the checks can emit changed: run go test ./internal/checkup -run TestEmitted -update, "+
			"then write the missing texts (web/messages, web/src/lib/storage/checkup.ts) until the web test checkup-emitted passes.\nnow:\n%s", got)
	}
}
