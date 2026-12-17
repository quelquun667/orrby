// Package checkup runs the checkup shown at the end of the setup wizard and
// again from Administration (owner's decision, 15/11/2026): a list of what works and what
// does not, each line with a status and what to do.
//
// The server never sends sentences: a Finding carries a stable ID, a Status,
// a Reason (which text) and Params (the numbers and names the text shows).
// The interface writes the text, in French or English, from ID and Reason
// (web/messages: checkup_<id>_<reason>, dots and dashes as underscores).
//
// The findings, in the order they are listed (IDs and reasons are a contract
// with the interface; add, never rename):
//
//	disk.free          ok | warning low | problem very_low | unchecked measure_failed
//	                   params: freeBytes, totalBytes, freePercent (one decimal), path,
//	                   backend (local | s3: which thresholds, and which text),
//	                   lowBytes, veryLowBytes (the thresholds applied)
//	disk.size          ok | warning small | unchecked measure_failed
//	                   params: totalBytes, path
//	data.writable      ok | problem not_writable | unchecked measure_failed
//	                   params: path (the folder that refused), error (errno name)
//	data.owner         ok | warning other_owner | warning open_to_others
//	                   params: path, uid, gid, processUid, processGid, mode ("0750")
//	s3.reach, s3.clock, s3.credentials, s3.bucket, s3.write, s3.read, s3.delete
//	                   only when S3 is the storage (or being tried in the wizard);
//	                   ok | problem <storage.S3Reason*> | unchecked skipped;
//	                   s3.clock: ok | warning skewed | problem skewed | unchecked no_date,
//	                   params: skewSeconds (signed: S3 minus Orrby)
//	                   s3.bucket also has, for the off-site copy only (OffsiteS3Findings,
//	                   which lists its prefix): problem list_denied
//	s3.keys            only when S3 is the storage and its keys cannot be read:
//	                   problem vault_locked | problem keys_missing | problem misconfigured
//	s3.encryption      only when S3 is the storage and Input.FilesCrypt is set:
//	                   ok (on, encrypting) | ok off | ok decrypting | warning pending |
//	                   warning key_not_downloaded | warning problems (params: count) |
//	                   warning paused (params: pauseReason); see FilesCryptFindings
//	s3.versions        the same, and only when Input.Guards is set: ok | warning kept
//	secrets.key        ok saved (no secret stored yet: reminder) | warning backup
//	                   (secrets stored: losing secret.key loses them) |
//	                   problem locked, params: path, reason (secrets.LockReason), count
//	https.certificate  unchecked no_base_url | unchecked plain_http |
//	                   unchecked unreachable (Orrby could not reach its own URL:
//	                   common behind NAT or split DNS, check in a browser) |
//	                   ok | warning expires_soon | problem expired | problem untrusted |
//	                   problem wrong_name
//	                   params: host, notAfter (RFC 3339), daysLeft, issuer, names (comma separated)
//	proxy.trusted      ok direct (no proxy header seen, none declared) |
//	                   ok declared (ORRBY_TRUSTED_PROXIES set) |
//	                   warning undeclared (proxy headers came from a peer that
//	                   is not trusted: client addresses are wrong, rate limits
//	                   count the proxy), params: peer, requests, lastSeen (RFC 3339);
//	                   only once that peer sent ProxyMinRequests requests with
//	                   proxy headers: anyone can send one, and an admin who
//	                   declares the peer shown makes it a trusted proxy
//
// Mounted spaces: mount.<space id>.<check>, see mounts.go.
//
// The thresholds are constants below, each with its reason.
package checkup

import (
	"context"
	"crypto/x509"
	"math"
	"net/netip"
	"time"

	"github.com/quelquun667/orrby/internal/storage"
)

// Status is how a finding went.
type Status string

// The statuses, from best to worst; Unchecked means the check could not run
// and the interface says how to check by hand.
const (
	OK        Status = "ok"
	Warning   Status = "warning"
	Problem   Status = "problem"
	Unchecked Status = "unchecked"
)

