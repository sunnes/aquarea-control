package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"aquarea-control/internal/automation"
	"aquarea-control/internal/store"
)

// TaskStore is the persistence the task endpoints need (store.PG).
type TaskStore interface {
	AutoTasks(ctx context.Context) ([]store.StoredTask, error)
	AutoTask(ctx context.Context, id int64) (*store.StoredTask, error)
	CreateAutoTask(ctx context.Context, t store.StoredTask) (int64, error)
	UpdateAutoTask(ctx context.Context, t store.StoredTask) error
	DeleteAutoTask(ctx context.Context, id int64) error
	SetTaskOrder(ctx context.Context, ids []int64) error
}

const (
	maxTaskName   = 60
	minRunMinutes = 10
	maxRunMinutes = 24 * 60
)

type taskStateJSON struct {
	ActiveSince *time.Time                      `json:"activeSince"`
	Pending     map[string]automation.StopValue `json:"pending"`
}

type taskJSON struct {
	ID         int64           `json:"id"`
	Name       string          `json:"name"`
	Enabled    bool            `json:"enabled"`
	Position   int             `json:"position"`
	When       json.RawMessage `json:"when"`
	Do         json.RawMessage `json:"do"`
	Stop       json.RawMessage `json:"stop"`
	RunMinutes int             `json:"runMinutes"`
	StopDo     json.RawMessage `json:"stopDo"`
	State      taskStateJSON   `json:"state"`
}

func toTaskJSON(t store.StoredTask) taskJSON {
	j := taskJSON{ID: t.ID, Name: t.Name, Enabled: t.Enabled, Position: t.Position, When: t.When, Do: t.Do,
		Stop: t.Stop, RunMinutes: t.RunMinutes, StopDo: t.StopDo,
		State: taskStateJSON{ActiveSince: t.State.ActiveSince, Pending: t.State.Pending}}
	if j.Stop == nil {
		j.Stop = json.RawMessage("null")
	}
	if len(j.StopDo) == 0 {
		j.StopDo = json.RawMessage("[]")
	}
	if j.State.ActiveSince != nil {
		u := j.State.ActiveSince.UTC()
		j.State.ActiveSince = &u
	}
	return j
}

func (s *Server) tasksUnavailable(w http.ResponseWriter) bool {
	if s.tasks == nil {
		writeError(w, http.StatusServiceUnavailable, "tasks unavailable")
		return true
	}
	return false
}

func (s *Server) loadTasks(w http.ResponseWriter, r *http.Request) ([]store.StoredTask, bool) {
	ts, err := s.tasks.AutoTasks(r.Context())
	if err != nil {
		s.log.Printf("api: tasks: %v", err)
		writeError(w, http.StatusInternalServerError, "tasks unavailable")
		return nil, false
	}
	return ts, true
}

func (s *Server) handleGetTasks(w http.ResponseWriter, r *http.Request) {
	if s.tasksUnavailable(w) {
		return
	}
	ts, ok := s.loadTasks(w, r)
	if !ok {
		return
	}
	out := []taskJSON{}
	for _, t := range ts {
		out = append(out, toTaskJSON(t))
	}
	writeJSON(w, http.StatusOK, map[string]any{"timezone": s.loc.String(), "tasks": out})
}

// handleTasksStatus is the dashboard's view: every enabled task in list
// order, whether it is active (and since when), its pending stop values, and
// its definition for the details.
func (s *Server) handleTasksStatus(w http.ResponseWriter, r *http.Request) {
	if s.tasksUnavailable(w) {
		return
	}
	ts, ok := s.loadTasks(w, r)
	if !ok {
		return
	}
	type status struct {
		ID         int64             `json:"id"`
		Name       string            `json:"name"`
		Active     bool              `json:"active"`
		Since      *time.Time        `json:"since,omitempty"`
		Pending    map[string]string `json:"pending,omitempty"`
		When       json.RawMessage   `json:"when"`
		Do         json.RawMessage   `json:"do"`
		Stop       json.RawMessage   `json:"stop"`
		RunMinutes int               `json:"runMinutes"`
		StopDo     json.RawMessage   `json:"stopDo"`
	}
	out := []status{}
	for _, t := range ts {
		if !t.Enabled {
			continue
		}
		j := toTaskJSON(t)
		st := status{ID: t.ID, Name: t.Name, When: j.When, Do: j.Do, Stop: j.Stop, RunMinutes: j.RunMinutes, StopDo: j.StopDo}
		if t.State.ActiveSince != nil {
			u := t.State.ActiveSince.UTC()
			st.Active, st.Since = true, &u
		}
		if len(t.State.Pending) > 0 {
			st.Pending = map[string]string{}
			for p, v := range t.State.Pending {
				st.Pending[p] = v.Value
			}
		}
		out = append(out, st)
	}
	writeJSON(w, http.StatusOK, map[string]any{"timezone": s.loc.String(), "tasks": out})
}

