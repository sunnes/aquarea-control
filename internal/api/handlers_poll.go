package api

import (
	"context"
	"fmt"
	"net/http"
	"time"
)

// The refresh interval: how often the heat pump is read through the proxy.
// At most 300 s, since readings older than 5 minutes count as not fresh.
const (
	minPollSeconds = 1
	maxPollSeconds = 300
)

type pollSettingsJSON struct {
	IntervalSeconds int `json:"intervalSeconds"`
}

func (s *Server) pollInterval(ctx context.Context) (time.Duration, error) {
	d, ok, err := s.cfgStore.PollInterval(ctx)
	if err != nil {
		return 0, err
	}
	if !ok {
		d = s.pollDefault
		if d <= 0 {
			d = time.Minute
		}
	}
	return d, nil
}

func (s *Server) handleGetPollSettings(w http.ResponseWriter, r *http.Request) {
	if s.configUnavailable(w) {
		return
	}
	d, err := s.pollInterval(r.Context())
	if err != nil {
		s.log.Printf("api: poll settings: %v", err)
		writeError(w, http.StatusInternalServerError, "refresh settings unavailable")
		return
	}
	writeJSON(w, http.StatusOK, pollSettingsJSON{int(d / time.Second)})
}

func (s *Server) handlePutPollSettings(w http.ResponseWriter, r *http.Request) {
	if s.configUnavailable(w) {
		return
	}
	var in struct {
		IntervalSeconds *int `json:"intervalSeconds"`
	}
	if err := readJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if in.IntervalSeconds == nil || *in.IntervalSeconds < minPollSeconds || *in.IntervalSeconds > maxPollSeconds {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("intervalSeconds must be between %d and %d", minPollSeconds, maxPollSeconds))
		return
	}
	old, err := s.pollInterval(r.Context())
	if err != nil {
		s.log.Printf("api: poll settings: %v", err)
		writeError(w, http.StatusInternalServerError, "refresh settings unavailable")
		return
	}
	d := time.Duration(*in.IntervalSeconds) * time.Second
	if err := s.cfgStore.SavePollInterval(r.Context(), d); err != nil {
		s.log.Printf("api: save poll settings: %v", err)
		writeError(w, http.StatusInternalServerError, "could not save the refresh interval")
		return
	}
	if s.poller != nil {
		s.poller.SetInterval(d)
	}
	after, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), reloadTimeout)
	defer cancel()
	if err := s.cfgStore.LogEvent(after, "poll_interval_changed", "refresh interval changed",
		map[string]any{"old": int(old / time.Second), "new": int(d / time.Second)}); err != nil {
		s.log.Printf("api: log poll_interval_changed: %v", err)
	}
	writeJSON(w, http.StatusOK, pollSettingsJSON{int(d / time.Second)})
}
