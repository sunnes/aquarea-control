package api

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"aquarea-control/internal/device"
	"aquarea-control/internal/store"
)

type stateJSON struct {
	At             time.Time `json:"at"`
	Power          bool      `json:"power"`
	Mode           string    `json:"mode"`
	TankTemp       float64   `json:"tankTemp"`
	TankSet        *int      `json:"tankSet"`
	Valid          bool      `json:"valid"`
	TankAgeSeconds int       `json:"tankAgeSeconds"`
	ErrorCode      *int      `json:"errorCode"`     // register 20; null when not reported
	LastErrorCode  *int      `json:"lastErrorCode"` // register 24; null when not reported
	OutdoorTemp    *int      `json:"outdoorTemp"`
	FlowTemp       *int      `json:"flowTemp"`
	ReturnTemp     *int      `json:"returnTemp"`
	CompressorHz   *int      `json:"compressorHz"`
	Defrost        *bool     `json:"defrost"`
	HeatPowerW     *int      `json:"heatPowerW"`
	CoolPowerW     *int      `json:"coolPowerW"`
	TankPowerW     *int      `json:"tankPowerW"`
	ErrorText      string    `json:"errorText,omitempty"`     // register 20 named from the manual's table
	LastErrorText  string    `json:"lastErrorText,omitempty"` // register 24 likewise
	ErrorCheck     string    `json:"errorCheck,omitempty"`    // where to look for the current error (manual)
	Quiet          *bool     `json:"quiet"`                   // null when the firmware does not report it
	Heater         *bool     `json:"heater"`                  // null when the firmware does not report it
}

func toStateJSON(s device.State) stateJSON {
	j := stateJSON{At: s.At.UTC(), Power: s.Power, Mode: s.Mode, TankTemp: s.TankTemp, TankSet: s.TankSet,
		Valid: s.Valid, TankAgeSeconds: s.TankAgeSeconds, ErrorCode: s.ErrorCode, LastErrorCode: s.LastErrorCode,
		OutdoorTemp: s.OutdoorTemp, FlowTemp: s.FlowTemp, ReturnTemp: s.ReturnTemp, CompressorHz: s.CompressorHz,
		Defrost: s.Defrost, HeatPowerW: s.HeatPowerW, CoolPowerW: s.CoolPowerW, TankPowerW: s.TankPowerW,
		Quiet: s.Quiet, Heater: s.Heater}
	if s.ErrorCode != nil && *s.ErrorCode != 0 {
		j.ErrorText = device.DescribeError(*s.ErrorCode)
		if e, ok := device.ErrorByRaw(*s.ErrorCode); ok {
			j.ErrorCheck = e.Check
		}
	}
	if s.LastErrorCode != nil && *s.LastErrorCode != 0 {
		j.LastErrorText = device.DescribeError(*s.LastErrorCode)
	}
	return j
}

type alertJSON struct {
	Key     string    `json:"key"`
	Message string    `json:"message"`
	Since   time.Time `json:"since"`
}

type eventJSON struct {
	ID      int64          `json:"id"`
	At      time.Time      `json:"at"`
	Kind    string         `json:"kind"`
	Message string         `json:"message"`
	Data    map[string]any `json:"data,omitempty"`
}

type commandJSON struct {
	ID        int64     `json:"id"`
	Class     string    `json:"class"`
	Kind      string    `json:"kind"`
	Key       string    `json:"key,omitempty"`
	Value     string    `json:"value"`
	Status    string    `json:"status"`
	Result    string    `json:"result"`
	CreatedAt time.Time `json:"createdAt"`
	ExpiresAt time.Time `json:"expiresAt"`
	Source    string    `json:"source,omitempty"` // "task:<id>" for a task's command; empty for the owner's
}

func toCommandJSON(c device.Command) commandJSON {
	return commandJSON{ID: c.ID, Class: c.Class.String(), Kind: c.Kind, Key: c.Key, Value: c.Value,
		Status: string(c.Status), Result: c.Result, CreatedAt: c.CreatedAt.UTC(), ExpiresAt: c.ExpiresAt.UTC(), Source: c.Source}
}