type taskInput struct {
	Name       *string         `json:"name"`
	Enabled    *bool           `json:"enabled"`
	When       json.RawMessage `json:"when"`
	Do         json.RawMessage `json:"do"`
	Stop       json.RawMessage `json:"stop"`
	RunMinutes int             `json:"runMinutes"`
	StopDo     json.RawMessage `json:"stopDo"`
}

func isNull(raw json.RawMessage) bool { return len(raw) == 0 || string(raw) == "null" }

// parseTask validates the body; the error text is shown to the owner.
// prev is the stored task on an update: settings it already had are not
// re-checked against the heat pump's list.
func (s *Server) parseTask(ctx context.Context, in taskInput, prev *store.StoredTask) (store.StoredTask, error) {
	var t store.StoredTask
	if in.Name == nil || in.Enabled == nil || len(in.When) == 0 || len(in.Do) == 0 {
		return t, errors.New("name, enabled, when and do are required")
	}
	t.Name = strings.TrimSpace(*in.Name)
	if t.Name == "" || utf8.RuneCountInString(t.Name) > maxTaskName {
		return t, fmt.Errorf("name must be 1 to %d characters", maxTaskName)
	}
	t.Enabled = *in.Enabled
	when, err := automation.ParseTree(in.When)
	if err != nil {
		return t, fmt.Errorf("conditions: %w", err)
	}
	actions, err := automation.ParseActions(in.Do)
	if err != nil {
		return t, fmt.Errorf("actions: %w", err)
	}
	t.When, t.Do = in.When, in.Do
	if !isNull(in.Stop) {
		if _, err := automation.ParseUntil(in.Stop, when); err != nil {
			return t, fmt.Errorf("stop conditions: %w", err)
		}
		t.Stop = in.Stop
	}
	if in.RunMinutes != 0 && (in.RunMinutes < minRunMinutes || in.RunMinutes > maxRunMinutes) {
		return t, errors.New("the run time must be 0 (none) or 10 to 1440 minutes")
	}
	t.RunMinutes = in.RunMinutes
	var stopActions []automation.Action
	hasStopDo := !isNull(in.StopDo) && string(in.StopDo) != "[]"
	if hasStopDo {
		if stopActions, err = automation.ParseActions(in.StopDo); err != nil {
			return t, fmt.Errorf("stop actions: %w", err)
		}
		if automation.HasResetError(stopActions) {
			return t, errors.New("stop actions: reset error is an action, not a value to leave behind; put it in a trigger task")
		}
	}
	startStop := t.Stop != nil || t.RunMinutes > 0
	if !startStop && hasStopDo {
		return t, errors.New("a task without stop conditions or run time has no stop values")
	}
	t.StopDo = json.RawMessage(`[]`)
	if hasStopDo {
		t.StopDo = in.StopDo
	}
	var hadDo, hadStopDo json.RawMessage
	if prev != nil {
		hadDo, hadStopDo = prev.Do, prev.StopDo
	}
	if err := s.checkTaskSettings(ctx, actions, hadDo); err != nil {
		return t, err
	}
	if err := s.checkTaskSettings(ctx, stopActions, hadStopDo); err != nil {
		return t, err
	}
	return t, nil
}