// Finding is one line of the checkup.
type Finding struct {
	ID     string `json:"id"`
	Status Status `json:"status"`
	// Reason picks the text; "" for a plain ok.
	Reason string `json:"reason,omitempty"`
	// Params are the values the text shows: numbers (bytes, days, seconds)
	// and short strings (paths, host names). Never a secret.
	Params map[string]any `json:"params,omitempty"`
}

// Report is a whole checkup.
type Report struct {
	CheckedAt time.Time `json:"checkedAt"`
	Findings  []Finding `json:"findings"`
}

// Thresholds.
const (
	// GiB is 2^30 bytes; the interface shows sizes in Gio/GiB.
	GiB = int64(1) << 30

	// A problem below max(VeryLowFreeFloor, min(VeryLowFreePercent % of the
	// partition, VeryLowFreeCap)): 2 GiB is one long phone video, and a tus
	// upload is written whole on the data partition even with S3; under 5 %
	// ext4 keeps its blocks reserved for root, so Orrby (uid 1000) hits "no
	// space left" before df shows 0; the database copies taken before each
	// migration (3 kept) need room too. The cap keeps a big disk from being
	// a problem with tens of GiB free (5 % of 20 TB is 1 TB).
	VeryLowFreeFloor   = 2 * GiB
	VeryLowFreePercent = 5.0
	VeryLowFreeCap     = 20 * GiB
	// A warning below max(LowFreeFloor, min(LowFreePercent %, LowFreeCap)):
	// 10 GiB is a few months of photos from one phone; 90 % full is where
	// filesystems slow down and where monitoring tools usually alert.
	LowFreeFloor   = 10 * GiB
	LowFreePercent = 10.0
	LowFreeCap     = 50 * GiB
	// SmallPartition: with local storage, a data partition under 32 GiB (a
	// Raspberry Pi card, a small VM's root) is too small for a file cloud,
	// whatever is free today. Not checked with S3, where files live elsewhere.
	SmallPartition = 32 * GiB

	// With S3 the data partition keeps no file for good, only the database,
	// its copies and the uploads in progress; but a tus upload is written
	// whole on it before it goes to S3. So the percentages do not apply (a
	// 1 TB disk with 60 GiB free is fine), only room for uploads: a problem
	// under S3VeryLowFree (VeryLowFreeFloor: one long phone video cannot
	// land), a warning under S3LowFree (8 GiB: two 4 GiB uploads at once,
	// a long 4K video or a FAT32 file at its limit, plus the database and
	// its copies).
	S3VeryLowFree = VeryLowFreeFloor
	S3LowFree     = 8 * GiB

	// ProxyMinRequests is how many requests with proxy headers a peer
	// outside ORRBY_TRUSTED_PROXIES must send before proxy.trusted names it:
	// a real proxy sends them on every request; a client forging one header
	// must not get its address shown to the admin as "your proxy".
	ProxyMinRequests = 20

	// A certificate is a warning with less than CertWarnDays left: Let's
	// Encrypt renews at 30 days left, so 21 means renewal has failed for
	// 9 days; a problem with less than CertProblemDays left (or expired).
	CertWarnDays    = 21
	CertProblemDays = 7
	// CertDialTimeout bounds the connection to ORRBY_BASE_URL.
	CertDialTimeout = 5 * time.Second

	// S3 refuses signed requests more than 15 minutes off (AWS and MinIO:
	// RequestTimeTooSkewed). A warning from ClockWarn (1 minute: the clocks
	// are not synchronized, and they drift), a problem from ClockProblem
	// (10 minutes: little margin before every request fails).
	ClockWarn    = time.Minute
	ClockProblem = 10 * time.Minute
)

// ProxyPeer is a peer that sent proxy headers without being a trusted proxy.
type ProxyPeer struct {
	Addr     string
	Requests int
	LastSeen time.Time
}

// DiskUsage is the size and free space of a partition, in bytes. Free is
// what an unprivileged process may use (statfs f_bavail).
type DiskUsage struct {
	Total, Free int64
}

