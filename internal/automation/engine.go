package automation

import (
	"sort"
	"strconv"
	"time"

	"aquarea-control/internal/device"
)

// The engine is a desired-state reconciler with no hidden rules:
//
//  1. Activate: each task is active or not, by its own conditions only.
//  2. Merge: stop entries (oldest first), then active tasks (bottom of the
//     list to the top) build one desired state; later writes win.
//  3. Diff: the desired parameters that differ from the actual state.
//  4. Gate: a batch goes out at most once per protection period, on a fresh
//     reading taken after the last batch.

// DefaultProtection is the protection period when the owner has not set one:
// the heat pump state is changed at most once per this period.
const DefaultProtection = 3 * time.Minute

// MaxProtection bounds the protection period the owner can set.
const MaxProtection = 24 * time.Hour

// StopValue is one parameter value a stopped task left behind, with the time
// the task stopped.
type StopValue struct {
	Value string    `json:"value"`
	At    time.Time `json:"at"`
}

// TaskState is what the engine keeps per task (persisted, shown in the report).
type TaskState struct {
	// ActiveSince is when the task became active; nil: inactive.
	ActiveSince *time.Time `json:"activeSince,omitempty"`
	// Pending holds the stop entries not yet cleared, per parameter.
	Pending map[string]StopValue `json:"pending,omitempty"`
}

// Task is a parsed task as the engine sees it.
type Task struct {
	ID       int64
	Name     string
	Enabled  bool
	Position int // 1 = top of the list = wins
	When     Expr
	Do       []Action
	// Stop is the stop conditions; nil: none. StopWhenEnds: they are "the
	// start conditions no longer hold" (Stop is NOT(When)).
	Stop         Expr
	StopWhenEnds bool
	RunTime      time.Duration // 0: none
	// StopDo is the stop values, declared on the task (empty: the heat pump
	// stays as the task left it).
	StopDo []Action
	State  TaskState
}

// Trigger reports a task with no stop conditions and no run time: active
// exactly while its conditions hold.
func (t Task) Trigger() bool { return t.Stop == nil && t.RunTime == 0 }

// Transition reasons.
const (
	ReasonConditions      = "conditions"       // conditions hold
	ReasonConditionsEnded = "conditions_ended" // conditions no longer hold
	ReasonStop            = "stop"             // stop conditions met
	ReasonRunTime         = "run_time"         // run time over
	ReasonDisabled        = "disabled"         // switched off
)

// Transition is a task becoming active or inactive.
type Transition struct {
	TaskID int64
	Name   string
	Active bool
	Reason string
}

// Activate returns t's new state against snapshot s and the transition (nil:
// none).
func Activate(t Task, s Snapshot) (TaskState, *Transition) {
	st := t.State
	active := st.ActiveSince != nil
	tr := func(on bool, reason string) *Transition {
		return &Transition{TaskID: t.ID, Name: t.Name, Active: on, Reason: reason}
	}
	switch {
	case !t.Enabled:
		if active {
			return stop(t, s.Now), tr(false, ReasonDisabled)
		}
		return st, nil
	case t.Trigger():
		on := t.When.Eval(s) == True
		switch {
		case on && !active:
			now := s.Now
			return TaskState{ActiveSince: &now, Pending: st.Pending}, tr(true, ReasonConditions)
		case !on && active:
			return TaskState{Pending: st.Pending}, tr(false, ReasonConditionsEnded)
		}
		return st, nil
	case !active:
		if t.When.Eval(s) != True {
			return st, nil
		}
		now := s.Now
		return TaskState{ActiveSince: &now}, tr(true, ReasonConditions)
	}
	switch {
	case t.Stop != nil && t.Stop.Eval(s) == True:
		reason := ReasonStop
		if t.StopWhenEnds {
			reason = ReasonConditionsEnded
		}
		return stop(t, s.Now), tr(false, reason)
	case t.RunTime > 0 && !s.Now.Before(st.ActiveSince.Add(t.RunTime)):
		return stop(t, s.Now), tr(false, ReasonRunTime)
	}
	return st, nil
}

// stop is t's state after it stops at now: inactive, with its stop values
// added to the pending ones (newer values overwrite per parameter).
func stop(t Task, now time.Time) TaskState {
	pending := map[string]StopValue{}
	for p, v := range t.State.Pending {
		pending[p] = v
	}
	for _, a := range t.StopDo {
		pending[a.Param()] = StopValue{a.Value(), now}
	}
	if len(pending) == 0 {
		pending = nil
	}
	return TaskState{Pending: pending}
}

// Claim is one parameter of the desired state and where it came from.
type Claim struct {
	Value  string
	TaskID int64
	Stop   bool // from a stop entry, not an active task
	At     time.Time
}

// Desired is the merged desired state per parameter.
type Desired map[string]Claim