// checkTaskSettings checks the setting actions against the heat pump's list;
// a setting the task already had (prev) is not re-checked.
func (s *Server) checkTaskSettings(ctx context.Context, actions []automation.Action, prev json.RawMessage) error {
	had := map[string]string{}
	if !isNull(prev) && string(prev) != "[]" {
		if old, err := automation.ParseActions(prev); err == nil {
			for _, a := range old {
				had[a.Param()] = a.Value()
			}
		}
	}
	var view *settingsView
	for _, a := range actions {
		key, ok := strings.CutPrefix(a.Param(), "setting:")
		if !ok || had[a.Param()] == a.Value() {
			continue
		}
		if view == nil {
			v, err := s.settings.get(ctx, s.now)
			if err != nil {
				return errSettingsUnavailable
			}
			view = &v
		}
		st, found := findSetting(view.list, key)
		if !found || forbiddenKeys[key] {
			return fmt.Errorf("unknown setting %q", key)
		}
		n, _ := strconv.Atoi(a.Value())
		if err := checkRange(st, n); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) readTask(w http.ResponseWriter, r *http.Request, prev *store.StoredTask) (store.StoredTask, bool) {
	var in taskInput
	if err := readJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return store.StoredTask{}, false
	}
	t, err := s.parseTask(r.Context(), in, prev)
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, errSettingsUnavailable) {
			code = http.StatusServiceUnavailable
		}
		writeError(w, code, err.Error())
		return t, false
	}
	return t, true
}

func (s *Server) reloadTasks() {
	if s.taskRL != nil {
		s.taskRL.Reload()
	}
}

func (s *Server) handleCreateTask(w http.ResponseWriter, r *http.Request) {
	if s.tasksUnavailable(w) {
		return
	}
	t, ok := s.readTask(w, r, nil)
	if !ok {
		return
	}
	id, err := s.tasks.CreateAutoTask(r.Context(), t)
	if err != nil {
		s.log.Printf("api: create task: %v", err)
		writeError(w, http.StatusInternalServerError, "could not save the task")
		return
	}
	s.reloadTasks()
	s.writeTask(w, r, id, http.StatusCreated)
}

func taskID(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id, err == nil && id > 0
}

func (s *Server) handleUpdateTask(w http.ResponseWriter, r *http.Request) {
	if s.tasksUnavailable(w) {
		return
	}
	id, ok := taskID(r)
	if !ok {
		writeError(w, http.StatusNotFound, "no such task")
		return
	}
	prev, err := s.tasks.AutoTask(r.Context(), id)
	if err != nil {
		s.log.Printf("api: task %d: %v", id, err)
		writeError(w, http.StatusInternalServerError, "tasks unavailable")
		return
	}
	if prev == nil {
		writeError(w, http.StatusNotFound, "no such task")
		return
	}
	t, ok := s.readTask(w, r, prev)
	if !ok {
		return
	}
	t.ID = id
	if err := s.tasks.UpdateAutoTask(r.Context(), t); errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "no such task")
		return
	} else if err != nil {
		s.log.Printf("api: update task %d: %v", id, err)
		writeError(w, http.StatusInternalServerError, "could not save the task")
		return
	}
	s.reloadTasks()
	s.writeTask(w, r, id, http.StatusOK)
}

// writeTask answers with the task as stored (position and engine state).
func (s *Server) writeTask(w http.ResponseWriter, r *http.Request, id int64, code int) {
	t, err := s.tasks.AutoTask(r.Context(), id)
	if err != nil || t == nil {
		s.log.Printf("api: read task %d: %v", id, err)
		writeError(w, http.StatusInternalServerError, "tasks unavailable")
		return
	}
	writeJSON(w, code, toTaskJSON(*t))
}

// handleTaskOrder stores the list order: {"ids": [top, ..., bottom]}.
func (s *Server) handleTaskOrder(w http.ResponseWriter, r *http.Request) {
	if s.tasksUnavailable(w) {
		return
	}
	var in struct {
		IDs []int64 `json:"ids"`
	}
	if err := readJSON(w, r, &in); err != nil || len(in.IDs) == 0 {
		writeError(w, http.StatusBadRequest, "ids (every task, top first) are required")
		return
	}
	if err := s.tasks.SetTaskOrder(r.Context(), in.IDs); errors.Is(err, store.ErrBadOrder) {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	} else if err != nil {
		s.log.Printf("api: task order: %v", err)
		writeError(w, http.StatusInternalServerError, "could not save the order")
		return
	}
	s.reloadTasks()
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleDeleteTask(w http.ResponseWriter, r *http.Request) {
	if s.tasksUnavailable(w) {
		return
	}
	id, ok := taskID(r)
	if !ok {
		writeError(w, http.StatusNotFound, "no such task")
		return
	}
	if err := s.tasks.DeleteAutoTask(r.Context(), id); errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "no such task")
		return
	} else if err != nil {
		s.log.Printf("api: delete task %d: %v", id, err)
		writeError(w, http.StatusInternalServerError, "could not delete the task")
		return
	}
	s.reloadTasks()
	w.WriteHeader(http.StatusNoContent)
}
