package automation_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"aquarea-control/internal/automation"
	"aquarea-control/internal/device"
	"aquarea-control/internal/fake"
)

var t0 = time.Date(2026, 11, 18, 10, 0, 0, 0, time.UTC)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time        { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) Sleep(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

// mem is the task store and the command store.
type mem struct {
	mu         sync.Mutex
	tasks      []automation.Task
	events     []string
	msgs       []string
	alerts     map[string]string
	cmds       []device.Command
	protection time.Duration
	lastBatch  time.Time
	maint      automation.Maintenance
}

func (m *mem) EngineTasks(context.Context) ([]automation.Task, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.tasks), nil
}
func (m *mem) SaveTaskStates(_ context.Context, st map[int64]automation.TaskState) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.tasks {
		if v, ok := st[m.tasks[i].ID]; ok {
			m.tasks[i].State = v
		}
	}
	return nil
}
func (m *mem) Protection(context.Context) (time.Duration, error) { return m.protection, nil }
func (m *mem) LastBatch(context.Context) (time.Time, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.lastBatch, nil
}
func (m *mem) SaveLastBatch(_ context.Context, t time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lastBatch = t
	return nil
}
func (m *mem) Maintenance(context.Context) (automation.Maintenance, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.maint, nil
}
func (m *mem) LogEvent(_ context.Context, kind, msg string, _ map[string]any) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.events = append(m.events, kind)
	m.msgs = append(m.msgs, msg)
	return nil
}
func (m *mem) SetAlert(_ context.Context, k, v string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.alerts[k] = v
	return nil
}
func (m *mem) ClearAlert(_ context.Context, k string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.alerts, k)
	return nil
}

// device.CommandStore for the queue.
func (m *mem) EnqueueCommand(_ context.Context, c device.Command) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c.ID = int64(len(m.cmds) + 1)
	m.cmds = append(m.cmds, c)
	return c.ID, nil
}
func (m *mem) PendingCommands(context.Context) ([]device.Command, error) { return nil, nil }
func (m *mem) CompleteCommand(_ context.Context, id int64, s device.Status, r string) error {
	return nil
}

func (m *mem) task(id int64) automation.Task {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.tasks {
		if t.ID == id {
			return t
		}
	}
	return automation.Task{}
}

// kinds lists the logged events without the per-command task_write lines.
func (m *mem) kinds() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, k := range m.events {
		if k != "task_write" {
			out = append(out, k)
		}
	}
	return out
}

func (m *mem) count(kind string) int {
	n := 0
	for _, k := range m.kinds() {
		if k == kind {
			n++
		}
	}
	return n
}

type harness struct {
	t       *testing.T
	sim     *fake.Sim
	srv     *httptest.Server
	client  *device.Client
	q       *device.Queue
	now     *clock
	st      *mem
	r       *automation.Runner
	last    device.Obs
	batches int
}

func newHarness(t *testing.T, sc fake.Config, tasks ...automation.Task) *harness {
	t.Helper()
	if sc.TankSet == 0 {
		sc.TankSet = 55
	}
	sim := fake.New(sc)
	t.Cleanup(sim.Close)
	srv := httptest.NewServer(sim.HandlerWithPassword("x"))
	t.Cleanup(srv.Close)
	client := device.NewClient(srv.URL, "aquarea", "x", nil)
	st := &mem{tasks: tasks, alerts: map[string]string{}, protection: automation.DefaultProtection}
	qc := &clock{t: t0}
	q := device.NewQueue(client, st, device.QueueOptions{MinGap: time.Millisecond, Now: qc.Now, Sleep: qc.Sleep})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); q.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	h := &harness{t: t, sim: sim, srv: srv, client: client, q: q, now: &clock{t: t0}, st: st}
	h.r = newRunner(h)
	return h
}

func newRunner(h *harness) *automation.Runner {
	r := automation.NewRunner(h.st, h.q, time.UTC, h.now.Now)
	r.SetAfterBatch(func(bool) { h.batches++ })
	return r
}

// poll reads the fake (the reading is stamped with the fake clock), runs a
// round, then advances the clock one minute.
func (h *harness) poll() {
	h.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st, err := h.q.State(ctx)
	obs := device.Obs{State: &st, Fresh: err == nil && st.Valid, Unreachable: err != nil}
	if err != nil {
		obs.State = nil
	} else {
		st.At = h.now.Now()
	}
	h.last = obs
	h.r.Process(context.Background(), obs)
	h.now.Sleep(time.Minute)
}

func (h *harness) device() (bool, string) {
	h.t.Helper()
	st, err := h.client.State(context.Background())
	if err != nil {
		h.t.Fatal(err)
	}
	return st.Power, st.Mode
}

func (h *harness) want(power bool, mode string) {
	h.t.Helper()
	if p, m := h.device(); p != power || m != mode {
		h.t.Fatalf("device = power %v mode %s, want power %v mode %s (events %v)", p, m, power, mode, h.st.kinds())
	}
}

