package automation

import (
	"context"
	"fmt"
	"log"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"

	"aquarea-control/internal/device"
)

// Store is the persistence the runner needs (*store.PG satisfies it).
type Store interface {
	EngineTasks(ctx context.Context) ([]Task, error)
	// SaveTaskStates stores the engine's state per task.
	SaveTaskStates(ctx context.Context, states map[int64]TaskState) error
	// Protection is the protection period: the state changes at most once per it.
	Protection(ctx context.Context) (time.Duration, error)
	LastBatch(ctx context.Context) (time.Time, error)
	SaveLastBatch(ctx context.Context, t time.Time) error
	// Maintenance is maintenance mode; while it is active the runner sends nothing.
	Maintenance(ctx context.Context) (Maintenance, error)
	LogEvent(ctx context.Context, kind, message string, data map[string]any) error
	SetAlert(ctx context.Context, key, message string) error
	ClearAlert(ctx context.Context, key string) error
}

// Queue is the device queue (*device.Queue satisfies it).
type Queue interface {
	Engine(ctx context.Context, c device.Command) (device.WriteResult, error)
}

// Alert keys.
const (
	AlertDBUnavailable = "db_unavailable"
	AlertWriteFailed   = "task_write_failed"
)

const (
	tickEvery    = 15 * time.Second
	dbTimeout    = 10 * time.Second
	maxWriteWait = 10 * time.Minute
)

// Runner runs the engine on every reading and every 15 s: activate the
// tasks, merge, compare with the heat pump, and send the differences when
// the gate allows.
type Runner struct {
	st  Store
	q   Queue
	loc *time.Location
	now func() time.Time

	mu   sync.Mutex
	last *device.Obs
	wake chan struct{}

	procMu  sync.Mutex
	dbAlert bool
	// inMaint: the last round found maintenance mode on (to log its end once).
	inMaint    bool
	writeTTL   func() time.Duration
	prices     func(ctx context.Context) PriceLookup
	afterBatch func(settingsTouched bool)
}

// NewRunner builds a runner; loc is the zone task times are read in.
func NewRunner(st Store, q Queue, loc *time.Location, now func() time.Time) *Runner {
	if loc == nil {
		loc = time.UTC
	}
	if now == nil {
		now = time.Now
	}
	return &Runner{st: st, q: q, loc: loc, now: now, wake: make(chan struct{}, 1), dbAlert: true}
}

// SetPrices sets where price conditions get their prices (a PriceCache's Lookup).
// Call it before Run.
func (r *Runner) SetPrices(f func(ctx context.Context) PriceLookup) { r.prices = f }

// SetWriteTTL sets how long one write may wait (the "Rule writes" lifetime).
func (r *Runner) SetWriteTTL(f func() time.Duration) { r.writeTTL = f }

// SetAfterBatch sets what runs after a batch was sent (the poller's early
// poll); settingsTouched: the batch wrote a setting.
func (r *Runner) SetAfterBatch(f func(settingsTouched bool)) { r.afterBatch = f }

// Handle keeps the newest observation and wakes the loop (poller hook).
func (r *Runner) Handle(_ context.Context, obs device.Obs) {
	r.mu.Lock()
	r.last = &obs
	r.mu.Unlock()
	r.Reload()
}

// Reload makes the next round run soon (after a task was edited).
func (r *Runner) Reload() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// Run processes rounds until ctx ends: on each observation and every 15 s.
func (r *Runner) Run(ctx context.Context) {
	t := time.NewTicker(tickEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-r.wake:
		case <-t.C:
		}
		r.mu.Lock()
		obs := r.last
		r.mu.Unlock()
		if obs != nil && ctx.Err() == nil {
			r.Process(ctx, *obs)
		}
	}
}

func dbCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), dbTimeout)
}

func ptrF(v *int) *float64 {
	if v == nil {
		return nil
	}
	f := float64(*v)
	return &f
}

