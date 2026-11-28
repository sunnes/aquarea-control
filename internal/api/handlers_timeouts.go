package api

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"aquarea-control/internal/device"
)

// reloadTimeout bounds the work done after the timeouts are saved.
const reloadTimeout = 5 * time.Second

type timeoutsJSON struct {
	EngineMinutes int `json:"engineMinutes"`
	ManualMinutes int `json:"manualMinutes"`
	ConfigMinutes int `json:"configMinutes"`
}

const maxTimeoutMinutes = 30 * 24 * 60

func toTimeoutsJSON(t device.Timeouts) timeoutsJSON {
	return timeoutsJSON{int(t.Engine / time.Minute), int(t.Manual / time.Minute), int(t.Config / time.Minute)}
}

func (s *Server) handleGetTimeouts(w http.ResponseWriter, r *http.Request) {
	if s.configUnavailable(w) {
		return
	}
	t, err := s.cfgStore.Timeouts(r.Context())
	if err != nil {
		s.log.Printf("api: timeouts: %v", err)
		writeError(w, http.StatusInternalServerError, "timeouts unavailable")
		return
	}
	writeJSON(w, http.StatusOK, toTimeoutsJSON(t))
}

func (s *Server) handlePutTimeouts(w http.ResponseWriter, r *http.Request) {
	if s.configUnavailable(w) {
		return
	}
	var in timeoutsJSON
	if err := readJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	for _, f := range []struct {
		name string
		v    int
	}{{"engineMinutes", in.EngineMinutes}, {"manualMinutes", in.ManualMinutes}, {"configMinutes", in.ConfigMinutes}} {
		if f.v < 1 || f.v > maxTimeoutMinutes {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("%s must be between 1 and %d", f.name, maxTimeoutMinutes))
			return
		}
	}
	old, err := s.cfgStore.Timeouts(r.Context())
	if err != nil {
		s.log.Printf("api: timeouts: %v", err)
		writeError(w, http.StatusInternalServerError, "timeouts unavailable")
		return
	}
	nt := device.Timeouts{
		Engine: time.Duration(in.EngineMinutes) * time.Minute,
		Manual: time.Duration(in.ManualMinutes) * time.Minute,
		Config: time.Duration(in.ConfigMinutes) * time.Minute,
	}
	if err := s.cfgStore.SaveTimeouts(r.Context(), nt); err != nil {
		s.log.Printf("api: save timeouts: %v", err)
		writeError(w, http.StatusInternalServerError, "could not save timeouts")
		return
	}
	// The new lifetimes are saved: log and reload even if the client has gone,
	// or the database and the queue's in-memory copy would disagree.
	after, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), reloadTimeout)
	defer cancel()
	if err := s.cfgStore.LogEvent(after, "timeouts_changed", "command timeouts changed",
		map[string]any{"old": toTimeoutsJSON(old), "new": toTimeoutsJSON(nt)}); err != nil {
		s.log.Printf("api: log timeouts_changed: %v", err)
	}
	if s.ttlRL != nil {
		s.ttlRL.Reload(after)
	}
	writeJSON(w, http.StatusOK, toTimeoutsJSON(nt))
}

func (s *Server) configUnavailable(w http.ResponseWriter) bool {
	if s.cfgStore == nil {
		writeError(w, http.StatusServiceUnavailable, "settings unavailable")
		return true
	}
	return false
}
