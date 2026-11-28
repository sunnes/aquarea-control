package store

import (
	"github.com/jackc/pgx/v5/pgxpool"

	"context"
	"encoding/json"
	"testing"
	"time"

	"aquarea-control/internal/automation"
)

func TestAutoTasksCRUDAndOrder(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := context.Background()
	in := StoredTask{Name: "Night boost", Enabled: true,
		When:   json.RawMessage(`{"op":"all","children":[{"kind":"tank_temp","op":"below","value":40}]}`),
		Do:     json.RawMessage(`[{"kind":"mode","mode":"tank"}]`),
		Stop:   json.RawMessage(`{"kind":"tank_temp","op":"above","value":50}`),
		StopDo: json.RawMessage(`[{"kind":"power","on":false}]`), RunMinutes: 180}
	id, err := s.CreateAutoTask(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	trig := StoredTask{Name: "Off", Enabled: true, When: json.RawMessage(`{"kind":"time_at","time":"23:00"}`),
		Do: json.RawMessage(`[{"kind":"power","on":false}]`), StopDo: json.RawMessage(`[]`)}
	id2, _ := s.CreateAutoTask(ctx, trig)
	id3, _ := s.CreateAutoTask(ctx, trig)
	list, err := s.AutoTasks(ctx)
	if err != nil || len(list) != 3 || list[0].ID != id || list[0].Position != 1 || list[2].Position != 3 ||
		list[1].Stop != nil || list[0].RunMinutes != 180 {
		t.Fatalf("list = %+v, %v", list, err)
	}
	jsonEq(t, list[0].StopDo, `[{"kind":"power","on":false}]`)
	// Order: top to bottom; must name every task exactly once.
	if err := s.SetTaskOrder(ctx, []int64{id3, id, id2}); err != nil {
		t.Fatal(err)
	}
	list, _ = s.AutoTasks(ctx)
	if list[0].ID != id3 || list[1].ID != id || list[2].ID != id2 || list[0].Position != 1 {
		t.Fatalf("order = %+v", list)
	}
	if err := s.SetTaskOrder(ctx, []int64{id3, id}); err == nil {
		t.Fatal("order missing a task: want an error")
	}
	if err := s.SetTaskOrder(ctx, []int64{id3, id, id}); err == nil {
		t.Fatal("order with a duplicate: want an error")
	}
	// Delete closes the gap.
	if err := s.DeleteAutoTask(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteAutoTask(ctx, id); err != ErrNotFound {
		t.Fatalf("second delete = %v", err)
	}
	list, _ = s.AutoTasks(ctx)
	if len(list) != 2 || list[0].Position != 1 || list[1].Position != 2 {
		t.Fatalf("after delete = %+v", list)
	}
}

func TestUpdateKeepsState(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := context.Background()
	id, err := s.CreateAutoTask(ctx, StoredTask{Name: "Heat", Enabled: true,
		When: json.RawMessage(`{"kind":"tank_temp","op":"below","value":40}`), Do: json.RawMessage(`[{"kind":"power","on":true}]`),
		Stop: json.RawMessage(`{"kind":"tank_temp","op":"above","value":50}`), StopDo: json.RawMessage(`[{"kind":"power","on":false}]`)})
	if err != nil {
		t.Fatal(err)
	}
	since := time.Date(2026, 11, 28, 22, 30, 0, 0, time.UTC)
	st := automation.TaskState{ActiveSince: &since,
		Pending: map[string]automation.StopValue{"mode": {Value: "heat", At: since}}}
	if err := s.SaveTaskStates(ctx, map[int64]automation.TaskState{id: st}); err != nil {
		t.Fatal(err)
	}
	got, _ := s.AutoTask(ctx, id)
	got.Name = "Renamed"
	if err := s.UpdateAutoTask(ctx, *got); err != nil {
		t.Fatal(err)
	}
	ts, err := s.EngineTasks(ctx)
	if err != nil || len(ts) != 1 {
		t.Fatalf("engine tasks %+v %v", ts, err)
	}
	e := ts[0]
	if e.Name != "Renamed" || e.State.ActiveSince == nil || !e.State.ActiveSince.Equal(since) ||
		e.State.Pending["mode"].Value != "heat" || len(e.StopDo) != 1 || e.Trigger() {
		t.Fatalf("engine task = %+v", e)
	}
	// Clearing the state.
	if err := s.SaveTaskStates(ctx, map[int64]automation.TaskState{id: {}}); err != nil {
		t.Fatal(err)
	}
	ts, _ = s.EngineTasks(ctx)
	if ts[0].State.ActiveSince != nil || ts[0].State.Pending != nil {
		t.Fatalf("cleared state = %+v", ts[0].State)
	}
	if err := s.UpdateAutoTask(ctx, StoredTask{ID: 999, Name: "x", When: got.When, Do: got.Do, StopDo: json.RawMessage(`[]`)}); err != ErrNotFound {
		t.Fatalf("update missing = %v", err)
	}
}

func TestConvertLegacy(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := context.Background()
	// Old data: tank rule, two scheduled tasks, a charging cycle.
	if err := s.setKV(ctx, "tank_config", map[string]any{"enabled": true, "low": 38, "high": 48, "after": "off", "max_cycle_ns": int64(2 * time.Hour), "priority": 4}); err != nil {
		t.Fatal(err)
	}
	mustExec := func(q string, args ...any) {
		if _, err := s.pool.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	mustExec(`INSERT INTO tasks (name, enabled, priority, at_time, repeat, days, on_date, actions, handled_until)
		VALUES ('Morning', true, 2, '06:00', 'weekly', 62, '', '{"power":true,"mode":"heat+tank","settings":{"tank_set":50}}', now()),
		       ('Trip', false, 1, '23:00', 'once', 0, '2026-12-24', '{"power":false}', now())`)
	started := time.Date(2026, 11, 17, 18, 0, 0, 0, time.UTC)
	mustExec(`INSERT INTO cycle (id, phase, started_at, snap_power, snap_mode, expect_power, expect_mode, grace_left, restore_attempts)
		VALUES (1, 'charging', $1, false, 'heat', true, 'tank', 0, 0)`, started)

	if err := s.SetAlert(ctx, "restore_pending", "old engine"); err != nil {
		t.Fatal(err)
	}
	if err := s.ConvertLegacy(ctx); err != nil {
		t.Fatal(err)
	}
	if as, _ := s.Alerts(ctx); len(as) != 0 {
		t.Fatalf("old engine alerts kept: %+v", as)
	}
	list, _ := s.AutoTasks(ctx)
	if len(list) != 3 {
		t.Fatalf("converted %d tasks", len(list))
	}
	tank := list[0]
	// Priority 4 beats the scheduled tasks (2 and 1): top of the list. A
	// charging cycle becomes the task's active state.
	if tank.Name != "Tank heating" || !tank.Enabled || tank.Position != 1 || tank.RunMinutes != 120 ||
		tank.State.ActiveSince == nil || !tank.State.ActiveSince.Equal(started) {
		t.Fatalf("tank = %+v", tank)
	}
	jsonEq(t, tank.StopDo, `[{"kind":"power","on":false}]`)
	jsonEq(t, tank.When, `{"kind":"tank_temp","op":"below","value":38}`)
	jsonEq(t, tank.Stop, `{"kind":"tank_temp","op":"above","value":48}`)
	jsonEq(t, tank.Do, `[{"kind":"mode","mode":"tank"},{"kind":"power","on":true}]`)
	morning := list[1]
	jsonEq(t, morning.When, `{"op":"all","children":[{"kind":"time_at","time":"06:00"},{"kind":"weekday","days":[1,2,3,4,5]}]}`)
	jsonEq(t, morning.Do, `[{"kind":"power","on":true},{"kind":"mode","mode":"heat+tank"},{"kind":"setting","key":"tank_set","value":50}]`)
	if morning.Stop != nil || morning.Position != 2 {
		t.Fatalf("morning = %+v", morning)
	}
	trip := list[2]
	jsonEq(t, trip.When, `{"op":"all","children":[{"kind":"time_at","time":"23:00"},{"kind":"date","date":"2026-12-24"}]}`)
	if trip.Enabled {
		t.Fatal("trip enabled")
	}
	// Every converted task parses.
	for _, st := range list {
		if _, err := st.Parse(); err != nil {
			t.Fatalf("%s: %v", st.Name, err)
		}
	}
	// Runs once.
	if err := s.ConvertLegacy(ctx); err != nil {
		t.Fatal(err)
	}
	if again, _ := s.AutoTasks(ctx); len(again) != 3 {
		t.Fatalf("converted twice: %d", len(again))
	}
}

func jsonEq(t *testing.T, got json.RawMessage, want string) {
	t.Helper()
	var a, b any
	if err := json.Unmarshal(got, &a); err != nil {
		t.Fatalf("got %s: %v", got, err)
	}
	_ = json.Unmarshal([]byte(want), &b)
	ga, _ := json.Marshal(a)
	gb, _ := json.Marshal(b)
	if string(ga) != string(gb) {
		t.Fatalf("got %s\nwant %s", ga, gb)
	}
}

func TestProtectionAndLastBatch(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := context.Background()
	if d, err := s.Protection(ctx); err != nil || d != 3*time.Minute {
		t.Fatalf("default protection = %v, %v", d, err)
	}
	if err := s.SaveProtection(ctx, 7*time.Minute); err != nil {
		t.Fatal(err)
	}
	if d, _ := s.Protection(ctx); d != 7*time.Minute {
		t.Fatalf("protection = %v", d)
	}
	if lb, err := s.LastBatch(ctx); err != nil || !lb.IsZero() {
		t.Fatalf("unset last batch = %v, %v", lb, err)
	}
	at := time.Date(2026, 11, 28, 10, 24, 0, 0, time.UTC)
	if err := s.SaveLastBatch(ctx, at); err != nil {
		t.Fatal(err)
	}
	if lb, _ := s.LastBatch(ctx); !lb.Equal(at) {
		t.Fatalf("last batch = %v", lb)
	}
}

// The production tasks on schema 006 convert as the spec's table says.
func TestMigration007ConvertsTasks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, testURL(t))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := migrateTo(ctx, pool, 6); err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO auto_tasks (id, name, enabled, priority, when_tree, actions, until_tree, limit_minutes, then_mode, armed) VALUES
	 (1,'Tank heating',true,5,'{"op":"all","children":[{"op":"below","kind":"tank_temp","value":32},{"to":"23:59","from":"07:00","kind":"time_between"}]}','[{"kind":"mode","mode":"tank"},{"on":true,"kind":"power"}]','{"op":"above","kind":"tank_temp","value":44}',60,'restore',false),
	 (3,'Heat while price and temp',true,1,'{"op":"all","children":[{"op":"at_most","kind":"price","value":34}]}','[{"kind":"mode","mode":"heat"},{"on":true,"kind":"power"}]','{"kind":"when_ends"}',540,'restore',true),
	 (4,'Tank morning heating',true,4,'{"op":"all","children":[{"kind":"time_at","time":"06:00"}]}','[{"on":true,"kind":"power"},{"kind":"mode","mode":"tank"}]','{"op":"all","children":[{"op":"above","kind":"tank_temp","value":44}]}',60,'restore',true),
	 (6,'Cleaning H76',true,6,'{"op":"all","children":[{"code":"H76","kind":"error"}]}','[{"kind":"reset_error"}]',NULL,0,'none',false),
	 (7,'Night off',true,4,'{"kind":"time_at","time":"23:00"}','[{"on":true,"kind":"power"}]','{"op":"above","kind":"tank_temp","value":44}',60,'off',true)`)
	// A run in progress at the switch-over becomes the task's state.
	exec(`INSERT INTO auto_run (id, data) VALUES (1, '{"taskId":1,"phase":"running","startedAt":"2026-11-28T09:23:44Z","snapshot":{"power":"0","mode":"heat","setting:x":""}}')`)
	exec(`INSERT INTO events (kind, message) VALUES ('task_rearmed','x'),('task_finished:limit','x'),('state_change','kept')`)
	exec(`INSERT INTO alerts (key, message) VALUES ('task_limit_reached','x')`)
	if err := migrateTo(ctx, pool, 0); err != nil {
		t.Fatal(err)
	}
	s := &PG{pool: pool}
	list, err := s.AutoTasks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	since := time.Date(2026, 11, 28, 9, 23, 44, 0, time.UTC)
	for _, g := range list {
		if g.ID == 1 {
			if g.State.ActiveSince == nil || !g.State.ActiveSince.Equal(since) || g.State.Pending != nil {
				t.Fatalf("running task state %+v", g.State)
			}
			g.State = automation.TaskState{}
		}
	}
	type row struct {
		id     int64
		pos    int
		run    int
		stopDo string
		stop   bool
	}
	// No guesses: restore and none become no stop values, off becomes power off.
	want := []row{{6, 1, 0, `[]`, false}, {1, 2, 60, `[]`, true}, {4, 3, 60, `[]`, true},
		{7, 4, 60, `[{"kind":"power","on":false}]`, true}, {3, 5, 540, `[]`, true}}
	if len(list) != len(want) {
		t.Fatalf("tasks %+v", list)
	}
	for i, w := range want {
		g := list[i]
		if g.ID != w.id || g.Position != w.pos || g.RunMinutes != w.run || (g.Stop != nil) != w.stop ||
			(g.ID != 1 && (g.State.ActiveSince != nil || g.State.Pending != nil)) {
			t.Errorf("row %d = %+v, want %+v", i, g, w)
		}
		jsonEq(t, g.StopDo, w.stopDo)
		if _, err := g.Parse(); err != nil {
			t.Errorf("%s: %v", g.Name, err)
		}
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns WHERE table_name='auto_tasks' AND table_schema=current_schema() AND column_name IN ('stop_restore','start_state')`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("restore columns present: %d %v", n, err)
	}
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM events`).Scan(&n)
	if n != 1 {
		t.Fatalf("events left %d, want only state_change", n)
	}
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM alerts`).Scan(&n)
	if n != 0 {
		t.Fatalf("old alerts left %d", n)
	}
	if err := pool.QueryRow(ctx, `SELECT 1 FROM information_schema.tables WHERE table_name='auto_run' AND table_schema=current_schema()`).Scan(&n); err == nil {
		t.Fatal("auto_run still exists")
	}
}