func snapshotOf(obs device.Obs, now time.Time, loc *time.Location) Snapshot {
	s := Snapshot{Now: now, Loc: loc, Fresh: obs.Fresh && obs.State != nil}
	if obs.State != nil {
		st := obs.State
		p := st.Power
		s.Power, s.Mode, s.Valid = &p, st.Mode, st.Valid
		tt := st.TankTemp
		s.TankTemp = &tt
		s.OutdoorTemp = ptrF(st.OutdoorTemp)
		if !obs.Unreachable && st.ErrorCode != nil {
			v := *st.ErrorCode
			s.ErrorCode = &v
		}
		if !obs.Unreachable && st.LastErrorCode != nil {
			v := *st.LastErrorCode
			s.LastErrorCode = &v
		}
	}
	return s
}

type event struct {
	kind, msg string
	data      map[string]any
}

// round is what one round loaded from the store.
type round struct {
	tasks      []Task
	protection time.Duration
	lastBatch  time.Time
	maint      Maintenance
}

func (r *Runner) load(ctx context.Context) (round, error) {
	c, cancel := dbCtx(ctx)
	defer cancel()
	var rd round
	var err error
	if rd.tasks, err = r.st.EngineTasks(c); err != nil {
		return rd, err
	}
	if rd.protection, err = r.st.Protection(c); err != nil {
		return rd, err
	}
	if rd.lastBatch, err = r.st.LastBatch(c); err != nil {
		return rd, err
	}
	rd.maint, err = r.st.Maintenance(c)
	return rd, err
}

// Process runs one round for the observation. Order: load, activate, merge,
// diff; persist the states (and the batch time) before anything is sent;
// send the batch; clear what it carried; log.
func (r *Runner) Process(ctx context.Context, obs device.Obs) {
	r.procMu.Lock()
	defer r.procMu.Unlock()
	rd, err := r.load(ctx)
	if err != nil {
		r.dbDown(ctx, err)
		return
	}
	now := r.now()
	s := snapshotOf(obs, now, r.loc)
	if r.prices != nil {
		s.Price = r.prices(ctx)
	}
	actual := Actual(s, obs.Settings)
	var evs []event
	alerts := map[string]string{}

	maint := rd.maint.Active(now)
	if !maint && r.inMaint && rd.maint.Expired(now) { // ended by the owner: the API logged it
		evs = append(evs, event{"maintenance_ended", "maintenance mode ended: time is up; tasks run again", map[string]any{"reason": "expired"}})
	}
	r.inMaint = maint

	var readingAt time.Time
	if obs.State != nil {
		readingAt = obs.State.At
	}

	// 1. Activate.
	tasks := make([]Task, len(rd.tasks))
	changed := map[int64]TaskState{}
	for i, t := range rd.tasks {
		st, tr := Activate(t, s)
		if !reflect.DeepEqual(st, t.State) {
			changed[t.ID] = st
		}
		t.State = st
		tasks[i] = t
		if tr != nil {
			evs = append(evs, transitionEvent(*tr))
		}
	}

	// 2–4. Merge, diff, gate.
	desired := Merge(tasks)
	writes := Diff(desired, actual, s)
	ok, _, _ := Gate(now, rd.protection, rd.lastBatch, readingAt, s.Fresh)
	send := !maint && ok && len(writes) > 0

	// Persist before any write.
	c, cancel := dbCtx(ctx)
	err = r.st.SaveTaskStates(c, changed)
	if err == nil && send {
		err = r.st.SaveLastBatch(c, now)
	}
	cancel()
	if err != nil {
		r.dbDown(ctx, err)
		return
	}
	if r.dbAlert {
		c, cancel := dbCtx(ctx)
		if r.st.ClearAlert(c, AlertDBUnavailable) == nil {
			r.dbAlert = false
		}
		cancel()
	}

	// 5. Send.
	var sent []Write
	if send {
		names := map[int64]string{}
		for _, t := range tasks {
			names[t.ID] = t.Name
		}
		failed := false
		settings := false
		for _, w := range writes {
			sent = append(sent, w)
			if strings.HasPrefix(w.Param, "setting:") {
				settings = true
			}
			cmd := CommandFor(w.Param, w.Value, "task:"+strconv.FormatInt(w.TaskID, 10), false)
			if ok, msg := r.send(ctx, cmd); !ok {
				alerts[AlertWriteFailed] = fmt.Sprintf("%s: %s %s was not applied (%s); check the heat pump", names[w.TaskID], w.Param, w.Value, msg)
				failed = true
				break // the rest waits for the next batch
			}
		}
		if !failed {
			alerts[AlertWriteFailed] = ""
		}
		evs = append(evs, batchEvent(sent, desired, actual, names))
		if r.afterBatch != nil {
			r.afterBatch(settings)
		}
	}

	// 6. Clear the stop entries the actual state matches or the batch carried.
	if cleared := ClearPending(tasks, actual, sent); len(cleared) > 0 {
		c, cancel := dbCtx(ctx)
		if err := r.st.SaveTaskStates(c, cleared); err != nil {
			log.Printf("automation: clear stop entries: %v", err)
		}
		cancel()
	}

	c, cancel = dbCtx(ctx)
	defer cancel()
	for _, e := range evs {
		if err := r.st.LogEvent(c, e.kind, e.msg, e.data); err != nil {
			log.Printf("automation: event %s: %v", e.kind, err)
		}
	}
	for k, v := range alerts {
		if v == "" {
			_ = r.st.ClearAlert(c, k)
		} else {
			_ = r.st.SetAlert(c, k, v)
		}
	}
}

