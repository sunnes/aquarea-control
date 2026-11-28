package api

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"time"

	"aquarea-control/internal/automation"
)

// MaintenanceHours are the periods the owner can pause the tasks for.
var MaintenanceHours = []int{1, 2, 3, 6, 12, 24}

type maintenanceJSON struct {
	Active bool `json:"active"`
	// Until is when a timed pause ends; null when off or indefinite.
	Until *time.Time `json:"until"`
	// Indefinite: on until the owner ends it.
	Indefinite bool `json:"indefinite"`
}

func (s *Server) maintenanceView(m automation.Maintenance) maintenanceJSON {
	if !m.Active(s.now()) {
		return maintenanceJSON{}
	}
	if m.Indefinite {
		return maintenanceJSON{Active: true, Indefinite: true}
	}
	u := m.Until.UTC()
	return maintenanceJSON{Active: true, Until: &u}
}

func (s *Server) handleGetMaintenance(w http.ResponseWriter, r *http.Request) {
	if s.configUnavailable(w) {
		return
	}
	m, err := s.cfgStore.Maintenance(r.Context())
	if err != nil {
		s.log.Printf("api: maintenance: %v", err)
		writeError(w, http.StatusInternalServerError, "maintenance mode unavailable")
		return
	}
	writeJSON(w, http.StatusOK, s.maintenanceView(m))
}

// handlePutMaintenance starts (or changes) maintenance mode: every task is
// paused for the given hours from now, or with {"indefinite":true} until the
// owner ends it.
func (s *Server) handlePutMaintenance(w http.ResponseWriter, r *http.Request) {
	if s.configUnavailable(w) {
		return
	}
	var in struct {
		Hours      *int `json:"hours"`
		Indefinite bool `json:"indefinite"`
	}
	if err := readJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	var m automation.Maintenance
	var msg string
	var data map[string]any
	switch {
	case in.Indefinite && in.Hours == nil:
		m = automation.Maintenance{Indefinite: true}
		msg, data = "maintenance mode with no end: tasks paused until ended", map[string]any{"indefinite": true}
	case !in.Indefinite && in.Hours != nil && slices.Contains(MaintenanceHours, *in.Hours):
		m = automation.Maintenance{Until: s.now().Add(time.Duration(*in.Hours) * time.Hour)}
		msg = fmt.Sprintf("maintenance mode for %d h: tasks paused", *in.Hours)
		data = map[string]any{"hours": *in.Hours, "until": m.Until.UTC()}
	default:
		writeError(w, http.StatusBadRequest, `send "hours" (1, 2, 3, 6, 12 or 24) or "indefinite": true`)
		return
	}
	if err := s.cfgStore.SaveMaintenance(r.Context(), m); err != nil {
		s.log.Printf("api: save maintenance: %v", err)
		writeError(w, http.StatusInternalServerError, "could not start maintenance mode")
		return
	}
	s.maintenanceChanged(r.Context(), "maintenance_started", msg, data)
	writeJSON(w, http.StatusOK, s.maintenanceView(m))
}

// handleDeleteMaintenance ends maintenance mode now.
func (s *Server) handleDeleteMaintenance(w http.ResponseWriter, r *http.Request) {
	if s.configUnavailable(w) {
		return
	}
	m, err := s.cfgStore.Maintenance(r.Context())
	if err != nil {
		s.log.Printf("api: maintenance: %v", err)
		writeError(w, http.StatusInternalServerError, "maintenance mode unavailable")
		return
	}
	if !m.Active(s.now()) {
		writeJSON(w, http.StatusOK, maintenanceJSON{})
		return
	}
	if err := s.cfgStore.SaveMaintenance(r.Context(), automation.Maintenance{}); err != nil {
		s.log.Printf("api: save maintenance: %v", err)
		writeError(w, http.StatusInternalServerError, "could not end maintenance mode")
		return
	}
	s.maintenanceChanged(r.Context(), "maintenance_ended", "maintenance mode ended by the owner; tasks run again",
		map[string]any{"reason": "owner"})
	writeJSON(w, http.StatusOK, maintenanceJSON{})
}

func (s *Server) maintenanceChanged(ctx context.Context, kind, msg string, data map[string]any) {
	after, cancel := context.WithTimeout(context.WithoutCancel(ctx), reloadTimeout)
	defer cancel()
	if err := s.cfgStore.LogEvent(after, kind, msg, data); err != nil {
		s.log.Printf("api: log %s: %v", kind, err)
	}
	if s.taskRL != nil {
		s.taskRL.Reload() // the runner drops a running task right away
	}
}
