package api

import (
	"database/sql"
	"errors"
	"net/http"
)

// userSharesJSON is UserSharesSummary: what an account shares, for the
// warning before it is deleted.
type userSharesJSON struct {
	Objects int64 `json:"objects"`
	People  int64 `json:"people"`
}

// userShares: GET /admin/users/{id}/shares (UserSharesSummary): how many
// calendars and lists of reminders the account shares, and how many
// distinct enabled accounts they reach, the account itself left out. The
// Users page reads it when it asks to delete the account, to say that the
// shared objects go for those people too. 404 not_found for an unknown
// account, as PATCH /admin/users/{id}; under /admin, so for
// administrators only and refused to a token.
func (s *Server) userShares(w http.ResponseWriter, r *http.Request) {
	uid, ok := userID(r)
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "No such user.")
		return
	}
	ctx := r.Context()
	_, err := s.q.GetUserByID(ctx, uid)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "not_found", "No such user.")
		return
	} else if err != nil {
		s.internalError(w, r, err)
		return
	}
	row, err := s.q.CountSharesOfOwner(ctx, uid)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, userSharesJSON{Objects: row.Objects, People: row.People})
}
