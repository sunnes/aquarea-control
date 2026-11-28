package api

import (
	"context"
	"net/http"
	"time"

	"aquarea-control/internal/automation"
)

type taskSettingsJSON struct {
	// ProtectionMinutes: the heat pump state is changed at most once per it.
	ProtectionMinutes int `json:"protectionMinutes"`
}

func (s *Server) handleGetTaskSettings(w http.ResponseWriter, r *http.Request) {
	if s.configUnavailable(w) {
		return
	}
	d, err := s.cfgStore.Protection(r.Context())
	if err != nil {
		s.log.Printf("api: task settings: %v", err)
		writeError(w, http.StatusInternalServerError, "task settings unavailable")
		return
	}
	writeJSON(w, http.StatusOK, taskSettingsJSON{int(d / time.Minute)})
}

func (s *Server) handlePutTaskSettings(w http.ResponseWriter, r *http.Request) {
	if s.configUnavailable(w) {
		return
	}
	var in struct {
		ProtectionMinutes *int `json:"protectionMinutes"`
	}
	if err := readJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	maxMin := int(automation.MaxProtection / time.Minute)
	if in.ProtectionMinutes == nil || *in.ProtectionMinutes < 0 || *in.ProtectionMinutes > maxMin {
		writeError(w, http.StatusBadRequest, "protectionMinutes must be between 0 and 1440")
		return
	}
	old, err := s.cfgStore.Protection(r.Context())
	if err != nil {
		s.log.Printf("api: task settings: %v", err)
		writeError(w, http.StatusInternalServerError, "task settings unavailable")
		return
	}
	d := time.Duration(*in.ProtectionMinutes) * time.Minute
	if err := s.cfgStore.SaveProtection(r.Context(), d); err != nil {
		s.log.Printf("api: save task settings: %v", err)
		writeError(w, http.StatusInternalServerError, "could not save task settings")
		return
	}
	after, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), reloadTimeout)
	defer cancel()
	if err := s.cfgStore.LogEvent(after, "task_settings_changed", "task settings changed",
		map[string]any{"old": taskSettingsJSON{int(old / time.Minute)}, "new": taskSettingsJSON{int(d / time.Minute)}}); err != nil {
		s.log.Printf("api: log task_settings_changed: %v", err)
	}
	writeJSON(w, http.StatusOK, taskSettingsJSON{int(d / time.Minute)})
}
