package automation

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"time"
)

// Reading is the live data a report was built from.
type Reading struct {
	At      *time.Time `json:"at,omitempty"`
	Fresh   bool       `json:"fresh"`
	Tank    *float64   `json:"tank,omitempty"`
	Outdoor *float64   `json:"outdoor,omitempty"`
	Price   *float64   `json:"price,omitempty"` // total c/kWh now
	Error   string     `json:"error"`           // none, a code such as H76, or unknown
}

// ParamReport is one parameter of the desired state against the heat pump.
type ParamReport struct {
	Param  string `json:"param"`
	Want   string `json:"want"`
	From   string `json:"from"` // the task's name
	Stop   bool   `json:"stop"` // from a stopped task's stop entry
	Actual string `json:"actual,omitempty"`
	// Status: in_sync, will_send, held (by the protection period) or
	// no_reading (the actual value is unknown).
	Status string `json:"status"`
}

// TaskReport is one task's activity and conditions in words.
type TaskReport struct {
	ID          int64                `json:"id"`
	Name        string               `json:"name"`
	Position    int                  `json:"position"`
	Enabled     bool                 `json:"enabled"`
	Type        string               `json:"type"` // trigger | start_stop
	ActiveSince *time.Time           `json:"activeSince,omitempty"`
	RunEnds     *time.Time           `json:"runEnds,omitempty"`
	Start       Part                 `json:"start"`
	Stop        *Part                `json:"stop,omitempty"` // while active only
	Pending     map[string]StopValue `json:"pending,omitempty"`
}

// Report explains the desired state and every task against the live data.
type Report struct {
	At        time.Time     `json:"at"`
	Timezone  string        `json:"timezone"` // the zone of the times in the texts
	Reading   Reading       `json:"reading"`
	Desired   []ParamReport `json:"desired"`
	HeldUntil *time.Time    `json:"heldUntil,omitempty"`
	Waiting   string        `json:"waiting,omitempty"`
	Tasks     []TaskReport  `json:"tasks"` // top of the list first
	Summary   string        `json:"summary"`
}

// BuildReport explains tasks (with their stored states) against snapshot s.
// readingAt is when the reading was taken (nil: no reading yet); maint:
// maintenance mode is on (nothing is sent).
func BuildReport(tasks []Task, s Snapshot, settings map[string]int, readingAt *time.Time, protection time.Duration, lastBatch time.Time, maint bool) Report {
	r := Report{At: s.Now, Timezone: loc(s).String(), Reading: reading(s, readingAt), Desired: []ParamReport{}, Tasks: []TaskReport{}}
	names := map[int64]string{}
	for _, t := range tasks {
		names[t.ID] = t.Name
	}
	actual := Actual(s, settings)
	desired := Merge(tasks)
	var at time.Time
	if readingAt != nil {
		at = *readingAt
	}
	ok, held, why := Gate(s.Now, protection, lastBatch, at, s.Fresh)
	if maint {
		ok, why = false, "maintenance"
	}
	differs := len(Diff(desired, actual, s)) > 0
	for p, c := range desired {
		pr := ParamReport{Param: p, Want: c.Value, From: names[c.TaskID], Stop: c.Stop}
		v, known := actual[p]
		pr.Actual = v
		switch {
		case p == resetErrorParam: // no state to compare: sent whenever wanted
			pr.Status = sendStatus(ok, why)
		case !known:
			pr.Status = "no_reading"
		case v == c.Value:
			pr.Status = "in_sync"
		default:
			pr.Status = sendStatus(ok, why)
		}
		r.Desired = append(r.Desired, pr)
	}
	sort.Slice(r.Desired, func(i, j int) bool {
		ri, rj := paramRank(r.Desired[i].Param), paramRank(r.Desired[j].Param)
		if ri != rj {
			return ri < rj
		}
		return r.Desired[i].Param < r.Desired[j].Param
	})
	if differs && why == "protection" {
		r.HeldUntil = &held
	}
	switch {
	case differs && why == "awaiting_reading":
		r.Waiting = "waiting for a reading after the last change"
	case why == "maintenance":
		r.Waiting = "maintenance mode: nothing is sent"
	}

	active, inactive, off := 0, 0, 0
	for _, t := range tasks {
		tr := TaskReport{ID: t.ID, Name: t.Name, Position: t.Position, Enabled: t.Enabled, Type: "start_stop",
			ActiveSince: t.State.ActiveSince, Start: Explain(t.When, s), Pending: t.State.Pending}
		if t.Trigger() {
			tr.Type = "trigger"
		}
		if t.State.ActiveSince != nil {
			if t.Stop != nil {
				p := Explain(t.Stop, s)
				tr.Stop = &p
			}
			if t.RunTime > 0 {
				end := t.State.ActiveSince.Add(t.RunTime)
				tr.RunEnds = &end
			}
		}
		switch {
		case !t.Enabled:
			off++
		case t.State.ActiveSince != nil:
			active++
		default:
			inactive++
		}
		r.Tasks = append(r.Tasks, tr)
	}
	sort.SliceStable(r.Tasks, func(i, j int) bool {
		if r.Tasks[i].Position != r.Tasks[j].Position {
			return r.Tasks[i].Position < r.Tasks[j].Position
		}
		return r.Tasks[i].ID < r.Tasks[j].ID
	})
	r.Summary = fmt.Sprintf("%d active, %d inactive, %d off", active, inactive, off)
	return r
}

