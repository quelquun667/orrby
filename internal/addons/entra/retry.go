package entra

import (
	"net/http"
	"strconv"
	"strings"
	"time"
)

// MaxTries is how many times one Graph or token request is sent at most.
const MaxTries = 6

// maxRetryWait caps one wait, whatever Retry-After says.
const maxRetryWait = 300 * time.Second

// What an administrator who clicked a button waits for (Test, the search of
// groups): two tries, so a network error costs one second, and an answer
// that asks for more than interactiveMaxWait (a 429 with a long
// Retry-After) is given at once, as entra_throttled.
const (
	interactiveTries   = 2
	interactiveMaxWait = 5 * time.Second
)

// retryPolicy is how often, and how long, one request is tried again.
type retryPolicy struct {
	tries   int           // the most sends of one request
	maxWait time.Duration // the longest wait accepted before a new send
}

var (
	// syncRetry is what a sync in the background does: MaxTries sends, waits up to maxRetryWait.
	syncRetry = retryPolicy{tries: MaxTries, maxWait: maxRetryWait}
	// interactiveRetry is what Test and the search of groups do.
	interactiveRetry = retryPolicy{tries: interactiveTries, maxWait: interactiveMaxWait}
)

// RetryAfter is the wait before trying a Graph or token request again,
// after its try-th answer (1 for the first) of HTTP status status with
// the Retry-After header header; retry is false when it must not be tried
// again. Only 429 and 500, 502, 503, 504 are tried again (a network error
// counts as a 503), MaxTries times at most. Retry-After in seconds or as
// an HTTP date wins when it is in the future; otherwise the wait doubles
// from 1 second. Pure. It is the policy of the syncs; see retryAfterWith.
func RetryAfter(status int, header string, try int, now time.Time) (wait time.Duration, retry bool) {
	return retryAfterWith(syncRetry, status, header, try, now)
}

// retryAfterWith is RetryAfter for a policy: at most p.tries sends, and no
// new send when the wait it needs is over p.maxWait (the answer is given at
// once instead). Pure.
func retryAfterWith(p retryPolicy, status int, header string, try int, now time.Time) (wait time.Duration, retry bool) {
	switch status {
	case http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusBadGateway,
		http.StatusServiceUnavailable, http.StatusGatewayTimeout:
	default:
		return 0, false
	}
	if try >= p.tries {
		return 0, false
	}
	if try < 1 {
		try = 1
	}
	wait = time.Duration(1<<(try-1)) * time.Second
	header = strings.TrimSpace(header)
	if n, err := strconv.Atoi(header); err == nil {
		if n > 0 {
			wait = time.Duration(min(n, int(maxRetryWait/time.Second))) * time.Second
		}
	} else if t, err := http.ParseTime(header); err == nil && t.After(now) {
		wait = t.Sub(now)
	}
	wait = min(wait, maxRetryWait)
	if wait > p.maxWait {
		return 0, false
	}
	return wait, true
}
