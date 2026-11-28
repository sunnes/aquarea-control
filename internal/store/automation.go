package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sort"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"aquarea-control/internal/automation"
)

// StoredTask is a task as stored: trees and actions as JSON.
type StoredTask struct {
	ID       int64
	Name     string
	Enabled  bool
	Position int // 1 = top of the list = wins
	When     json.RawMessage
	Do       json.RawMessage
	// Stop is the stop conditions (a tree or {"kind":"when_ends"}); nil: none.
	Stop       json.RawMessage
	RunMinutes int
	StopDo     json.RawMessage // [] when none
	State      automation.TaskState
	UpdatedAt  time.Time
}

// Parse builds the engine's view of the task.
func (t StoredTask) Parse() (automation.Task, error) {
	when, err := automation.ParseTree(t.When)
	if err != nil {
		return automation.Task{}, fmt.Errorf("when: %w", err)
	}
	do, err := automation.ParseActions(t.Do)
	if err != nil {
		return automation.Task{}, fmt.Errorf("do: %w", err)
	}
	out := automation.Task{ID: t.ID, Name: t.Name, Enabled: t.Enabled, Position: t.Position, When: when, Do: do,
		RunTime: time.Duration(t.RunMinutes) * time.Minute, State: t.State}
	if out.Stop, err = automation.ParseUntil(t.Stop, when); err != nil {
		return automation.Task{}, fmt.Errorf("stop: %w", err)
	}
	out.StopWhenEnds = isWhenEnds(t.Stop)
	if len(t.StopDo) > 0 && string(t.StopDo) != "[]" && string(t.StopDo) != "null" {
		if out.StopDo, err = automation.ParseActions(t.StopDo); err != nil {
			return automation.Task{}, fmt.Errorf("stop actions: %w", err)
		}
	}
	return out, nil
}

func isWhenEnds(raw json.RawMessage) bool {
	var v struct {
		Kind string `json:"kind"`
	}
	return len(raw) > 0 && json.Unmarshal(raw, &v) == nil && v.Kind == automation.WhenEnds
}

const autoCols = `id, name, enabled, position, when_tree, actions, stop_tree, run_minutes, stop_actions,
	active_since, pending_stop, updated_at`