func (h *harness) setTank(v float64) {
	h.t.Helper()
	resp, err := httpPost(h.srv.URL + "/fake/tank?t=" + jsonNum(v))
	if err != nil {
		h.t.Fatal(err)
	}
	resp.Body.Close()
}

func (h *harness) setError(code int) {
	h.t.Helper()
	resp, err := httpPost(h.srv.URL + "/fake/error?code=" + jsonNum(float64(code)))
	if err != nil {
		h.t.Fatal(err)
	}
	resp.Body.Close()
}

// mkT builds a task; stop "" = none, stopDo "" = none.
func mkT(t *testing.T, id int64, pos int, when, do, stop string, run time.Duration, stopDo string) automation.Task {
	t.Helper()
	w, err := automation.ParseTree(json.RawMessage(when))
	if err != nil {
		t.Fatal(err)
	}
	as, err := automation.ParseActions(json.RawMessage(do))
	if err != nil {
		t.Fatal(err)
	}
	tk := automation.Task{ID: id, Name: "Task " + jsonNum(float64(id)), Enabled: true, Position: pos, When: w, Do: as, RunTime: run}
	if stop != "" {
		if tk.Stop, err = automation.ParseUntil(json.RawMessage(stop), w); err != nil {
			t.Fatal(err)
		}
	}
	if stopDo != "" {
		if tk.StopDo, err = automation.ParseActions(json.RawMessage(stopDo)); err != nil {
			t.Fatal(err)
		}
	}
	return tk
}

const (
	cold    = `{"kind":"tank_temp","op":"below","value":40}`
	warm    = `{"kind":"tank_temp","op":"above","value":50}`
	heatTk  = `[{"kind":"mode","mode":"tank"},{"kind":"power","on":true}]`
	always  = `{"kind":"time_between","from":"00:00","to":"23:59"}`
	heatOff = `[{"kind":"mode","mode":"heat"},{"kind":"power","on":false}]`
)

func tankTask(t *testing.T) automation.Task {
	return mkT(t, 1, 1, cold, heatTk, warm, 0, heatOff)
}

func TestTankTaskStartsAndStops(t *testing.T) {
	h := newHarness(t, fake.Config{Tank: 30, Power: false, Mode: "heat"}, tankTask(t))
	h.poll() // t0: active, batch
	h.want(true, "tank")
	if st := h.st.task(1).State; st.ActiveSince == nil {
		t.Fatalf("state after start %+v", st)
	}
	h.setTank(52)
	for i := 0; i < 2; i++ { // t0+1m, t0+2m: stopped, put-back held by protection
		h.poll()
		h.want(true, "tank")
	}
	if st := h.st.task(1).State; st.ActiveSince != nil || st.Pending["power"].Value != "0" || st.Pending["mode"].Value != "heat" {
		t.Fatalf("state after stop %+v", st)
	}
	h.poll() // t0+3m: protection over
	h.want(false, "heat")
	h.poll() // the reading matches: pending cleared
	if st := h.st.task(1).State; st.Pending != nil {
		t.Fatalf("pending not cleared: %+v", st)
	}
	if got, want := h.st.kinds(), []string{"task_active", "state_batch", "task_inactive", "state_batch"}; !slices.Equal(got, want) {
		t.Fatalf("events %v, want %v", got, want)
	}
	if h.batches != 2 {
		t.Fatalf("after-batch hook ran %d times", h.batches)
	}
}

func TestProtectionHoldsSecondBatch(t *testing.T) {
	h := newHarness(t, fake.Config{Tank: 30, Power: false, Mode: "heat"}, tankTask(t))
	h.st.protection = 10 * time.Minute
	h.poll()
	h.setTank(52)
	for i := 0; i < 9; i++ {
		h.poll()
	}
	h.want(true, "tank") // t0+9m: still held
	h.poll()             // t0+10m
	h.want(false, "heat")
}

func TestRunTimeRestartsAfterProtection(t *testing.T) {
	tk := mkT(t, 1, 1, cold, heatTk, warm, 10*time.Minute, heatOff)
	h := newHarness(t, fake.Config{Tank: 30, Power: false, Mode: "heat"}, tk)
	for i := 0; i <= 10; i++ { // t0 .. t0+10m: run time over at t0+10m
		h.poll()
	}
	h.want(false, "heat")
	h.poll() // t0+11m: active again, held until t0+13m
	h.want(false, "heat")
	h.poll()
	h.poll() // t0+13m
	h.want(true, "tank")
	want := []string{"task_active", "state_batch", "task_inactive", "state_batch", "task_active", "state_batch"}
	if got := h.st.kinds(); !slices.Equal(got, want) {
		t.Fatalf("events %v, want %v", got, want)
	}
	if !strings.Contains(strings.Join(h.st.msgs, "\n"), "run time over") {
		t.Fatalf("messages %v", h.st.msgs)
	}
}

