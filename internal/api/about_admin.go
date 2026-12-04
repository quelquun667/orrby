package api

// What Administration > About shows (AdminAbout in web/src/lib/api/types.ts):
// GET /admin/about, read from the running process, not from a file.

import "net/http"

type adminAboutJSON struct {
	Version       string `json:"version"`
	DataDir       string `json:"dataDir"`
	SchemaVersion int64  `json:"schemaVersion"`
	// Updates is the check for a new version (updates.go).
	Updates adminUpdatesJSON `json:"updates"`
}

// adminAbout answers the version this process was built as, the data folder
// as the process sees it and the schema version db.Migrate returned.
func (s *Server) adminAbout(w http.ResponseWriter, r *http.Request) {
	updates, err := s.adminUpdates(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, adminAboutJSON{
		Version:       s.version,
		DataDir:       s.dataDir,
		SchemaVersion: s.schemaVersion,
		Updates:       updates,
	})
}