// sendStatus is the status of a parameter that differs: sent at the next
// chance, held (protection period or maintenance), or no reading to act on.
func sendStatus(ok bool, why string) string {
	switch {
	case ok:
		return "will_send"
	case why == "protection" || why == "maintenance":
		return "held"
	case why == "no_reading":
		return "no_reading"
	}
	return "will_send"
}

// paramRank orders parameters like a batch: power, mode, settings, reset error.
func paramRank(p string) int {
	switch p {
	case "power":
		return 0
	case "mode":
		return 1
	case resetErrorParam:
		return 3
	}
	return 2
}

func reading(s Snapshot, at *time.Time) Reading {
	r := Reading{At: at, Fresh: s.Fresh, Error: "unknown"}
	if s.Price != nil {
		if v, ok := s.Price(s.Now, false); ok {
			r.Price = &v
		}
	}
	if !s.Fresh {
		return r
	}
	r.Tank, r.Outdoor = s.TankTemp, s.OutdoorTemp
	if s.ErrorCode != nil {
		r.Error = "none"
		if *s.ErrorCode != 0 {
			r.Error = errorName(*s.ErrorCode)
		}
	}
	return r
}

// TaskReport explains the tasks against the latest reading and logs the
// report as a task_report event. A store error is returned and nothing is
// logged.
func (r *Runner) TaskReport(ctx context.Context) (Report, error) {
	rd, err := r.load(ctx)
	if err != nil {
		return Report{}, err
	}
	r.mu.Lock()
	last := r.last
	r.mu.Unlock()
	now := r.now()
	s := Snapshot{Now: now, Loc: r.loc}
	var at *time.Time
	var settings map[string]int
	if last != nil {
		s = snapshotOf(*last, now, r.loc)
		settings = last.Settings
		if last.State != nil {
			t := last.State.At
			at = &t
		}
	}
	if r.prices != nil {
		s.Price = r.prices(ctx)
	}
	rep := BuildReport(rd.tasks, s, settings, at, rd.protection, rd.lastBatch, rd.maint.Active(now))
	raw, err := json.Marshal(rep)
	if err != nil {
		return Report{}, err
	}
	var data map[string]any
	if err := json.Unmarshal(raw, &data); err != nil {
		return Report{}, err
	}
	c, cancel := dbCtx(ctx)
	defer cancel()
	if err := r.st.LogEvent(c, "task_report", "Task report · "+rep.Summary, data); err != nil {
		return Report{}, err
	}
	return rep, nil
}