func TestStaleReadingSendsNothing(t *testing.T) {
	tk := mkT(t, 1, 1, always, `[{"kind":"power","on":true}]`, "", 0, "")
	h := newHarness(t, fake.Config{Tank: 30, Power: false, Mode: "heat"}, tk)
	st, err := h.client.State(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	st.At = h.now.Now()
	h.r.Process(context.Background(), device.Obs{State: &st, Fresh: false})
	h.want(false, "heat")
	if h.st.count("state_batch") != 0 || h.batches != 0 {
		t.Fatalf("sent on a stale reading: %v", h.st.kinds())
	}
	// Unreachable: no state at all.
	h.r.Process(context.Background(), device.Obs{Unreachable: true})
	h.want(false, "heat")
}

func TestRestartKeepsStateAndProtection(t *testing.T) {
	h := newHarness(t, fake.Config{Tank: 30, Power: false, Mode: "heat"}, tankTask(t))
	h.poll()
	since := *h.st.task(1).State.ActiveSince
	h.r = newRunner(h) // restart on the same store
	if _, err := h.client.SetPower(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	h.poll() // t0+1m: the owner's change is held by protection
	h.want(false, "tank")
	if st := h.st.task(1).State; st.ActiveSince == nil || !st.ActiveSince.Equal(since) {
		t.Fatalf("state after restart %+v", st)
	}
	h.poll()
	h.poll() // t0+3m
	h.want(true, "tank")
}

func TestOwnerChangeCorrectedAfterPeriod(t *testing.T) {
	h := newHarness(t, fake.Config{Tank: 30, Power: false, Mode: "heat"}, tankTask(t))
	h.poll()
	if _, err := h.client.SetMode(context.Background(), "heat"); err != nil {
		t.Fatal(err)
	}
	h.poll()
	h.poll() // t0+2m
	h.want(true, "heat")
	h.poll() // t0+3m
	h.want(true, "tank")
}

func TestMaintenanceSendsNothing(t *testing.T) {
	h := newHarness(t, fake.Config{Tank: 30, Power: false, Mode: "heat"}, tankTask(t))
	h.st.maint = automation.Maintenance{Indefinite: true}
	h.poll()
	h.want(false, "heat")
	if got := h.st.kinds(); !slices.Equal(got, []string{"task_active"}) {
		t.Fatalf("events %v", got)
	}
	h.st.mu.Lock()
	h.st.maint = automation.Maintenance{}
	h.st.mu.Unlock()
	h.poll()
	h.want(true, "tank")
}

func TestH76TriggerResets(t *testing.T) {
	tk := mkT(t, 6, 1, `{"kind":"error","code":"H76","which":"current"}`, `[{"kind":"reset_error"}]`, "", 0, "")
	h := newHarness(t, fake.Config{Tank: 45, Power: true, Mode: "heat"}, tk)
	h.setError(156)
	h.poll()
	if h.st.count("state_batch") != 1 {
		t.Fatalf("events %v", h.st.kinds())
	}
	st, _ := h.client.State(context.Background())
	if st.ErrorCode == nil || *st.ErrorCode != 0 {
		t.Fatalf("error not reset: %v", st.ErrorCode)
	}
	// The error is back at once: reset again only after the protection period.
	h.setError(156)
	h.poll()
	h.poll()
	if h.st.count("state_batch") != 1 {
		t.Fatalf("reset sent within the period: %v", h.st.kinds())
	}
	h.poll() // t0+3m
	if h.st.count("state_batch") != 2 {
		t.Fatalf("reset not sent after the period: %v", h.st.kinds())
	}
}

// What the task says is what happens: "last error H76 → reset error" sends a
// reset while the task is active, even with no current error. On the real heat
// pump the reset clears the last error too, so the task then goes inactive and
// no further reset is sent.
func TestLastErrorTriggerResetsOnce(t *testing.T) {
	tk := mkT(t, 6, 1, `{"kind":"error","code":"H76","which":"last"}`, `[{"kind":"reset_error"}]`, "", 0, "")
	h := newHarness(t, fake.Config{Tank: 45, Power: true, Mode: "heat"}, tk)
	h.setError(156)
	h.setError(0) // gone; the last error stays H76 until a reset
	h.poll()      // t0: active, reset sent
	if h.st.count("state_batch") != 1 {
		t.Fatalf("no reset with last error H76 and no current error: %v", h.st.kinds())
	}
	for i := 0; i < 5; i++ { // the last error is cleared: inactive, nothing more sent
		h.poll()
	}
	if h.st.count("state_batch") != 1 || h.st.count("task_inactive") != 1 {
		t.Fatalf("events %v", h.st.kinds())
	}
}

func TestWriteFailureAlerts(t *testing.T) {
	h := newHarness(t, fake.Config{Tank: 30, Power: false, Mode: "heat"}, tankTask(t))
	h.sim.Inject(fake.Fault{Kind: "mismatch", Count: 10})
	h.poll()
	if _, ok := h.st.alerts[automation.AlertWriteFailed]; !ok {
		t.Fatalf("alerts %v events %v", h.st.alerts, h.st.kinds())
	}
}
