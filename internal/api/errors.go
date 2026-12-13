package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/checkup"
)

type errorBody struct {
	Error errorDetail `json:"error"`
}

type errorDetail struct {
	Code    string            `json:"code"`
	Message string            `json:"message"`
	Fields  map[string]string `json:"fields,omitempty"`
	// Findings come with storage_test_failed (POST /setup with S3).
	Findings []checkup.Finding `json:"findings,omitempty"`
	// AttemptsLeft comes with invalid_code at the code step of a sign-in:
	// the wrong codes its token still takes.
	AttemptsLeft *int `json:"attemptsLeft,omitempty"`
	// Confirm says how to confirm, with 403 confirm_required (#329).
	Confirm *confirmHow `json:"confirm,omitempty"`
	// Reason comes with restore_s3_unreachable: a storage.S3Reason word,
	// never the service's own message.
	Reason string `json:"reason,omitempty"`
	// Conflict names the item that holds the name, with a move's 422
	// validation name: taken (#96, files_move_conflict.go).
	Conflict *conflictJSON `json:"conflict,omitempty"`
	// Conflicts names every source of a copy whose name is taken in the
	// target, with its 422 validation name: taken (#98, files_copy.go).
	Conflicts []copyConflictJSON `json:"conflicts,omitempty"`
	// Limit is the most a request may ask, with copy_too_large.
	Limit int `json:"limit,omitempty"`
	// Details is the common path of an error with details (apiError.details):
	// details.refusal and details.name with move_refused.
	Details any `json:"details,omitempty"`
}

// maxBodyBytes caps JSON request bodies.
const maxBodyBytes = 64 << 10

// writeError sends an API error in the single format every route uses:
// {"error": {"code": "...", "message": "..."}}.
func writeError(w http.ResponseWriter, status int, code, message string) {
	writeErrorBody(w, status, errorDetail{Code: code, Message: message})
}

// writeValidation sends 422 with the field errors: each key is the field's
// dotted path in the request body, each value a field code (auth.Field*).
func writeValidation(w http.ResponseWriter, message string, fields map[string]string) {
	writeErrorBody(w, http.StatusUnprocessableEntity, errorDetail{Code: "validation", Message: message, Fields: fields})
}

// writeRateLimited sends 429 with Retry-After in whole seconds.
func writeRateLimited(w http.ResponseWriter, wait time.Duration) {
	w.Header().Set("Retry-After", strconv.Itoa(auth.RetryAfterSeconds(wait)))
	writeError(w, http.StatusTooManyRequests, "rate_limited", "Too many attempts. Try again later.")
}

// writeBusy sends 503 busy with Retry-After: 5, when too many password
// hashes run at once (auth.ErrBusy).
func writeBusy(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "5")
	writeError(w, http.StatusServiceUnavailable, "busy", "The server is busy. Try again in a few seconds.")
}

func writeErrorBody(w http.ResponseWriter, status int, detail errorDetail) {
	jsonHeaders(w)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(errorBody{Error: detail})
}

// writeJSON sends v as a JSON response.
func writeJSON(w http.ResponseWriter, status int, v any) {
	jsonHeaders(w)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// jsonHeaders marks a JSON answer: never stored by a cache (#329), the
// browser's disk cache of a shared computer included, as an answer may
// hold a link's secret address or an account's data. A route that set its
// own policy before keeps it (GET /auth/sso: private, max-age=60).
func jsonHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Type", "application/json")
	if h.Get("Cache-Control") == "" {
		h.Set("Cache-Control", "no-store")
	}
}

// decodeJSON reads a JSON body of at most maxBodyBytes into v. Unknown fields
// are refused, so a misspelt field is not silently ignored. On failure it
// answers 400 and returns false.
func decodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	err := dec.Decode(v)
	if err == nil && dec.More() {
		err = errors.New("trailing data")
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "The request body is not valid JSON for this endpoint.")
		return false
	}
	return true
}
