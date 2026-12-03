package api

// What Administration > About shows (AdminAbout in web/src/lib/api/types.ts):
// GET /admin/about, read from the running process, not from a file.

import "net/http"

type adminAboutJSON struct {
	Version       string `json:"version"`
	DataDir       string `json:"dataDir"`
	SchemaVersion int64  `json:"schemaVersion"`
}

// adminAbout answers the version this process was built as, the data folder
// as the process sees it and the schema version db.Migrate returned.
func (s *Server) adminAbout(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, adminAboutJSON{
		Version:       s.version,
		DataDir:       s.dataDir,
		SchemaVersion: s.schemaVersion,
	})
}