func scanAuto(rows pgx.Rows) ([]StoredTask, error) {
	defer rows.Close()
	var out []StoredTask
	for rows.Next() {
		var t StoredTask
		var stop, pending []byte
		if err := rows.Scan(&t.ID, &t.Name, &t.Enabled, &t.Position, &t.When, &t.Do, &stop, &t.RunMinutes, &t.StopDo,
			&t.State.ActiveSince, &pending, &t.UpdatedAt); err != nil {
			return nil, err
		}
		if stop != nil {
			t.Stop = stop
		}
		if pending != nil {
			if err := json.Unmarshal(pending, &t.State.Pending); err != nil {
				return nil, fmt.Errorf("task %d pending_stop: %w", t.ID, err)
			}
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func nullJSON(u json.RawMessage) any {
	if len(u) == 0 || string(u) == "null" {
		return nil
	}
	return []byte(u)
}

func stopDoArg(u json.RawMessage) []byte {
	if len(u) == 0 || string(u) == "null" {
		return []byte(`[]`)
	}
	return u
}

// AutoTasks returns every task, top of the list first.
func (s *PG) AutoTasks(ctx context.Context) ([]StoredTask, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+autoCols+` FROM auto_tasks ORDER BY position, id`)
	if err != nil {
		return nil, err
	}
	return scanAuto(rows)
}

// AutoTask returns one task, or nil.
func (s *PG) AutoTask(ctx context.Context, id int64) (*StoredTask, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+autoCols+` FROM auto_tasks WHERE id=$1`, id)
	if err != nil {
		return nil, err
	}
	ts, err := scanAuto(rows)
	if err != nil || len(ts) == 0 {
		return nil, err
	}
	return &ts[0], nil
}

// CreateAutoTask stores a new task at the bottom of the list and returns its id.
func (s *PG) CreateAutoTask(ctx context.Context, t StoredTask) (int64, error) {
	var id int64
	err := s.pool.QueryRow(ctx, `INSERT INTO auto_tasks (name, enabled, position, when_tree, actions, stop_tree, run_minutes, stop_actions)
		VALUES ($1,$2,(SELECT COALESCE(MAX(position),0)+1 FROM auto_tasks),$3,$4,$5,$6,$7) RETURNING id`,
		t.Name, t.Enabled, []byte(t.When), []byte(t.Do), nullJSON(t.Stop), t.RunMinutes, stopDoArg(t.StopDo)).Scan(&id)
	return id, err
}

// UpdateAutoTask replaces task t.ID's definition; its position and engine
// state are kept. ErrNotFound when absent.
func (s *PG) UpdateAutoTask(ctx context.Context, t StoredTask) error {
	tag, err := s.pool.Exec(ctx, `UPDATE auto_tasks SET name=$2, enabled=$3, when_tree=$4, actions=$5, stop_tree=$6,
		run_minutes=$7, stop_actions=$8, updated_at=clock_timestamp() WHERE id=$1`,
		t.ID, t.Name, t.Enabled, []byte(t.When), []byte(t.Do), nullJSON(t.Stop), t.RunMinutes, stopDoArg(t.StopDo))
	if err == nil && tag.RowsAffected() == 0 {
		err = ErrNotFound
	}
	return err
}

// DeleteAutoTask removes a task and closes the gap in the order; ErrNotFound
// when absent.
func (s *PG) DeleteAutoTask(ctx context.Context, id int64) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var pos int
	if err := tx.QueryRow(ctx, `DELETE FROM auto_tasks WHERE id=$1 RETURNING position`, id).Scan(&pos); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE auto_tasks SET position = position - 1 WHERE position > $1`, pos); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ErrBadOrder is returned when an order does not name every task exactly once.
var ErrBadOrder = errors.New("the order must list every task exactly once")

// SetTaskOrder stores the list order: ids from the top to the bottom.
func (s *PG) SetTaskOrder(ctx context.Context, ids []int64) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	rows, err := tx.Query(ctx, `SELECT id FROM auto_tasks FOR UPDATE`)
	if err != nil {
		return err
	}
	have := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		have[id] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	seen := map[int64]bool{}
	for _, id := range ids {
		if !have[id] || seen[id] {
			return ErrBadOrder
		}
		seen[id] = true
	}
	if len(seen) != len(have) {
		return ErrBadOrder
	}
	b := &pgx.Batch{}
	for i, id := range ids {
		b.Queue(`UPDATE auto_tasks SET position=$2 WHERE id=$1`, id, i+1)
	}
	if err := tx.SendBatch(ctx, b).Close(); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// SaveTaskStates stores the engine's state per task (the zero state clears it).
func (s *PG) SaveTaskStates(ctx context.Context, states map[int64]automation.TaskState) error {
	if len(states) == 0 {
		return nil
	}
	b := &pgx.Batch{}
	for id, st := range states {
		var pending any
		if len(st.Pending) > 0 {
			raw, err := json.Marshal(st.Pending)
			if err != nil {
				return err
			}
			pending = raw
		}
		b.Queue(`UPDATE auto_tasks SET active_since=$2, pending_stop=$3 WHERE id=$1`, id, st.ActiveSince, pending)
	}
	return s.pool.SendBatch(ctx, b).Close()
}

type taskSettingsJSON struct {
	// Protection is stored under its old name: the value carries over.
	Protection int64 `json:"rearm_pause_ns"`
}

// Protection returns the protection period (the heat pump state changes at
// most once per it), or the default when unset.
func (s *PG) Protection(ctx context.Context) (time.Duration, error) {
	var j taskSettingsJSON
	ok, err := s.getKV(ctx, "task_settings", &j)
	if err != nil || !ok {
		return automation.DefaultProtection, err
	}
	return time.Duration(j.Protection), nil
}

// SaveProtection stores the protection period.
func (s *PG) SaveProtection(ctx context.Context, d time.Duration) error {
	return s.setKV(ctx, "task_settings", taskSettingsJSON{int64(d)})
}

// LastBatch is when the engine last sent a batch; zero when never.
func (s *PG) LastBatch(ctx context.Context) (time.Time, error) {
	var t time.Time
	_, err := s.getKV(ctx, "last_batch", &t)
	return t, err
}

// SaveLastBatch stores when the engine sent its last batch.
func (s *PG) SaveLastBatch(ctx context.Context, t time.Time) error {
	return s.setKV(ctx, "last_batch", t.UTC())
}

type pollJSON struct {
	Interval int64 `json:"interval_ns"`
}

// PollInterval is how often the heat pump is read, when the owner set it
// (ok false: not set; the POLL_INTERVAL default applies).
func (s *PG) PollInterval(ctx context.Context) (time.Duration, bool, error) {
	var j pollJSON
	ok, err := s.getKV(ctx, "poll", &j)
	if err != nil || !ok {
		return 0, false, err
	}
	return time.Duration(j.Interval), true, nil
}

// SavePollInterval stores how often the heat pump is read.
func (s *PG) SavePollInterval(ctx context.Context, d time.Duration) error {
	return s.setKV(ctx, "poll", pollJSON{int64(d)})
}

type maintenanceJSON struct {
	Until      time.Time `json:"until"`
	Indefinite bool      `json:"indefinite,omitempty"`
}

// Maintenance returns the stored maintenance mode; the zero value when it was
// never set.
func (s *PG) Maintenance(ctx context.Context) (automation.Maintenance, error) {
	var j maintenanceJSON
	ok, err := s.getKV(ctx, "maintenance", &j)
	if err != nil || !ok {
		return automation.Maintenance{}, err
	}
	return automation.Maintenance{Until: j.Until, Indefinite: j.Indefinite}, nil
}

// SaveMaintenance stores maintenance mode (the zero value ends it).
func (s *PG) SaveMaintenance(ctx context.Context, m automation.Maintenance) error {
	return s.setKV(ctx, "maintenance", maintenanceJSON{m.Until.UTC(), m.Indefinite})
}

// ConvertLegacy turns the old tank rule, scheduled tasks and a running tank
// cycle into tasks, once (kv "automation_converted").
func (s *PG) ConvertLegacy(ctx context.Context) error {
	var done bool
	if ok, err := s.getKV(ctx, "automation_converted", &done); err != nil {
		return err
	} else if ok && done {
		return nil
	}
	cfg := struct {
		Enabled  bool    `json:"enabled"`
		Low      float64 `json:"low"`
		High     float64 `json:"high"`
		After    string  `json:"after"`
		MaxCycle int64   `json:"max_cycle_ns"`
		Priority int     `json:"priority"`
	}{Low: 20, High: 40, After: "resume", MaxCycle: int64(3 * time.Hour), Priority: DefaultRulePriority}
	if _, err := s.getKV(ctx, "tank_config", &cfg); err != nil {
		return err
	}
	if cfg.Priority == 0 {
		cfg.Priority = DefaultRulePriority
	}
	mj := func(v any) json.RawMessage { b, _ := json.Marshal(v); return b }
	tank := StoredTask{Name: "Tank heating", Enabled: cfg.Enabled,
		When:       mj(map[string]any{"kind": "tank_temp", "op": "below", "value": cfg.Low}),
		Do:         json.RawMessage(`[{"kind":"mode","mode":"tank"},{"kind":"power","on":true}]`),
		Stop:       mj(map[string]any{"kind": "tank_temp", "op": "above", "value": cfg.High}),
		RunMinutes: int(time.Duration(cfg.MaxCycle) / time.Minute),
		StopDo:     json.RawMessage(`[]`)}
	if cfg.After == "off" {
		tank.StopDo = json.RawMessage(`[{"kind":"power","on":false}]`)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	// The old priorities become the list order: higher priority = higher up.
	type prioTask struct {
		t    StoredTask
		prio int
		tank bool
	}
	todo := []prioTask{{tank, cfg.Priority, true}}

	rows, err := tx.Query(ctx, `SELECT name, enabled, priority, at_time, repeat, days, on_date, actions FROM tasks ORDER BY id`)
	if err != nil {
		return err
	}
	type oldTask struct {
		name               string
		enabled            bool
		prio, days         int
		at, repeat, onDate string
		actions            []byte
	}
	var olds []oldTask
	for rows.Next() {
		var o oldTask
		if err := rows.Scan(&o.name, &o.enabled, &o.prio, &o.at, &o.repeat, &o.days, &o.onDate, &o.actions); err != nil {
			rows.Close()
			return err
		}
		olds = append(olds, o)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, o := range olds {
		at := map[string]any{"kind": "time_at", "time": o.at}
		var when any = at
		switch o.repeat {
		case "weekly":
			var ds []int
			for d := 0; d < 7; d++ {
				if o.days&(1<<d) != 0 {
					ds = append(ds, d)
				}
			}
			when = map[string]any{"op": "all", "children": []any{at, map[string]any{"kind": "weekday", "days": ds}}}
		case "once":
			when = map[string]any{"op": "all", "children": []any{at, map[string]any{"kind": "date", "date": o.onDate}}}
		}
		var a struct {
			Power    *bool          `json:"power"`
			Mode     *string        `json:"mode"`
			Settings map[string]int `json:"settings"`
		}
		_ = json.Unmarshal(o.actions, &a)
		var do []map[string]any
		if a.Power != nil {
			do = append(do, map[string]any{"kind": "power", "on": *a.Power})
		}
		if a.Mode != nil {
			do = append(do, map[string]any{"kind": "mode", "mode": *a.Mode})
		}
		keys := make([]string, 0, len(a.Settings))
		for k := range a.Settings {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			do = append(do, map[string]any{"kind": "setting", "key": k, "value": a.Settings[k]})
		}
		if len(do) == 0 {
			continue
		}
		todo = append(todo, prioTask{StoredTask{Name: o.name, Enabled: o.enabled, When: mj(when), Do: mj(do), StopDo: json.RawMessage(`[]`)}, o.prio, false})
	}
	sort.SliceStable(todo, func(i, j int) bool { return todo[i].prio > todo[j].prio })
	var tankID int64
	for i, pt := range todo {
		t := pt.t
		var id int64
		err := tx.QueryRow(ctx, `INSERT INTO auto_tasks (name, enabled, position, when_tree, actions, stop_tree, run_minutes, stop_actions)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8) RETURNING id`,
			t.Name, t.Enabled, i+1, []byte(t.When), []byte(t.Do), nullJSON(t.Stop), t.RunMinutes, stopDoArg(t.StopDo)).Scan(&id)
		if err != nil {
			return err
		}
		if pt.tank {
			tankID = id
		}
	}

	// A tank cycle in progress becomes the tank task's run.
	var phase string
	var started time.Time
	var snapPower, expPower bool
	var snapMode, expMode string
	var attempts int
	err = tx.QueryRow(ctx, `SELECT phase, started_at, snap_power, snap_mode, expect_power, expect_mode, restore_attempts FROM cycle WHERE id=1`).
		Scan(&phase, &started, &snapPower, &snapMode, &expPower, &expMode, &attempts)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	// A tank cycle in progress becomes the tank task's state: charging is
	// active since its start; a pending restore is a pending stop value.
	b := func(v bool) string { return strconv.Itoa(map[bool]int{false: 0, true: 1}[v]) }
	switch phase {
	case "charging":
		if _, err := tx.Exec(ctx, `UPDATE auto_tasks SET active_since=$2 WHERE id=$1`, tankID, started); err != nil {
			return err
		}
	case "pending_restore":
		pending := map[string]automation.StopValue{"power": {Value: b(expPower), At: started}}
		if expMode != "" {
			pending["mode"] = automation.StopValue{Value: expMode, At: started}
		}
		raw, _ := json.Marshal(pending)
		if _, err := tx.Exec(ctx, `UPDATE auto_tasks SET pending_stop=$2 WHERE id=$1`, tankID, raw); err != nil {
			return err
		}
	}
	// The old engine's alerts: nothing clears them any more.
	if _, err := tx.Exec(ctx, `DELETE FROM alerts WHERE key IN ('restore_pending','stale_reading','max_cycle_reached',
		'tank_cold_rule_disabled','tank_set_below_high','tank_set_equals_high','snapshot_mode_unknown','restore_rejected')`); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO kv (key, value) VALUES ('automation_converted', 'true') ON CONFLICT (key) DO UPDATE SET value='true'`); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// EngineTasks returns every task parsed for the engine; a task that no longer
// parses (e.g. a kind removed in a later version) is left out and logged.
func (s *PG) EngineTasks(ctx context.Context) ([]automation.Task, error) {
	sts, err := s.AutoTasks(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]automation.Task, 0, len(sts))
	for _, st := range sts {
		t, err := st.Parse()
		if err != nil {
			log.Printf("store: task %d %q does not parse: %v", st.ID, st.Name, err)
			continue
		}
		out = append(out, t)
	}
	return out, nil
}