// Merge builds the desired state from the tasks' current states. Stop entries
// come first, oldest first (equal time: the higher task last); active tasks
// follow, from the bottom of the list to the top. Later writes win, so an
// active task always beats a stop entry: a stopping task gives up its
// priority.
func Merge(tasks []Task) Desired {
	d := Desired{}
	type entry struct {
		param string
		v     StopValue
		pos   int
		id    int64
	}
	var stops []entry
	for _, t := range tasks {
		for p, v := range t.State.Pending {
			stops = append(stops, entry{p, v, t.Position, t.ID})
		}
	}
	sort.SliceStable(stops, func(i, j int) bool {
		a, b := stops[i], stops[j]
		if !a.v.At.Equal(b.v.At) {
			return a.v.At.Before(b.v.At)
		}
		if a.pos != b.pos {
			return a.pos > b.pos
		}
		return a.param < b.param
	})
	for _, e := range stops {
		d[e.param] = Claim{Value: e.v.Value, TaskID: e.id, Stop: true, At: e.v.At}
	}
	var active []Task
	for _, t := range tasks {
		if t.Enabled && t.State.ActiveSince != nil {
			active = append(active, t)
		}
	}
	sort.SliceStable(active, func(i, j int) bool { return active[i].Position > active[j].Position })
	for _, t := range active {
		for _, a := range t.Do {
			d[a.Param()] = Claim{Value: a.Value(), TaskID: t.ID, At: *t.State.ActiveSince}
		}
	}
	return d
}

// Actual is the heat pump's state as the engine compares it: power ("0"/"1")
// and mode from a fresh reading, "setting:<key>" from the settings cache.
// Unknown parameters are absent.
func Actual(s Snapshot, settings map[string]int) map[string]string {
	a := map[string]string{}
	if s.Fresh && s.Power != nil {
		a["power"] = "0"
		if *s.Power {
			a["power"] = "1"
		}
		if device.KnownMode(s.Mode) {
			a["mode"] = s.Mode
		}
	}
	for k, v := range settings {
		a["setting:"+k] = strconv.Itoa(v)
	}
	return a
}

// Write is one command of a batch.
type Write struct {
	Param  string
	Value  string
	TaskID int64
}

// Diff is the desired parameters whose value differs from the actual state,
// in send order: power on, mode, settings by key, reset error, power off.
// An unknown actual value is not written. Reset error has no state to compare:
// it is written whenever an active task wants it.
func Diff(d Desired, actual map[string]string, s Snapshot) []Write {
	var out []Write
	for p, c := range d {
		if p == resetErrorParam {
			out = append(out, Write{p, c.Value, c.TaskID})
			continue
		}
		if v, ok := actual[p]; ok && v != c.Value {
			out = append(out, Write{p, c.Value, c.TaskID})
		}
	}
	rank := func(w Write) int {
		switch {
		case w.Param == "power" && w.Value == "1":
			return 0
		case w.Param == "mode":
			return 1
		case w.Param == resetErrorParam:
			return 3
		case w.Param == "power":
			return 4
		}
		return 2
	}
	sort.Slice(out, func(i, j int) bool {
		if ri, rj := rank(out[i]), rank(out[j]); ri != rj {
			return ri < rj
		}
		return out[i].Param < out[j].Param
	})
	return out
}

// ClearPending drops, per parameter, the pending values the actual state
// already matches or that a sent batch carried. It returns the changed
// states only.
func ClearPending(tasks []Task, actual map[string]string, sent []Write) map[int64]TaskState {
	carried := map[string]string{}
	for _, w := range sent {
		carried[w.Param] = w.Value
	}
	out := map[int64]TaskState{}
	for _, t := range tasks {
		if len(t.State.Pending) == 0 {
			continue
		}
		keep := map[string]StopValue{}
		for p, v := range t.State.Pending {
			if a, ok := actual[p]; ok && a == v.Value {
				continue
			}
			if c, ok := carried[p]; ok && c == v.Value {
				continue
			}
			keep[p] = v
		}
		if len(keep) == len(t.State.Pending) {
			continue
		}
		st := t.State
		st.Pending = keep
		if len(keep) == 0 {
			st.Pending = nil
		}
		out[t.ID] = st
	}
	return out
}

// Gate reports whether a batch may be sent now: the reading is fresh, it was
// taken after the last batch, and the protection period since the last batch
// is over. why names the first rule that blocks ("no_reading",
// "awaiting_reading", "protection"); heldUntil is set for "protection".
func Gate(now time.Time, period time.Duration, lastBatch, readingAt time.Time, fresh bool) (ok bool, heldUntil time.Time, why string) {
	switch {
	case !fresh:
		return false, time.Time{}, "no_reading"
	case !lastBatch.IsZero() && !readingAt.After(lastBatch):
		return false, time.Time{}, "awaiting_reading"
	case !lastBatch.IsZero() && now.Before(lastBatch.Add(period)):
		return false, lastBatch.Add(period), "protection"
	}
	return true, time.Time{}, ""
}
