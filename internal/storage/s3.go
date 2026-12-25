package storage

import (
	"context"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/quelquun667/orrby/internal/secrets"
)

// S3Config is where an S3 storage keeps its objects. Every field but the keys
// is a setting (see the Setting* names); the keys live in the secrets store
// (SecretS3AccessKey, SecretS3SecretKey).
type S3Config struct {
	// Endpoint is the service's base URL, scheme included:
	// "https://s3.eu-west-3.amazonaws.com", "http://minio:9000". No path, no
	// query, no user info.
	Endpoint string
	// Region is the bucket's region ("us-east-1" when the service ignores it,
	// as MinIO does). Empty means "us-east-1".
	Region string
	// Bucket is the bucket's name (3 to 63 characters: lowercase letters,
	// digits, dots and dashes).
	Bucket string
	// Prefix is put before every object name, so one bucket can hold other
	// things: "" or a path such as "orrby/" (stored with its final slash,
	// see NormalizePrefix).
	Prefix string
	// PathStyle addresses the bucket as endpoint/bucket instead of
	// bucket.endpoint: MinIO and most self-hosted services need it.
	PathStyle bool
	// AccessKey and SecretKey are the credentials. They never appear in a log
	// or an API answer.
	AccessKey secrets.Value
	SecretKey secrets.Value
}

// Field error codes of S3Config.Validate, the same words as the API's
// FieldCode.
const (
	fieldRequired = "required"
	fieldInvalid  = "invalid"
	fieldTooLong  = "too_long"
)

var bucketPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)

// maxPrefix bounds Prefix, well under S3's 1024-byte object names.
const maxPrefix = 256

// NormalizePrefix trims spaces and slashes around p and adds one final slash
// ("" stays ""): " /orrby/files " becomes "orrby/files/".
func NormalizePrefix(p string) string {
	p = strings.Trim(strings.TrimSpace(p), "/")
	if p == "" {
		return ""
	}
	return p + "/"
}

// Validate checks the config without contacting the service. It returns the
// field errors by JSON field name (endpoint, region, bucket, prefix,
// accessKey, secretKey), empty when the config is usable. Prefix must
// already be normalized.
func (c S3Config) Validate() map[string]string {
	fields := map[string]string{}
	switch u, err := url.Parse(c.Endpoint); {
	case strings.TrimSpace(c.Endpoint) == "":
		fields["endpoint"] = fieldRequired
	case err != nil, u.Scheme != "http" && u.Scheme != "https", u.Host == "", u.User != nil,
		u.Path != "" && u.Path != "/", u.RawQuery != "", u.Fragment != "",
		// A host beyond ASCII is written in its punycode form (xn--):
		// Identity lowercases the host, and Unicode case folding would
		// give two hosts one identity (the Kelvin sign U+212A and "k").
		strings.ContainsFunc(u.Host, func(r rune) bool { return r > unicode.MaxASCII }):
		fields["endpoint"] = fieldInvalid
	}
	if len(c.Region) > 64 || strings.ContainsAny(c.Region, " /\\") {
		fields["region"] = fieldInvalid
	}
	switch {
	case c.Bucket == "":
		fields["bucket"] = fieldRequired
	case !bucketPattern.MatchString(c.Bucket) || strings.Contains(c.Bucket, ".."):
		fields["bucket"] = fieldInvalid
	}
	switch {
	case len(c.Prefix) > maxPrefix:
		fields["prefix"] = fieldTooLong
	case c.Prefix != NormalizePrefix(c.Prefix), strings.Contains(c.Prefix, "//"),
		strings.ContainsAny(c.Prefix, "\\\x00"):
		fields["prefix"] = fieldInvalid
	}
	if c.AccessKey.IsZero() {
		fields["accessKey"] = fieldRequired
	}
	if c.SecretKey.IsZero() {
		fields["secretKey"] = fieldRequired
	}
	return fields
}

// ValidateNew is Validate for a config typed now (a backup copy's bucket):
// the prefix also holds no control character and no "." or ".." segment.
// Validate alone stays the rule for a config saved before 1.10.0, which
// must keep working (owner's decision, 2026-12-13).
func (c S3Config) ValidateNew() map[string]string {
	fields := c.Validate()
	if _, bad := fields["prefix"]; !bad && !cleanPrefix(c.Prefix) {
		fields["prefix"] = fieldInvalid
	}
	return fields
}

// ValidateNewStorage is ValidateNew for the bucket that keeps the files (the
// setup's storage, a move's target): no segment of the prefix may be
// "thumbs" or shaped like a UUID either. Under such a prefix our objects
// would be keys of an installation living one level up ("x/thumbs/<UUID>"
// is a thumbnail for the one under "x/"), and its sweep would delete them
// as its orphans; and the other way round.
func (c S3Config) ValidateNewStorage() map[string]string {
	fields := c.ValidateNew()
	if _, bad := fields["prefix"]; !bad && reservedPrefix(c.Prefix) {
		fields["prefix"] = fieldInvalid
	}
	return fields
}

