package storage

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"syscall"

	"github.com/minio/minio-go/v7"

	"github.com/quelquun667/orrby/internal/netguard"
)

// S3Error is a request to S3 that failed for a reason other than a missing
// object: the service is down or unreachable, refuses the keys, has no such
// bucket... It wraps ErrUnavailable, so the API answers 503
// storage_unavailable, and says why with one of the S3Reason* words. Its
// text never holds a key: Detail is the service's error code or the network
// error, never a request's headers.
type S3Error struct {
	Op     string // put, get, stat, delete, list uploads, abort upload
	Reason string // an S3Reason* word
	Detail string
	// Err is the error the request failed with. Only the refusal of
	// netguard is seen through it (errors.Is(err, netguard.ErrBlocked)):
	// a deadline or a cancel of the HTTP client must not look like the
	// caller's own context giving up.
	Err error
}

func (e *S3Error) Error() string {
	return "storage: s3 " + e.Op + ": " + e.Reason + " (" + e.Detail + ")"
}

// Unwrap makes errors.Is(err, ErrUnavailable) true, and errors.Is(err,
// netguard.ErrBlocked) for an address netguard refused.
func (e *S3Error) Unwrap() []error {
	if e.Err != nil && errors.Is(e.Err, netguard.ErrBlocked) {
		return []error{ErrUnavailable, netguard.ErrBlocked}
	}
	return []error{ErrUnavailable}
}

// wrap turns a minio-go error into ErrNotFound, the context's own error
// when the caller gave up (it is not the service's fault), or an S3Error.
func (s *S3) wrap(ctx context.Context, op string, err error) error { return wrapS3(ctx, op, err) }

// wrapS3 is S3.wrap, shared with S3Archives.
func wrapS3(ctx context.Context, op string, err error) error {
	if isS3NotFound(err) && minio.ToErrorResponse(err).Code != "NoSuchBucket" {
		return ErrNotFound
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return ctx.Err()
	}
	// What the request asked for is wrong, not the service: retrying gives
	// the same answer, so it is not "unavailable".
	switch code := minio.ToErrorResponse(err).Code; code {
	case "EntityTooLarge":
		return fmt.Errorf("storage: s3 %s: %s: %w", op, code, ErrTooLarge)
	case "InvalidArgument":
		return fmt.Errorf("storage: s3 %s: %s: %s", op, code, minio.ToErrorResponse(err).Message)
	}
	reason, detail := classifyS3(err)
	return &S3Error{Op: op, Reason: reason, Detail: detail, Err: err}
}

// isS3NotImplemented reports whether err says the service does not do what
// was asked (a copy made by the service itself, on an S3-compatible service
// that lacks CopyObject or UploadPartCopy): MinIO and AWS answer the code
// NotImplemented, some services only the HTTP status 501.
func isS3NotImplemented(err error) bool {
	resp := minio.ToErrorResponse(err)
	switch resp.Code {
	case "NotImplemented", "XNotImplemented":
		return true
	}
	return resp.StatusCode == http.StatusNotImplemented
}

// isS3NotFound reports whether err says the key (or, from a HEAD, maybe the
// bucket) does not exist.
func isS3NotFound(err error) bool {
	switch minio.ToErrorResponse(err).Code {
	case "NoSuchKey", "NoSuchObject", "NotFound", "NoSuchBucket":
		return true
	}
	return false
}

// S3Reason is the S3Reason* word of an error of the service: the Reason of
// an S3Error, or what classifyS3 finds in a minio-go or network error; ""
// for nil.
func S3Reason(err error) string {
	if err == nil {
		return ""
	}
	var se *S3Error
	if errors.As(err, &se) {
		return se.Reason
	}
	reason, _ := classifyS3(err)
	return reason
}

// classifyS3 names why a request failed: one of the S3Reason* words, and a
// short detail for the logs.
func classifyS3(err error) (reason, detail string) {
	if resp := minio.ToErrorResponse(err); resp.Code != "" {
		return s3CodeReason(resp.Code), resp.Code
	}
	if r := netReason(err); r != "" {
		return r, innerError(err)
	}
	return S3ReasonOther, innerError(err)
}

// s3CodeReason maps an S3 error code to a reason.
func s3CodeReason(code string) string {
	switch code {
	case "InvalidAccessKeyId", "InvalidToken":
		return S3ReasonAccessKey
	case "SignatureDoesNotMatch":
		return S3ReasonSignature
	case "RequestTimeTooSkewed":
		return S3ReasonTimeSkewed
	case "NoSuchBucket":
		return S3ReasonNoBucket
	case "AuthorizationHeaderMalformed", "PermanentRedirect", "IllegalLocationConstraintException",
		"InvalidRegion", "AuthorizationQueryParametersError":
		return S3ReasonWrongRegion
	case "AccessDenied", "AllAccessDisabled", "AccountProblem", "Forbidden":
		return S3ReasonDenied
	case "RequestTimeout":
		return S3ReasonTimeout
	}
	return S3ReasonOther
}

// netReason names a network failure, "" for anything else.
func netReason(err error) string {
	var dnsErr *net.DNSError
	var certErr *tls.CertificateVerificationError
	var unknownCA x509.UnknownAuthorityError
	var hostErr x509.HostnameError
	var invalidCert x509.CertificateInvalidError
	var recordErr tls.RecordHeaderError
	var netErr net.Error
	switch {
	case errors.As(err, &dnsErr):
		return S3ReasonDNS
	case errors.Is(err, syscall.ECONNREFUSED):
		return S3ReasonRefused
	case errors.As(err, &certErr), errors.As(err, &unknownCA), errors.As(err, &hostErr),
		errors.As(err, &invalidCert), errors.As(err, &recordErr):
		return S3ReasonTLS
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return S3ReasonTimeout
	}
	return ""
}

// innerError is err's text without the url.Error wrapper, which repeats the
// method and the URL.
func innerError(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) && ue.Err != nil {
		return ue.Err.Error()
	}
	return err.Error()
}
