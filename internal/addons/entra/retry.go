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

// RetryAfter is the wait before trying a Graph or token request again,
// after its try-th answer (1 for the first) of HTTP status status with
// the Retry-After header header; retry is false when it must not be tried
// again. Only 429 and 500, 502, 503, 504 are tried again (a network error
// counts as a 503), MaxTries times at most. Retry-After in seconds or as
// an HTTP date wins when it is in the future; otherwise the wait doubles
// from 1 second. Pure.
func RetryAfter(status int, header string, try int, now time.Time) (wait time.Duration, retry bool) {
	switch status {
	case http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusBadGateway,
		http.StatusServiceUnavailable, http.StatusGatewayTimeout:
	default:
		return 0, false
	}
	if try >= MaxTries {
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
	return min(wait, maxRetryWait), true
}