// cleanPrefix reports a normalized prefix without control characters and
// without "." or ".." segments: S3 takes them as they are, and the page
// shows the prefix to an administrator who reads it back.
func cleanPrefix(prefix string) bool {
	if strings.ContainsFunc(prefix, unicode.IsControl) {
		return false
	}
	for _, seg := range strings.Split(strings.TrimSuffix(prefix, "/"), "/") {
		if seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

// uuidSegment is a segment shaped like an object key's UUID, in any case.
var uuidSegment = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// reservedPrefix reports a prefix with a segment an object key may hold:
// "thumbs", or a UUID (the sweep's marker is one too).
func reservedPrefix(prefix string) bool {
	for _, seg := range strings.Split(strings.TrimSuffix(prefix, "/"), "/") {
		if strings.EqualFold(seg, "thumbs") || uuidSegment.MatchString(seg) {
			return true
		}
	}
	return false
}

// ParentPrefixes lists the prefixes above a normalized prefix, nearest
// first, down to the root of the bucket (""): "a/b/" gives "a/" and "".
func ParentPrefixes(prefix string) []string {
	var out []string
	p := strings.TrimSuffix(prefix, "/")
	for p != "" {
		i := strings.LastIndexByte(p, '/')
		if i < 0 {
			out = append(out, "")
			break
		}
		p = p[:i]
		out = append(out, p+"/")
	}
	return out
}

// The S3 storage itself (NewS3, its methods, AbortStale) is in s3store.go,
// TestS3's steps in s3check.go, the error reasons in s3errors.go.

// S3Step is one step of TestS3, in the order they run.
type S3Step string

// The steps of TestS3. A step that fails makes the next ones "skipped",
// except S3StepClock, which only needs an answer with a Date header.
const (
	S3StepReach       S3Step = "reach"       // the endpoint answers over HTTP(S)
	S3StepClock       S3Step = "clock"       // the service's clock against ours
	S3StepCredentials S3Step = "credentials" // the keys are accepted
	S3StepBucket      S3Step = "bucket"      // the bucket exists and the keys may use it
	S3StepWrite       S3Step = "write"       // a test object is written
	S3StepRead        S3Step = "read"        // and read back the same
	S3StepDelete      S3Step = "delete"      // and deleted
)

// S3Outcome is how a step went.
type S3Outcome string

// The outcomes of a step.
const (
	S3OK      S3Outcome = "ok"
	S3Failed  S3Outcome = "failed"
	S3Skipped S3Outcome = "skipped" // an earlier step failed
)

// The reasons a step fails, stable words the interface turns into text.
const (
	S3ReasonDNS         = "dns"          // reach: the host name does not resolve
	S3ReasonRefused     = "refused"      // reach: connection refused
	S3ReasonTimeout     = "timeout"      // reach and later: no answer in time
	S3ReasonTLS         = "tls"          // reach: certificate not trusted or wrong name
	S3ReasonNotS3       = "not_s3"       // reach: answers, but not like S3
	S3ReasonNoDate      = "no_date"      // clock: no Date header to compare
	S3ReasonAccessKey   = "access_key"   // credentials: unknown access key
	S3ReasonSignature   = "signature"    // credentials: wrong secret key
	S3ReasonTimeSkewed  = "time_skewed"  // credentials: refused for the clock gap
	S3ReasonNoBucket    = "no_bucket"    // bucket: does not exist
	S3ReasonWrongRegion = "wrong_region" // bucket: lives in another region
	S3ReasonDenied      = "denied"       // bucket, write, read, delete: access denied
	S3ReasonMismatch    = "mismatch"     // read: the bytes read back differ
	S3ReasonOther       = "other"        // anything else (Detail says what)
)

// S3StepResult is the result of one step.
type S3StepResult struct {
	Step    S3Step
	Outcome S3Outcome
	// Reason is one of the S3Reason* words when Outcome is S3Failed (or
	// S3ReasonNoDate for an unknown clock), "" otherwise.
	Reason string
	// Detail is a short English text for the logs (the service's error code),
	// never shown as is and never holding a key.
	Detail string
}

// S3TestReport is what TestS3 found, one result per step in S3Step order.
type S3TestReport struct {
	Steps []S3StepResult
	// ClockSkew is the service's clock minus ours, valid when
	// ClockKnown (the clock step is S3OK).
	ClockSkew  time.Duration
	ClockKnown bool
	// ListDenied is true when the keys may not list the bucket. The storage
	// does not need to list, so it is no failure here: callers that list
	// (the off-site copy) make it one.
	ListDenied bool
	// TestObjectKept is true when the bucket is versioned and the keys may
	// not delete a version: the test object (65,536 bytes under
	// S3TestPrefix) stays as a noncurrent version with a delete marker.
	// It is no failure of the test.
	TestObjectKept bool
}

// S3TestTimeout bounds a whole TestS3.
const S3TestTimeout = 20 * time.Second

// S3TestPrefix is where TestS3 writes its test object:
// <prefix>.orrby-test/<random UUID>, deleted at the end.
const S3TestPrefix = ".orrby-test/"

// TestS3 checks cfg against the service, step by step, within S3TestTimeout:
// it never fails as a whole, every problem is a step result. The config is
// not saved anywhere; callers validate it first. The steps are in
// s3check.go.
func TestS3(ctx context.Context, cfg S3Config) S3TestReport {
	return testS3(ctx, cfg, s3Probe{now: time.Now})
}