// Input is what the checkup looks at. The API fills it from its config and
// state, or from the wizard's unsaved choice.
type Input struct {
	DataDir       string // ORRBY_DATA_DIR
	SecretKeyPath string // <data dir>/secret.key
	BaseURL       string // Orrby's address in effect (ORRBY_BASE_URL, else the saved one), "" if none
	// TrustedProxies is ORRBY_TRUSTED_PROXIES.
	TrustedProxies []netip.Prefix
	// UntrustedProxy is the peer outside TrustedProxies that sent the most
	// requests with proxy headers (X-Forwarded-For, Forwarded, X-Real-IP,
	// X-Forwarded-Proto) since Orrby started; zero if none.
	UntrustedProxy ProxyPeer
	// Storage is the chosen storage (Kind and State); S3 is its config, with
	// the keys, when Kind is S3 and State is ready.
	Storage storage.Status
	S3      *storage.S3Config
	// VaultLocked, VaultReason and SecretCount describe the secrets store.
	VaultLocked bool
	VaultReason string
	SecretCount int
	// Mounts are the mounted spaces (setup: the ones being created).
	Mounts []MountInput
	// FilesCrypt is the encryption of the files (nil: not looked at, as in
	// the wizard before the server is set up).
	FilesCrypt *FilesCrypt
	// Guards are the S3 bucket's versioning, object lock and replication
	// (nil: not read, as in the overview, which stays off the network).
	Guards *storage.BucketGuards
}

// Checker runs the checkup. Its functions are replaced in tests; the zero
// value uses the real ones.
type Checker struct {
	// Disk measures the partition that holds path.
	Disk func(path string) (DiskUsage, error)
	// TestS3 is storage.TestS3.
	TestS3 func(ctx context.Context, cfg storage.S3Config) storage.S3TestReport
	Now    func() time.Time
	// DialTLS returns the certificate chain a TLS server sends (nil: a
	// real connection); tests serve their own chains.
	DialTLS func(ctx context.Context, addr, serverName string) ([]*x509.Certificate, error)
	// Roots are the authorities https.certificate trusts (nil: the system's).
	Roots *x509.CertPool
}

