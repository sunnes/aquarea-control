package api

import "net/http"

// handleTaskReport builds a task report, logs it as a History event and
// returns it.
func (s *Server) handleTaskReport(w http.ResponseWriter, r *http.Request) {
	if s.reporter == nil {
		writeError(w, http.StatusServiceUnavailable, "task report unavailable")
		return
	}
	rep, err := s.reporter.TaskReport(r.Context())
	if err != nil {
		s.log.Printf("api: task report: %v", err)
		writeError(w, http.StatusInternalServerError, "could not build the task report")
		return
	}
	writeJSON(w, http.StatusOK, rep)
}