// reasonText is a transition reason in words.
func reasonText(reason string) string {
	switch reason {
	case ReasonConditions:
		return "conditions hold"
	case ReasonConditionsEnded:
		return "conditions no longer hold"
	case ReasonStop:
		return "stop conditions met"
	case ReasonRunTime:
		return "run time over"
	case ReasonDisabled:
		return "switched off"
	}
	return reason
}

func transitionEvent(tr Transition) event {
	kind, word := "task_inactive", "inactive"
	if tr.Active {
		kind, word = "task_active", "active"
	}
	return event{kind, fmt.Sprintf("task %q %s: %s", tr.Name, word, reasonText(tr.Reason)),
		map[string]any{"taskId": tr.TaskID, "reason": tr.Reason}}
}

func batchEvent(sent []Write, desired Desired, actual map[string]string, names map[int64]string) event {
	var parts []string
	var ws []map[string]any
	for _, w := range sent {
		parts = append(parts, fmt.Sprintf("%s %s (%s)", describeParam(w.Param), w.Value, names[w.TaskID]))
		ws = append(ws, map[string]any{"param": w.Param, "value": w.Value, "taskId": w.TaskID})
	}
	want := map[string]string{}
	for p, c := range desired {
		want[p] = c.Value
	}
	return event{"state_batch", "sent " + strings.Join(parts, ", "),
		map[string]any{"writes": ws, "desired": want, "actual": actual}}
}

// describeParam names a parameter for messages: "reset error", "tank_set".
func describeParam(p string) string {
	if p == resetErrorParam {
		return "reset error"
	}
	return strings.TrimPrefix(p, "setting:")
}

func (r *Runner) dbDown(ctx context.Context, err error) {
	log.Printf("automation: database: %v; nothing sent", err)
	c, cancel := dbCtx(ctx)
	defer cancel()
	r.dbAlert = true
	_ = r.st.SetAlert(c, AlertDBUnavailable, "database unavailable; tasks are paused")
}

func (r *Runner) writeTimeout() time.Duration {
	d := time.Duration(0)
	if r.writeTTL != nil {
		d = r.writeTTL()
	}
	if d <= 0 {
		d = device.DefaultTimeouts().Engine
	}
	return min(d, maxWriteWait)
}

// send writes one command and waits for the answer.
func (r *Runner) send(ctx context.Context, cmd device.Command) (bool, string) {
	wctx, cancel := context.WithTimeout(ctx, r.writeTimeout())
	wr, err := r.q.Engine(wctx, cmd)
	cancel()
	ok := err == nil && wr.OK
	msg := wr.Message
	if err != nil {
		msg = err.Error()
	}
	c, cancel := dbCtx(ctx)
	defer cancel()
	v := cmd.Value
	if cmd.Key != "" {
		v = cmd.Key + "=" + v
	}
	_ = r.st.LogEvent(c, "task_write", fmt.Sprintf("%s %s %s: %v %s", cmd.Source, cmd.Kind, v, ok, msg),
		map[string]any{"ok": ok, "message": msg, "source": cmd.Source})
	return ok, msg
}