// handleState: the poller's latest observation plus active alerts. Before the
// first poll after a restart, the last stored state is shown (never fresh).
func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	o := s.obs.Latest()
	resp := struct {
		State       *stateJSON  `json:"state"`
		Fresh       bool        `json:"fresh"`
		Unreachable bool        `json:"unreachable"`
		TankSet     *int        `json:"tankSet"`
		Alerts      []alertJSON `json:"alerts"`
		AlertsError bool        `json:"alertsUnavailable,omitempty"`
		// Maintenance: whether tasks are paused, and until when.
		Maintenance maintenanceJSON `json:"maintenance"`
	}{Fresh: o.Fresh, Unreachable: o.Unreachable, TankSet: o.TankSet, Alerts: []alertJSON{}}
	st := o.State
	if st == nil {
		if last, err := s.st.LatestState(r.Context()); err != nil {
			s.log.Printf("api: latest state: %v", err)
		} else {
			st = last
		}
	}
	if st != nil {
		j := toStateJSON(*st)
		resp.State = &j
	}
	if as, err := s.st.Alerts(r.Context()); err != nil {
		s.log.Printf("api: alerts: %v", err)
		resp.AlertsError = true
	} else {
		for _, a := range as {
			resp.Alerts = append(resp.Alerts, alertJSON{Key: a.Key, Message: a.Message, Since: a.Since.UTC()})
		}
	}
	if s.cfgStore != nil {
		if m, err := s.cfgStore.Maintenance(r.Context()); err != nil {
			s.log.Printf("api: maintenance: %v", err)
		} else {
			resp.Maintenance = s.maintenanceView(m)
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleClearAlerts acknowledges every alert: they leave the dashboard and an
// "alerts_cleared" event goes to History. The engine raises an alert again if
// its cause is still there.
func (s *Server) handleClearAlerts(w http.ResponseWriter, r *http.Request) {
	var body struct{}
	if err := readJSON(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "body must be {}")
		return
	}
	n, err := s.st.ClearAlerts(r.Context())
	if err != nil {
		s.log.Printf("api: clear alerts: %v", err)
		writeError(w, http.StatusInternalServerError, "could not clear the alerts")
		return
	}
	if n > 0 && s.cfgStore != nil {
		if err := s.cfgStore.LogEvent(r.Context(), "alerts_cleared", fmt.Sprintf("%d alert(s) cleared by the owner", n), map[string]any{"count": n}); err != nil {
			s.log.Printf("api: log alerts_cleared: %v", err)
		}
	}
	writeJSON(w, http.StatusOK, map[string]int64{"cleared": n})
}

// intParam parses a query parameter: missing, junk or negative gives def,
// otherwise the value is clamped to [lo, hi].
func intParam(r *http.Request, name string, def, lo, hi int) int {
	v, err := strconv.Atoi(r.URL.Query().Get(name))
	if err != nil || v < 0 {
		return def
	}
	return min(max(v, lo), hi)
}

func (s *Server) handleHistory(w http.ResponseWriter, r *http.Request) {
	hours := intParam(r, "hours", 24, 1, 168)
	states, err := s.st.StateHistory(r.Context(), s.now().Add(-time.Duration(hours)*time.Hour))
	if err != nil {
		s.log.Printf("api: history: %v", err)
		writeError(w, http.StatusInternalServerError, "history unavailable")
		return
	}
	out := make([]stateJSON, 0, len(states))
	for _, st := range states {
		out = append(out, toStateJSON(st))
	}
	writeJSON(w, http.StatusOK, map[string]any{"hours": hours, "states": out})
}

// rangeLimit caps one list of a History period; the UI asks for a narrower
// range when it is reached.
const rangeLimit = 2000

// timeRange reads the optional from/to query parameters. ok is false when
// neither is given; err when they are not both valid RFC 3339 times with
// from before to.
func timeRange(r *http.Request) (from, to time.Time, ok bool, err error) {
	q := r.URL.Query()
	fs, ts := q.Get("from"), q.Get("to")
	if fs == "" && ts == "" {
		return time.Time{}, time.Time{}, false, nil
	}
	bad := errors.New("from and to must be RFC 3339 times with from before to")
	if from, err = time.Parse(time.RFC3339, fs); err != nil {
		return time.Time{}, time.Time{}, true, bad
	}
	if to, err = time.Parse(time.RFC3339, ts); err != nil {
		return time.Time{}, time.Time{}, true, bad
	}
	if !from.Before(to) {
		return time.Time{}, time.Time{}, true, bad
	}
	return from, to, true, nil
}

// handleEvents: the latest events (limit), or with from/to every event in
// that period up to rangeLimit, with truncated set when there were more.
func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	from, to, ranged, err := timeRange(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var evs []store.Event
	if ranged {
		evs, err = s.st.EventsBetween(r.Context(), from, to, rangeLimit+1)
	} else {
		evs, err = s.st.Events(r.Context(), intParam(r, "limit", 100, 1, 1000))
	}
	if err != nil {
		s.log.Printf("api: events: %v", err)
		writeError(w, http.StatusInternalServerError, "events unavailable")
		return
	}
	truncated := ranged && len(evs) > rangeLimit
	if truncated {
		evs = evs[:rangeLimit]
	}
	out := make([]eventJSON, 0, len(evs))
	for _, e := range evs {
		out = append(out, toEventJSON(e))
	}
	resp := map[string]any{"events": out}
	if ranged {
		resp["truncated"] = truncated
	}
	writeJSON(w, http.StatusOK, resp)
}

func toEventJSON(e store.Event) eventJSON {
	return eventJSON{ID: e.ID, At: e.At.UTC(), Kind: e.Kind, Message: e.Message, Data: e.Data}
}

// handleCommands: the latest commands (limit), or with from/to every command
// created in that period up to rangeLimit, with truncated set when there were more.
func (s *Server) handleCommands(w http.ResponseWriter, r *http.Request) {
	from, to, ranged, err := timeRange(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var cmds []device.Command
	if ranged {
		cmds, err = s.st.CommandsBetween(r.Context(), from, to, rangeLimit+1)
	} else {
		cmds, err = s.st.Commands(r.Context(), intParam(r, "limit", 100, 1, 1000))
	}
	if err != nil {
		s.log.Printf("api: commands: %v", err)
		writeError(w, http.StatusInternalServerError, "commands unavailable")
		return
	}
	truncated := ranged && len(cmds) > rangeLimit
	if truncated {
		cmds = cmds[:rangeLimit]
	}
	out := make([]commandJSON, 0, len(cmds))
	for _, c := range cmds {
		out = append(out, toCommandJSON(c))
	}
	resp := map[string]any{"commands": out}
	if ranged {
		resp["truncated"] = truncated
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleCommand reports one command so the UI can follow it until it settles,
// however many newer commands exist.
func (s *Server) handleCommand(w http.ResponseWriter, r *http.Request) {
	raw := r.PathValue("id")
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id < 1 || strconv.FormatInt(id, 10) != raw {
		writeError(w, http.StatusBadRequest, "command id must be a positive integer")
		return
	}
	c, err := s.st.Command(r.Context(), id)
	if err != nil {
		s.log.Printf("api: command %d: %v", id, err)
		writeError(w, http.StatusInternalServerError, "command unavailable")
		return
	}
	if c == nil {
		writeError(w, http.StatusNotFound, "no such command")
		return
	}
	writeJSON(w, http.StatusOK, toCommandJSON(*c))
}

// handleErrors lists the service manual's error codes (raw 0: not recognisable yet).
func (s *Server) handleErrors(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"errors": device.ErrorCodes})
}