func TestMaintenance(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := context.Background()
	if m, err := s.Maintenance(ctx); err != nil || m != (automation.Maintenance{}) {
		t.Fatalf("default = %+v, %v", m, err)
	}
	until := time.Date(2026, 11, 24, 15, 0, 0, 0, time.UTC)
	if err := s.SaveMaintenance(ctx, automation.Maintenance{Until: until}); err != nil {
		t.Fatal(err)
	}
	if m, err := s.Maintenance(ctx); err != nil || !m.Until.Equal(until) || m.Indefinite {
		t.Fatalf("timed = %+v, %v", m, err)
	}
	if err := s.SaveMaintenance(ctx, automation.Maintenance{Indefinite: true}); err != nil {
		t.Fatal(err)
	}
	if m, err := s.Maintenance(ctx); err != nil || !m.Indefinite || !m.Until.IsZero() {
		t.Fatalf("indefinite = %+v, %v", m, err)
	}
}

func TestPollIntervalRoundTrip(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := context.Background()
	if d, ok, err := s.PollInterval(ctx); err != nil || ok || d != 0 {
		t.Fatalf("unset = %v %v %v", d, ok, err)
	}
	if err := s.SavePollInterval(ctx, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if d, ok, _ := s.PollInterval(ctx); !ok || d != 5*time.Second {
		t.Fatalf("saved = %v %v", d, ok)
	}
}

// Migration 008: error conditions say which error they check; ones saved
// without it meant the last error.
func TestMigration008ErrorConditionsSayWhich(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, testURL(t))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := migrateTo(ctx, pool, 7); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO auto_tasks (id, name, enabled, position, when_tree, actions, stop_tree) VALUES
	 (6,'Cleaning H76',true,1,'{"op":"all","children":[{"code":"H76","kind":"error"}]}','[{"kind":"reset_error"}]',NULL),
	 (7,'Mixed',true,2,'{"op":"any","children":[{"code":"H76","kind":"error","which":"current"},{"code":"H72","kind":"error"}]}','[{"kind":"power","on":false}]','{"code":"H76","kind":"error"}')`); err != nil {
		t.Fatal(err)
	}
	if err := migrateTo(ctx, pool, 0); err != nil {
		t.Fatal(err)
	}
	s := &PG{pool: pool}
	list, err := s.AutoTasks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	jsonEq(t, list[0].When, `{"op":"all","children":[{"code":"H76","kind":"error","which":"last"}]}`)
	jsonEq(t, list[1].When, `{"op":"any","children":[{"code":"H76","kind":"error","which":"current"},{"code":"H72","kind":"error","which":"last"}]}`)
	jsonEq(t, list[1].Stop, `{"code":"H76","kind":"error","which":"last"}`)
	for _, st := range list {
		if _, err := st.Parse(); err != nil {
			t.Fatalf("%s: %v", st.Name, err)
		}
	}
}