func (c Checker) withDefaults() Checker {
	if c.Disk == nil {
		c.Disk = diskUsage
	}
	if c.TestS3 == nil {
		c.TestS3 = storage.TestS3
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	if c.DialTLS == nil {
		c.DialTLS = dialTLS
	}
	return c
}

// Run runs every check and lists the findings in the package's order. It
// never fails: a check that cannot run is Unchecked.
func (c Checker) Run(ctx context.Context, in Input) Report {
	c = c.withDefaults()
	var out []Finding
	out = append(out, c.checkDisk(in)...)
	out = append(out, checkDataDir(in)...)
	out = append(out, c.checkS3(ctx, in)...)
	out = append(out, checkFilesCrypt(in)...)
	out = append(out, checkSecretKey(in))
	out = append(out, c.checkCertificate(ctx, in, c.Now()))
	out = append(out, checkProxy(in))
	for _, m := range in.Mounts {
		out = append(out, MountFindings(m)...)
	}
	return Report{CheckedAt: c.Now().UTC(), Findings: out}
}

// freeLimit is max(floor, min(percent % of total, ceiling)).
func freeLimit(total int64, percent float64, floor, ceiling int64) int64 {
	pct := int64(float64(total) * percent / 100)
	return max(floor, min(pct, ceiling))
}

// DiskFindings judges a partition's usage (disk.free, then disk.size when
// local is set). local false is S3: see S3LowFree.
func DiskFindings(u DiskUsage, path string, local bool) []Finding {
	pct := 0.0
	if u.Total > 0 {
		pct = math.Round(float64(u.Free)*1000/float64(u.Total)) / 10
	}
	backend, low, veryLow := storage.KindS3, S3LowFree, S3VeryLowFree
	if local {
		backend = storage.KindLocal
		low = freeLimit(u.Total, LowFreePercent, LowFreeFloor, LowFreeCap)
		veryLow = freeLimit(u.Total, VeryLowFreePercent, VeryLowFreeFloor, VeryLowFreeCap)
	}
	free := Finding{ID: "disk.free", Status: OK, Params: map[string]any{
		"freeBytes": u.Free, "totalBytes": u.Total, "freePercent": pct, "path": path,
		"backend": backend, "lowBytes": low, "veryLowBytes": veryLow,
	}}
	switch {
	case u.Free < veryLow:
		free.Status, free.Reason = Problem, "very_low"
	case u.Free < low:
		free.Status, free.Reason = Warning, "low"
	}
	out := []Finding{free}
	if local {
		size := Finding{ID: "disk.size", Status: OK, Params: map[string]any{"totalBytes": u.Total, "path": path}}
		if u.Total < SmallPartition {
			size.Status, size.Reason = Warning, "small"
		}
		out = append(out, size)
	}
	return out
}

func (c Checker) checkDisk(in Input) []Finding {
	local := in.Storage.Kind != storage.KindS3
	u, err := c.Disk(in.DataDir)
	if err != nil {
		out := []Finding{{ID: "disk.free", Status: Unchecked, Reason: "measure_failed", Params: map[string]any{"path": in.DataDir}}}
		if local {
			out = append(out, Finding{ID: "disk.size", Status: Unchecked, Reason: "measure_failed", Params: map[string]any{"path": in.DataDir}})
		}
		return out
	}
	return DiskFindings(u, in.DataDir, local)
}

// S3Findings turns a storage.TestS3 report into findings s3.<step>, with the
// clock thresholds.
func S3Findings(rep storage.S3TestReport) []Finding {
	out := make([]Finding, 0, len(rep.Steps))
	for _, st := range rep.Steps {
		f := Finding{ID: "s3." + string(st.Step), Status: OK}
		switch st.Outcome {
		case storage.S3Skipped:
			f.Status, f.Reason = Unchecked, "skipped"
		case storage.S3Failed:
			f.Status, f.Reason = Problem, st.Reason
		}
		if st.Step == storage.S3StepClock {
			f = clockFinding(rep, st)
		}
		out = append(out, f)
	}
	return out
}

// ReasonListDenied is the s3.bucket reason of keys that may not list the
// bucket. Only the off-site copy needs the listing (it lists its prefix to
// rotate, plan and show the copies); the storage does not.
const ReasonListDenied = "list_denied"

// OffsiteS3Findings is S3Findings for the off-site copy: keys that may not
// list the bucket are a problem on s3.bucket, since the copy fails on its
// first listing, every time. A bucket already failed keeps its own reason.
func OffsiteS3Findings(rep storage.S3TestReport) []Finding {
	out := S3Findings(rep)
	if !rep.ListDenied {
		return out
	}
	for i := range out {
		if out[i].ID == "s3."+string(storage.S3StepBucket) && out[i].Status == OK {
			out[i].Status, out[i].Reason = Problem, ReasonListDenied
		}
	}
	return out
}

func clockFinding(rep storage.S3TestReport, st storage.S3StepResult) Finding {
	f := Finding{ID: "s3.clock", Status: OK}
	if !rep.ClockKnown || st.Outcome != storage.S3OK {
		f.Status, f.Reason = Unchecked, storage.S3ReasonNoDate
		return f
	}
	skew := rep.ClockSkew
	f.Params = map[string]any{"skewSeconds": int64(skew.Round(time.Second) / time.Second)}
	switch skew = skew.Abs(); {
	case skew >= ClockProblem:
		f.Status, f.Reason = Problem, "skewed"
	case skew >= ClockWarn:
		f.Status, f.Reason = Warning, "skewed"
	}
	return f
}

func (c Checker) checkS3(ctx context.Context, in Input) []Finding {
	if in.Storage.Kind != storage.KindS3 {
		return nil
	}
	if in.Storage.State != storage.StateReady || in.S3 == nil {
		reason := string(in.Storage.State)
		if reason == string(storage.StateReady) {
			reason = string(storage.StateMisconfigured)
		}
		return []Finding{{ID: "s3.keys", Status: Problem, Reason: reason}}
	}
	return S3Findings(c.TestS3(ctx, *in.S3))
}
