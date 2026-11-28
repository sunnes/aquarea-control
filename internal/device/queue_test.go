package device

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"runtime"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// ---- test doubles ----

var t0 = time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)

type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	sleeps []time.Duration
}

func newFakeClock() *fakeClock { return &fakeClock{now: t0} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Sleep(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.sleeps = append(c.sleeps, d)
	c.mu.Unlock()
	runtime.Gosched()
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func (c *fakeClock) Sleeps() []time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]time.Duration(nil), c.sleeps...)
}

type call struct {
	Name, Arg string
	At        time.Time
}

var errDown = errors.New("dial tcp: connect: no route to host")

// recDevice records every call. fn decides the outcome (nil: everything OK).
type recDevice struct {
	clk      *fakeClock
	mu       sync.Mutex
	calls    []call
	inflight atomic.Int32
	overlap  atomic.Bool
	hook     func(c call) // runs before fn, outside the lock (gating)
	fn       func(c call) (WriteResult, error)
}

func (d *recDevice) do(name, arg string) (WriteResult, error) {
	if d.inflight.Add(1) > 1 {
		d.overlap.Store(true)
	}
	defer d.inflight.Add(-1)
	c := call{Name: name, Arg: arg, At: d.clk.Now()}
	d.mu.Lock()
	d.calls = append(d.calls, c)
	hook, fn := d.hook, d.fn
	d.mu.Unlock()
	if hook != nil {
		hook(c)
	}
	if fn == nil {
		return WriteResult{OK: true, Message: "ok"}, nil
	}
	return fn(c)
}

func (d *recDevice) Calls() []call {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]call(nil), d.calls...)
}

func (d *recDevice) CallsNamed(name string) []call {
	var out []call
	for _, c := range d.Calls() {
		if c.Name == name {
			out = append(out, c)
		}
	}
	return out
}

func (d *recDevice) State(ctx context.Context) (State, error) {
	_, err := d.do("state", "")
	return State{Valid: err == nil}, err
}
func (d *recDevice) Settings(ctx context.Context) ([]Setting, error) {
	_, err := d.do("settings", "")
	if err != nil {
		return nil, err
	}
	return []Setting{{Key: "tank_set", Reg: 137, Min: 40, Max: 75}}, nil
}
func (d *recDevice) SetPower(ctx context.Context, on bool) (WriteResult, error) {
	arg := "0"
	if on {
		arg = "1"
	}
	return d.do("power", arg)
}
func (d *recDevice) SetMode(ctx context.Context, mode string) (WriteResult, error) {
	return d.do("mode", mode)
}
func (d *recDevice) ResetError(ctx context.Context) (WriteResult, error) {
	return d.do("reset_error", "")
}
func (d *recDevice) SetSetting(ctx context.Context, key string, v int) (WriteResult, error) {
	return d.do("setting", fmt.Sprintf("%s=%d", key, v))
}

func (d *recDevice) SetSwitch(ctx context.Context, name string, on bool) (WriteResult, error) {
	arg := "0"
	if on {
		arg = "1"
	}
	return d.do(name, arg)
}

// memStore is an in-memory CommandStore.
type memStore struct {
	mu     sync.Mutex
	nextID int64
	cmds   map[int64]Command
}

func newMemStore() *memStore { return &memStore{cmds: map[int64]Command{}} }

func (s *memStore) EnqueueCommand(ctx context.Context, c Command) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Mirrors store.PG: older pending rows with the same SupersedeKey, any class.
	for id, o := range s.cmds {
		if o.Status == StatusPending && o.SupersedeKey() == c.SupersedeKey() {
			o.Status = StatusSuperseded
			s.cmds[id] = o
		}
	}
	s.nextID++
	c.ID = s.nextID
	s.cmds[c.ID] = c
	return c.ID, nil
}

func (s *memStore) PendingCommands(ctx context.Context) ([]Command, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Command
	for _, c := range s.cmds {
		if c.Status == StatusPending {
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (s *memStore) CompleteCommand(ctx context.Context, id int64, st Status, result string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.cmds[id]
	if !ok || c.Status != StatusPending {
		return nil
	}
	c.Status, c.Result = st, result
	s.cmds[id] = c
	return nil
}

// put stores c as is, without superseding (simulates rows left by a crash).
func (s *memStore) put(c Command) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextID++
	c.ID = s.nextID
	s.cmds[c.ID] = c
	return c.ID
}

func (s *memStore) Get(id int64) Command {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cmds[id]
}

// ---- harness ----

type harness struct {
	q     *Queue
	clk   *fakeClock
	dev   *recDevice
	store *memStore
	start func()
}

func newHarness(t *testing.T, mod func(*QueueOptions)) *harness {
	t.Helper()
	clk := newFakeClock()
	dev := &recDevice{clk: clk}
	store := newMemStore()
	opt := QueueOptions{MinGap: 2 * time.Second, Now: clk.Now, Sleep: clk.Sleep}
	if mod != nil {
		mod(&opt)
	}
	q := NewQueue(dev, store, opt)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	var once sync.Once
	var started atomic.Bool
	h := &harness{q: q, clk: clk, dev: dev, store: store}
	h.start = func() {
		once.Do(func() {
			started.Store(true)
			go func() { q.Run(ctx); close(done) }()
		})
	}
	t.Cleanup(func() {
		cancel()
		once.Do(func() {}) // prevents a late start
		if !started.Load() {
			return
		}
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("Run did not stop after cancel")
		}
	})
	return h
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func gate() (hook func(call), release func(), blocked chan struct{}) {
	ch := make(chan struct{})
	blocked = make(chan struct{})
	var first sync.Once
	hook = func(call) {
		first.Do(func() { close(blocked); <-ch })
	}
	var rel sync.Once
	return hook, func() { rel.Do(func() { close(ch) }) }, blocked
}

func manual(kind, value string) Command {
	return Command{Class: ClassManual, Kind: kind, Value: value}
}
func config(key, value string) Command {
	return Command{Class: ClassConfig, Kind: KindSetting, Key: key, Value: value}
}
func engine(kind, value string) Command {
	return Command{Class: ClassEngine, Kind: kind, Value: value}
}

func waitStatus(t *testing.T, h *harness, id int64, st Status) Command {
	t.Helper()
	eventually(t, fmt.Sprintf("command %d %s", id, st), func() bool { return h.store.Get(id).Status == st })
	return h.store.Get(id)
}

// ---- tests ----

func TestCallsNeverOverlap(t *testing.T) {
	h := newHarness(t, nil)
	h.dev.fn = func(c call) (WriteResult, error) {
		time.Sleep(200 * time.Microsecond) // widen the race window
		return WriteResult{OK: true, Message: "ok"}, nil
	}
	h.start()
	ctx := context.Background()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(4)
		go func() { defer wg.Done(); _, _ = h.q.State(ctx) }()
		go func() { defer wg.Done(); _, _ = h.q.Settings(ctx) }()
		go func() { defer wg.Done(); _, _ = h.q.Engine(ctx, engine(KindPower, "1")) }()
		go func() { defer wg.Done(); _, _ = h.q.Submit(ctx, manual(KindMode, "tank")) }()
	}
	wg.Wait()
	// Same-parameter writes supersede each other, so fewer than 32 calls reach
	// the device; wait until the queue has drained.
	eventually(t, "queue drained", func() bool { return queueLen(h.q) == 0 })
	if h.dev.overlap.Load() {
		t.Fatal("two ESP calls overlapped")
	}
}

func TestMinGapBetweenCalls(t *testing.T) {
	h := newHarness(t, nil)
	h.start()
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if _, err := h.q.State(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := h.q.Engine(ctx, engine(KindMode, "heat")); err != nil {
			t.Fatal(err)
		}
	}
	calls := h.dev.Calls()
	if len(calls) != 6 {
		t.Fatalf("calls = %d, want 6", len(calls))
	}
	for i := 1; i < len(calls); i++ {
		if gap := calls[i].At.Sub(calls[i-1].At); gap < 2*time.Second {
			t.Fatalf("gap between call %d and %d = %v, want >= 2s", i-1, i, gap)
		}
	}
}

func TestManualJumpsAheadOfQueuedEngine(t *testing.T) {
	h := newHarness(t, nil)
	hook, release, blocked := gate()
	h.dev.hook = hook
	h.start()
	ctx := context.Background()
	go func() { _, _ = h.q.State(ctx) }()
	<-blocked // the worker is busy with the read
	engDone := make(chan WriteResult, 1)
	go func() { r, _ := h.q.Engine(ctx, engine(KindMode, "tank")); engDone <- r }()
	eventually(t, "engine queued", func() bool { return h.q.queued() == 1 })
	id, err := h.q.Submit(ctx, manual(KindPower, "0"))
	if err != nil {
		t.Fatal(err)
	}
	release()
	<-engDone
	waitStatus(t, h, id, StatusApplied)
	calls := h.dev.Calls()
	if len(calls) != 3 || calls[1].Name != "power" || calls[2].Name != "mode" {
		t.Fatalf("calls = %+v, want state, power (manual), mode (engine)", calls)
	}
}

func TestTimeoutRetriedThreeTimesWithBackoff(t *testing.T) {
	h := newHarness(t, nil)
	h.dev.fn = func(c call) (WriteResult, error) { return WriteResult{Message: "timeout"}, nil }
	h.start()
	r, err := h.q.Engine(context.Background(), engine(KindPower, "1"))
	if err != nil {
		t.Fatal(err)
	}
	if r.OK || r.Message != "timeout" {
		t.Fatalf("result = %+v, want the last timeout", r)
	}
	if n := len(h.dev.Calls()); n != 4 {
		t.Fatalf("calls = %d, want 4 (1 + 3 retries)", n)
	}
	want := []time.Duration{5 * time.Second, 15 * time.Second, 45 * time.Second}
	if got := h.clk.Sleeps(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("sleeps = %v, want %v", got, want)
	}

	// A manual command that keeps timing out ends as failed.
	id, err := h.q.Submit(context.Background(), manual(KindPower, "0"))
	if err != nil {
		t.Fatal(err)
	}
	c := waitStatus(t, h, id, StatusFailed)
	if c.Result != "timeout" {
		t.Fatalf("manual result = %q, want timeout", c.Result)
	}
	if n := len(h.dev.Calls()); n != 8 {
		t.Fatalf("calls = %d, want 8", n)
	}
}

func TestNoSlotRetriedLikeTimeout(t *testing.T) {
	h := newHarness(t, nil)
	var n atomic.Int32
	h.dev.fn = func(c call) (WriteResult, error) {
		if n.Add(1) <= 3 {
			return WriteResult{Message: "no_slot"}, nil
		}
		return WriteResult{OK: true, Message: "ok"}, nil
	}
	h.start()
	r, err := h.q.Engine(context.Background(), engine(KindMode, "heat"))
	if err != nil {
		t.Fatal(err)
	}
	if !r.OK {
		t.Fatalf("result = %+v, want ok on the third retry", r)
	}
	want := []time.Duration{5 * time.Second, 15 * time.Second, 45 * time.Second}
	if got := h.clk.Sleeps(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("sleeps = %v, want %v", got, want)
	}
}

func TestMismatchNotRetried(t *testing.T) {
	h := newHarness(t, nil)
	h.dev.fn = func(c call) (WriteResult, error) { return WriteResult{Message: "mismatch"}, nil }
	h.start()
	r, err := h.q.Engine(context.Background(), engine(KindPower, "1"))
	if err != nil {
		t.Fatal(err)
	}
	if r.OK || r.Message != "mismatch" {
		t.Fatalf("result = %+v", r)
	}
	if n := len(h.dev.Calls()); n != 1 {
		t.Fatalf("calls = %d, want 1", n)
	}
	for _, cmd := range []Command{manual(KindMode, "heat"), config("tank_set", "50")} {
		id, err := h.q.Submit(context.Background(), cmd)
		if err != nil {
			t.Fatal(err)
		}
		c := waitStatus(t, h, id, StatusFailed)
		if c.Result != "mismatch" {
			t.Fatalf("result = %q, want mismatch", c.Result)
		}
	}
	if n := len(h.dev.Calls()); n != 3 {
		t.Fatalf("calls = %d, want 3 (no retries)", n)
	}
}

func TestTwoConcurrentManualWritesRunInOrder(t *testing.T) {
	h := newHarness(t, nil)
	hook, release, blocked := gate()
	h.dev.hook = hook
	h.start()
	ctx := context.Background()
	engDone := make(chan struct{})
	go func() { _, _ = h.q.Engine(ctx, engine(KindPower, "0")); close(engDone) }()
	<-blocked // an engine write is in flight
	id1, err := h.q.Submit(ctx, manual(KindPower, "1"))
	if err != nil {
		t.Fatal(err)
	}
	id2, err := h.q.Submit(ctx, manual(KindMode, "tank"))
	if err != nil {
		t.Fatal(err)
	}
	release()
	<-engDone
	waitStatus(t, h, id1, StatusApplied)
	waitStatus(t, h, id2, StatusApplied)
	calls := h.dev.Calls()
	got := fmt.Sprintf("%s%s %s%s %s%s", calls[0].Name, calls[0].Arg, calls[1].Name, calls[1].Arg, calls[2].Name, calls[2].Arg)
	if got != "power0 power1 modetank" {
		t.Fatalf("order = %s, want engine write finished first, then manual in submit order", got)
	}
}

func TestContextCancelWhileQueuedReturnsError(t *testing.T) {
	h := newHarness(t, nil)
	hook, release, blocked := gate()
	h.dev.hook = hook
	h.start()
	go func() { _, _ = h.q.State(context.Background()) }()
	<-blocked
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() { _, err := h.q.Engine(ctx, engine(KindPower, "1")); errc <- err }()
	eventually(t, "engine queued", func() bool { return h.q.queued() == 1 })
	cancel()
	if err := <-errc; !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	release()
	if _, err := h.q.State(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := len(h.dev.CallsNamed("power")); n != 0 {
		t.Fatalf("cancelled write was sent %d times", n)
	}
}

func TestReadFailsFastWhenESPDown(t *testing.T) {
	h := newHarness(t, nil)
	h.dev.fn = func(c call) (WriteResult, error) {
		if c.Name == "state" || c.Name == "settings" {
			return WriteResult{}, errDown
		}
		return WriteResult{OK: true, Message: "ok"}, nil
	}
	h.start()
	if _, err := h.q.State(context.Background()); !errors.Is(err, errDown) {
		t.Fatalf("err = %v, want transport error", err)
	}
	if _, err := h.q.Settings(context.Background()); !errors.Is(err, errDown) {
		t.Fatalf("err = %v, want transport error", err)
	}
	if n := len(h.dev.Calls()); n != 2 {
		t.Fatalf("calls = %d, want one attempt per read", n)
	}
	// Reads in an outage do not delay a write behind them beyond the min gap.
	before := h.clk.Now()
	if r, err := h.q.Engine(context.Background(), engine(KindPower, "1")); err != nil || !r.OK {
		t.Fatalf("engine = %+v, %v", r, err)
	}
	if d := h.clk.Now().Sub(before); d > 2*time.Second {
		t.Fatalf("write delayed by %v", d)
	}
}

func TestEngineWriteDroppedAfterFiveMinutesWithoutSending(t *testing.T) {
	t.Run("worker busy", func(t *testing.T) {
		h := newHarness(t, nil)
		resc := make(chan WriteResult, 1)
		go func() { r, _ := h.q.Engine(context.Background(), engine(KindMode, "tank")); resc <- r }()
		eventually(t, "engine queued", func() bool { return h.q.queued() == 1 })
		h.clk.Advance(5*time.Minute + time.Second)
		h.start()
		if r := <-resc; r.OK || r.Message != "expired" {
			t.Fatalf("result = %+v, want expired", r)
		}
		if n := len(h.dev.Calls()); n != 0 {
			t.Fatalf("calls = %d, want 0", n)
		}
	})
	t.Run("ESP down", func(t *testing.T) {
		h := newHarness(t, nil)
		h.dev.fn = func(c call) (WriteResult, error) { return WriteResult{}, errDown }
		h.start()
		r, err := h.q.Engine(context.Background(), engine(KindMode, "tank"))
		if err != nil {
			t.Fatal(err)
		}
		if r.OK || r.Message != "expired" {
			t.Fatalf("result = %+v, want expired", r)
		}
		if el := h.clk.Now().Sub(t0); el < 5*time.Minute || el > 7*time.Minute {
			t.Fatalf("expired after %v, want about 5m", el)
		}
		for _, d := range h.clk.Sleeps() {
			if d > time.Minute {
				t.Fatalf("outage backoff %v exceeds 1m", d)
			}
		}
	})
}

func TestManualCommandMarkedFailedAfterFiveMinutes(t *testing.T) {
	h := newHarness(t, nil)
	h.dev.fn = func(c call) (WriteResult, error) { return WriteResult{}, errDown }
	h.start()
	id, err := h.q.Submit(context.Background(), manual(KindPower, "1"))
	if err != nil {
		t.Fatal(err)
	}
	c := waitStatus(t, h, id, StatusFailed)
	if c.Result != "expired" {
		t.Fatalf("result = %q, want expired", c.Result)
	}
	if !c.ExpiresAt.Equal(t0.Add(5 * time.Minute)) {
		t.Fatalf("ExpiresAt = %v", c.ExpiresAt)
	}
	if el := h.clk.Now().Sub(t0); el < 5*time.Minute || el > 7*time.Minute {
		t.Fatalf("failed after %v, want about 5m", el)
	}
	// Transport errors are not write retries: many attempts were made.
	if n := len(h.dev.Calls()); n <= 4 {
		t.Fatalf("calls = %d, want the outage loop to keep trying", n)
	}
}

func TestConfigCommandWaitsAWeekAcrossOutageAndSendsWhenBack(t *testing.T) {
	h := newHarness(t, nil)
	back := t0.Add(6 * 24 * time.Hour)
	h.dev.fn = func(c call) (WriteResult, error) {
		if c.At.Before(back) {
			return WriteResult{}, errDown
		}
		return WriteResult{OK: true, Message: "ok"}, nil
	}
	h.start()
	id, err := h.q.Submit(context.Background(), config("tank_set", "50"))
	if err != nil {
		t.Fatal(err)
	}
	waitStatus(t, h, id, StatusApplied)
	sent := h.dev.Calls()
	last := sent[len(sent)-1]
	if last.Arg != "tank_set=50" || last.At.Before(back) || last.At.After(back.Add(2*time.Minute)) {
		t.Fatalf("applied by %+v, want soon after the ESP came back", last)
	}
}

func TestConfigCommandExpiredAfterSevenDays(t *testing.T) {
	h := newHarness(t, nil)
	h.dev.fn = func(c call) (WriteResult, error) { return WriteResult{}, errDown }
	h.start()
	id, err := h.q.Submit(context.Background(), config("tank_set", "50"))
	if err != nil {
		t.Fatal(err)
	}
	waitStatus(t, h, id, StatusExpired)
	if el := h.clk.Now().Sub(t0); el < 7*24*time.Hour || el > 7*24*time.Hour+2*time.Minute {
		t.Fatalf("expired after %v, want 7 days", el)
	}
}

func TestNewerConfigValueSupersedesPendingSameKey(t *testing.T) {
	h := newHarness(t, nil)
	ctx := context.Background()
	id1, _ := h.q.Submit(ctx, config("tank_set", "45"))
	idOther, _ := h.q.Submit(ctx, config("heat_curve", "3"))
	id2, _ := h.q.Submit(ctx, config("tank_set", "50"))
	if st := h.store.Get(id1).Status; st != StatusSuperseded {
		t.Fatalf("older status = %s, want superseded", st)
	}
	h.start()
	waitStatus(t, h, id2, StatusApplied)
	waitStatus(t, h, idOther, StatusApplied)
	var args []string
	for _, c := range h.dev.CallsNamed("setting") {
		args = append(args, c.Arg)
	}
	if fmt.Sprint(args) != "[heat_curve=3 tank_set=50]" {
		t.Fatalf("sent = %v, want only the newest tank_set", args)
	}
	if st := h.store.Get(id1).Status; st != StatusSuperseded {
		t.Fatalf("older status = %s after run, want superseded", st)
	}
}

func TestPendingConfigLoadedAfterRestart(t *testing.T) {
	h := newHarness(t, nil)
	id, _ := h.store.EnqueueCommand(context.Background(), Command{
		Class: ClassConfig, Kind: KindSetting, Key: "tank_set", Value: "48",
		CreatedAt: t0.Add(-time.Hour), ExpiresAt: t0.Add(167 * time.Hour), Status: StatusPending,
	})
	idOld, _ := h.store.EnqueueCommand(context.Background(), Command{
		Class: ClassConfig, Kind: KindSetting, Key: "heat_curve", Value: "2",
		CreatedAt: t0.Add(-200 * time.Hour), ExpiresAt: t0.Add(-time.Hour), Status: StatusPending,
	})
	h.start()
	waitStatus(t, h, id, StatusApplied)
	waitStatus(t, h, idOld, StatusExpired)
	if got := h.dev.CallsNamed("setting"); len(got) != 1 || got[0].Arg != "tank_set=48" {
		t.Fatalf("sent = %+v", got)
	}
}

func TestConfigLimitsRecheckedAtSendTime(t *testing.T) {
	var maxV atomic.Int32
	maxV.Store(75)
	h := newHarness(t, func(o *QueueOptions) {
		o.Limits = func(key string, v int) error {
			if v > int(maxV.Load()) {
				return fmt.Errorf("%s=%d above max %d", key, v, maxV.Load())
			}
			return nil
		}
	})
	id, err := h.q.Submit(context.Background(), config("tank_set", "60"))
	if err != nil {
		t.Fatal(err)
	}
	maxV.Store(55) // limits changed while the command was pending
	h.start()
	c := waitStatus(t, h, id, StatusFailed)
	if c.Result != "tank_set=60 above max 55" {
		t.Fatalf("result = %q", c.Result)
	}
	if n := len(h.dev.Calls()); n != 0 {
		t.Fatalf("calls = %d, want 0", n)
	}
}

func TestOutageDoesNotStarveOtherClasses(t *testing.T) {
	h := newHarness(t, func(o *QueueOptions) {
		o.TTL = func() map[Class]time.Duration {
			// Long manual/engine lifetimes keep the fast fake clock from expiring them.
			return map[Class]time.Duration{ClassEngine: 30 * 24 * time.Hour, ClassManual: 30 * 24 * time.Hour, ClassConfig: 30 * 24 * time.Hour}
		}
	})
	h.dev.fn = func(c call) (WriteResult, error) {
		if c.Name == "setting" {
			return WriteResult{}, errDown
		}
		return WriteResult{OK: true, Message: "ok"}, nil
	}
	h.start()
	ctx := context.Background()
	idCfg, _ := h.q.Submit(ctx, config("tank_set", "50"))
	eventually(t, "config attempted", func() bool { return len(h.dev.CallsNamed("setting")) >= 2 })
	idMan, err := h.q.Submit(ctx, manual(KindPower, "1"))
	if err != nil {
		t.Fatal(err)
	}
	waitStatus(t, h, idMan, StatusApplied)
	if r, err := engineBounded(h, engine(KindMode, "tank")); err != nil || !r.OK {
		t.Fatalf("engine = %+v, %v", r, err)
	}
	if _, err := h.q.State(ctx); err != nil {
		t.Fatal(err)
	}
	if st := h.store.Get(idCfg).Status; st != StatusPending {
		t.Fatalf("config status = %s, want still pending", st)
	}
}

func TestTTLChangeAppliesToLaterCommandsOnly(t *testing.T) {
	ttl := DefaultTimeouts()
	var mu sync.Mutex
	h := newHarness(t, func(o *QueueOptions) {
		o.TTL = func() map[Class]time.Duration { mu.Lock(); defer mu.Unlock(); return ttl.Map() }
	})
	id1, _ := h.q.Submit(context.Background(), manual(KindPower, "1"))
	mu.Lock()
	ttl.Manual = 10 * time.Minute
	mu.Unlock()
	id2, _ := h.q.Submit(context.Background(), manual(KindPower, "0"))
	if got := h.store.Get(id1).ExpiresAt; !got.Equal(t0.Add(5 * time.Minute)) {
		t.Fatalf("first ExpiresAt = %v", got)
	}
	if got := h.store.Get(id2).ExpiresAt; !got.Equal(t0.Add(10 * time.Minute)) {
		t.Fatalf("second ExpiresAt = %v", got)
	}
}

func TestQueueStopsOnCancelWithoutLeak(t *testing.T) {
	base := runtime.NumGoroutine()
	clk := newFakeClock()
	dev := &recDevice{clk: clk, fn: func(c call) (WriteResult, error) { return WriteResult{}, errDown }}
	q := NewQueue(dev, newMemStore(), QueueOptions{Now: clk.Now, Sleep: clk.Sleep,
		TTL: func() map[Class]time.Duration { return map[Class]time.Duration{ClassEngine: 1000 * time.Hour} }})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { q.Run(ctx); close(done) }()
	errc := make(chan error, 1)
	go func() { _, err := q.Engine(context.Background(), engine(KindPower, "1")); errc <- err }()
	eventually(t, "outage loop running", func() bool { return len(dev.Calls()) >= 3 })
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	if err := <-errc; !errors.Is(err, ErrQueueStopped) {
		t.Fatalf("waiting caller err = %v, want ErrQueueStopped", err)
	}
	if _, err := q.State(context.Background()); !errors.Is(err, ErrQueueStopped) {
		t.Fatalf("State after stop err = %v, want ErrQueueStopped", err)
	}
	eventually(t, "goroutines back to baseline", func() bool { return runtime.NumGoroutine() <= base })
}

// len reports all items held by the queue, in flight included (test helper).
func queueLen(q *Queue) int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.items)
}

func settingArgs(d *recDevice) []string {
	var out []string
	for _, c := range d.CallsNamed("setting") {
		out = append(out, c.Arg)
	}
	return out
}

func TestSupersedeWhileOlderInFlightNeverResendsOlder(t *testing.T) {
	for _, failure := range []string{"transport", "timeout"} {
		t.Run(failure, func(t *testing.T) {
			h := newHarness(t, nil)
			hook, release, blocked := gate()
			h.dev.hook = hook
			var n atomic.Int32
			h.dev.fn = func(c call) (WriteResult, error) {
				if n.Add(1) == 1 { // the first send (tank_set=45) fails
					if failure == "transport" {
						return WriteResult{}, errDown
					}
					return WriteResult{Message: "timeout"}, nil
				}
				return WriteResult{OK: true, Message: "ok"}, nil
			}
			h.start()
			ctx := context.Background()
			id1, _ := h.q.Submit(ctx, config("tank_set", "45"))
			<-blocked // tank_set=45 is being sent
			id2, _ := h.q.Submit(ctx, config("tank_set", "50"))
			release()
			waitStatus(t, h, id2, StatusApplied)
			eventually(t, "queue drained", func() bool { return queueLen(h.q) == 0 })
			if got := fmt.Sprint(settingArgs(h.dev)); got != "[tank_set=45 tank_set=50]" {
				t.Fatalf("sent = %s, want the superseded 45 never re-sent", got)
			}
			if st := h.store.Get(id1).Status; st != StatusSuperseded {
				t.Fatalf("older status = %s, want superseded", st)
			}
		})
	}
}

// gatedStore blocks PendingCommands until released, to interleave a Submit
// with the start-up load.
type gatedStore struct {
	*memStore
	entered, release chan struct{}
}

func (s *gatedStore) PendingCommands(ctx context.Context) ([]Command, error) {
	cmds, err := s.memStore.PendingCommands(ctx)
	close(s.entered)
	<-s.release
	return cmds, err
}

func TestSubmitDuringStartupLoadKeepsNewestValue(t *testing.T) {
	clk := newFakeClock()
	dev := &recDevice{clk: clk}
	ms := newMemStore()
	id1, _ := ms.EnqueueCommand(context.Background(), Command{
		Class: ClassConfig, Kind: KindSetting, Key: "tank_set", Value: "45",
		CreatedAt: t0, ExpiresAt: t0.Add(time.Hour), Status: StatusPending,
	})
	gs := &gatedStore{memStore: ms, entered: make(chan struct{}), release: make(chan struct{})}
	q := NewQueue(dev, gs, QueueOptions{Now: clk.Now, Sleep: clk.Sleep})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { q.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })

	<-gs.entered // load has its snapshot (with tank_set=45) but has not queued it
	idc := make(chan int64, 1)
	go func() { id, _ := q.Submit(context.Background(), config("tank_set", "50")); idc <- id }()
	time.Sleep(20 * time.Millisecond) // let an unserialized Submit finish first
	close(gs.release)
	id2 := <-idc
	eventually(t, "newest applied", func() bool { return ms.Get(id2).Status == StatusApplied })
	eventually(t, "queue drained", func() bool { return queueLen(q) == 0 })
	args := settingArgs(dev)
	if len(args) == 0 || args[len(args)-1] != "tank_set=50" {
		t.Fatalf("sent = %v, want tank_set=50 last", args)
	}
	if st := ms.Get(id1).Status; st != StatusSuperseded && st != StatusApplied {
		t.Fatalf("older status = %s", st)
	}
}

func TestConfigTimeoutRetryBudgetNotReset(t *testing.T) {
	h := newHarness(t, nil)
	stop := make(chan struct{})
	h.dev.hook = func(c call) {
		if !c.At.Before(t0.Add(time.Hour)) {
			<-stop // freeze the worker after one simulated hour
		}
	}
	t.Cleanup(func() { close(stop) }) // runs before the harness cleanup
	h.dev.fn = func(c call) (WriteResult, error) { return WriteResult{Message: "timeout"}, nil }
	h.start()
	id, err := h.q.Submit(context.Background(), config("tank_set", "50"))
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "an hour simulated", func() bool {
		c := h.dev.CallsNamed("setting")
		return len(c) > 0 && !c[len(c)-1].At.Before(t0.Add(time.Hour))
	})
	if st := h.store.Get(id).Status; st != StatusPending {
		t.Fatalf("status = %s, want pending", st)
	}
	calls := h.dev.CallsNamed("setting")
	calls = calls[:len(calls)-1] // the frozen call at >= 1h
	if len(calls) < 5 {
		t.Fatalf("attempts = %d", len(calls))
	}
	var gaps []time.Duration
	for i := 1; i < len(calls); i++ {
		gaps = append(gaps, calls[i].At.Sub(calls[i-1].At))
	}
	if got := fmt.Sprint(gaps[:3]); got != "[5s 15s 45s]" {
		t.Fatalf("first retries = %s, want [5s 15s 45s]", got)
	}
	for i, g := range gaps[3:] {
		if g < time.Minute {
			t.Fatalf("attempt gap %d after the retries = %v, want >= 1m (gaps %v)", i+3, g, gaps)
		}
	}
	if len(calls) > 4+60 {
		t.Fatalf("attempts in the first hour = %d, want <= 64", len(calls))
	}
}

// ---- Task 4b: the latest command per parameter wins ----

func callArgs(d *recDevice, name string) []string {
	var out []string
	for _, c := range d.CallsNamed(name) {
		out = append(out, c.Arg)
	}
	return out
}

// blockWorker makes the worker busy with a read until release is called.
func blockWorker(t *testing.T, h *harness) (release func()) {
	t.Helper()
	hook, release, blocked := gate()
	h.dev.hook = hook
	h.start()
	t.Cleanup(release) // runs before the harness cleanup, even on failure
	go func() { _, _ = h.q.State(context.Background()) }()
	<-blocked
	return release
}

func TestNewerPowerCommandDeclinesOlderQueuedPower(t *testing.T) {
	h := newHarness(t, nil)
	release := blockWorker(t, h)
	ctx := context.Background()
	id1, _ := h.q.Submit(ctx, manual(KindPower, "1"))
	id2, _ := h.q.Submit(ctx, manual(KindPower, "0"))
	if n := h.q.queued(); n != 1 {
		t.Fatalf("queued = %d, want only the newer power", n)
	}
	release()
	waitStatus(t, h, id2, StatusApplied)
	eventually(t, "queue drained", func() bool { return queueLen(h.q) == 0 })
	if got := fmt.Sprint(callArgs(h.dev, "power")); got != "[0]" {
		t.Fatalf("power sent = %s, want [0]", got)
	}
	if st := h.store.Get(id1).Status; st != StatusSuperseded {
		t.Fatalf("older status = %s, want superseded", st)
	}
}

func TestManualStillSupersedesQueuedEngine(t *testing.T) {
	h := newHarness(t, nil)
	release := blockWorker(t, h)
	ctx := context.Background()
	resc := make(chan WriteResult, 1)
	go func() { r, _ := h.q.Engine(ctx, engine(KindPower, "1")); resc <- r }()
	eventually(t, "engine queued", func() bool { return h.q.queued() == 1 })
	id, _ := h.q.Submit(ctx, manual(KindPower, "0"))
	if r := <-resc; r.OK || r.Message != "superseded" {
		t.Fatalf("engine result = %+v, want {false superseded}", r)
	}
	release()
	waitStatus(t, h, id, StatusApplied)
	if got := fmt.Sprint(callArgs(h.dev, "power")); got != "[0]" {
		t.Fatalf("power sent = %s, want only the manual value", got)
	}
}

// engineBounded is Engine with a short deadline, so a missing yield fails instead of hanging.
func engineBounded(h *harness, c Command) (WriteResult, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return h.q.Engine(ctx, c)
}

// R15: an engine write never overrides an owner's command for the same
// parameter; the new engine write is declined ("yielded") and never sent.
func TestNewerEnginePowerYieldsToQueuedManualPower(t *testing.T) {
	h := newHarness(t, nil)
	release := blockWorker(t, h)
	ctx := context.Background()
	id, _ := h.q.Submit(ctx, manual(KindPower, "1"))
	r, err := engineBounded(h, engine(KindPower, "0"))
	if err != nil || r.OK || r.Message != "yielded" {
		t.Fatalf("engine result = %+v, %v; want {false yielded}", r, err)
	}
	release()
	waitStatus(t, h, id, StatusApplied)
	eventually(t, "queue drained", func() bool { return queueLen(h.q) == 0 })
	if got := fmt.Sprint(callArgs(h.dev, "power")); got != "[1]" {
		t.Fatalf("power sent = %s, want only the manual value", got)
	}
}

func TestEngineWriteYieldsToQueuedManualSameKey(t *testing.T) {
	for _, owner := range []Command{manual(KindMode, "cool"), manual(KindPower, "0")} {
		t.Run(owner.Kind, func(t *testing.T) {
			h := newHarness(t, nil)
			release := blockWorker(t, h)
			ctx := context.Background()
			id, _ := h.q.Submit(ctx, owner)
			value := "tank"
			if owner.Kind == KindPower {
				value = "1"
			}
			r, err := engineBounded(h, engine(owner.Kind, value))
			if err != nil || r.OK || r.Message != "yielded" {
				t.Fatalf("engine result = %+v, %v; want {false yielded}", r, err)
			}
			if n := h.q.queued(); n != 1 {
				t.Fatalf("queued = %d, want only the manual command", n)
			}
			// A different parameter is not affected.
			other := map[string]Command{KindMode: engine(KindPower, "1"), KindPower: engine(KindMode, "tank")}[owner.Kind]
			resc := make(chan WriteResult, 1)
			go func() { r, _ := h.q.Engine(ctx, other); resc <- r }()
			eventually(t, "other engine write queued", func() bool { return h.q.queued() == 2 })
			release()
			waitStatus(t, h, id, StatusApplied)
			if r := <-resc; !r.OK {
				t.Fatalf("other-parameter engine write = %+v, want ok", r)
			}
			if got := fmt.Sprint(callArgs(h.dev, owner.Kind)); got != "["+owner.Value+"]" {
				t.Fatalf("%s sent = %s, want only the manual value", owner.Kind, got)
			}
		})
	}
}

func TestEngineWriteYieldsToInFlightManualSameKey(t *testing.T) {
	h := newHarness(t, nil)
	hook, release, blocked := gate()
	h.dev.hook = hook
	h.start()
	t.Cleanup(release)
	ctx := context.Background()
	id, _ := h.q.Submit(ctx, manual(KindPower, "0"))
	<-blocked // the manual power write is being sent
	r, err := engineBounded(h, engine(KindPower, "1"))
	if err != nil || r.OK || r.Message != "yielded" {
		t.Fatalf("engine result = %+v, %v; want {false yielded}", r, err)
	}
	release()
	waitStatus(t, h, id, StatusApplied)
	eventually(t, "queue drained", func() bool { return queueLen(h.q) == 0 })
	if got := fmt.Sprint(callArgs(h.dev, "power")); got != "[0]" {
		t.Fatalf("power sent = %s, want only the manual value", got)
	}
}

func TestEngineWriteYieldsToQueuedConfigSameKey(t *testing.T) {
	h := newHarness(t, nil)
	release := blockWorker(t, h)
	ctx := context.Background()
	id, _ := h.q.Submit(ctx, config("tank_set", "50"))
	r, err := engineBounded(h, Command{Class: ClassEngine, Kind: KindSetting, Key: "tank_set", Value: "45"})
	if err != nil || r.Message != "yielded" {
		t.Fatalf("engine result = %+v, %v; want yielded", r, err)
	}
	release()
	waitStatus(t, h, id, StatusApplied)
	if got := fmt.Sprint(settingArgs(h.dev)); got != "[tank_set=50]" {
		t.Fatalf("settings sent = %s", got)
	}
}

func TestNewerEngineStillSupersedesQueuedEngine(t *testing.T) {
	h := newHarness(t, nil)
	release := blockWorker(t, h)
	ctx := context.Background()
	resc := make(chan WriteResult, 1)
	go func() { r, _ := h.q.Engine(ctx, engine(KindPower, "1")); resc <- r }()
	eventually(t, "engine queued", func() bool { return h.q.queued() == 1 })
	res2 := make(chan WriteResult, 1)
	go func() { r, _ := h.q.Engine(ctx, engine(KindPower, "0")); res2 <- r }()
	if r := <-resc; r.OK || r.Message != "superseded" {
		t.Fatalf("older engine result = %+v, want superseded", r)
	}
	release()
	if r := <-res2; !r.OK {
		t.Fatalf("newer engine result = %+v", r)
	}
	if got := fmt.Sprint(callArgs(h.dev, "power")); got != "[0]" {
		t.Fatalf("power sent = %s", got)
	}
}

// A pending manual row loaded at start wins over an engine write queued before the load.
func TestPendingManualLoadedAtStartBeatsQueuedEngine(t *testing.T) {
	h := newHarness(t, nil)
	ctx := context.Background()
	resc := make(chan WriteResult, 1)
	go func() { r, _ := h.q.Engine(ctx, engine(KindPower, "1")); resc <- r }()
	eventually(t, "engine queued", func() bool { return h.q.queued() == 1 })
	id := h.store.put(Command{Class: ClassManual, Kind: KindPower, Value: "0",
		CreatedAt: t0, ExpiresAt: t0.Add(time.Hour), Status: StatusPending})
	h.start()
	waitStatus(t, h, id, StatusApplied)
	if r := <-resc; r.OK {
		t.Fatalf("engine result = %+v, want declined", r)
	}
	if got := fmt.Sprint(callArgs(h.dev, "power")); got != "[0]" {
		t.Fatalf("power sent = %s, want only the manual value", got)
	}
}

// A write abandoned by its caller while being sent is reported as such.
func TestEngineCallerGivingUpInFlightGetsAbandoned(t *testing.T) {
	h := newHarness(t, nil)
	hook, release, blocked := gate()
	h.dev.hook = hook
	h.start()
	t.Cleanup(release)
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() { _, err := h.q.Engine(ctx, engine(KindPower, "1")); errc <- err }()
	<-blocked
	cancel()
	if err := <-errc; !errors.Is(err, ErrAbandoned) || !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want ErrAbandoned wrapping context.Canceled", err)
	}
	release()
}

func TestDifferentKeysDoNotSupersede(t *testing.T) {
	h := newHarness(t, nil)
	release := blockWorker(t, h)
	ctx := context.Background()
	ids := []int64{}
	for _, c := range []Command{manual(KindMode, "tank"), manual(KindPower, "1"),
		config("tank_set", "50"), config("tank_cool_set", "10")} {
		id, err := h.q.Submit(ctx, c)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	release()
	for _, id := range ids {
		waitStatus(t, h, id, StatusApplied)
	}
	if got := len(h.dev.Calls()); got != 5 {
		t.Fatalf("calls = %d, want read + 4 writes", got)
	}
}

func TestSupersededInFlightPowerNotResentAfterFailure(t *testing.T) {
	for _, tc := range []struct {
		name, failure string
		engineFirst   bool
	}{
		{"transport", "transport", false},
		{"timeout", "timeout", false},
		{"engine in flight", "transport", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, nil)
			hook, release, blocked := gate()
			h.dev.hook = hook
			var n atomic.Int32
			h.dev.fn = func(c call) (WriteResult, error) {
				if n.Add(1) == 1 {
					if tc.failure == "transport" {
						return WriteResult{}, errDown
					}
					return WriteResult{Message: "timeout"}, nil
				}
				return WriteResult{OK: true, Message: "ok"}, nil
			}
			h.start()
			ctx := context.Background()
			var id1 int64
			resc := make(chan WriteResult, 1)
			if tc.engineFirst {
				go func() { r, _ := h.q.Engine(ctx, engine(KindPower, "1")); resc <- r }()
			} else {
				id1, _ = h.q.Submit(ctx, manual(KindPower, "1"))
			}
			<-blocked // power=1 is being sent
			id2, _ := h.q.Submit(ctx, manual(KindPower, "0"))
			release()
			waitStatus(t, h, id2, StatusApplied)
			eventually(t, "queue drained", func() bool { return queueLen(h.q) == 0 })
			if got := fmt.Sprint(callArgs(h.dev, "power")); got != "[1 0]" {
				t.Fatalf("power sent = %s, want the older value never re-sent", got)
			}
			if tc.engineFirst {
				if r := <-resc; r.OK || r.Message != "superseded" {
					t.Fatalf("engine result = %+v, want {false superseded}", r)
				}
			} else if st := h.store.Get(id1).Status; st != StatusSuperseded {
				t.Fatalf("older status = %s, want superseded", st)
			}
		})
	}
}

func TestSupersededCommandNeverCallsDevice(t *testing.T) {
	h := newHarness(t, nil)
	release := blockWorker(t, h)
	ctx := context.Background()
	h.q.Submit(ctx, config("tank_set", "41"))
	h.q.Submit(ctx, config("tank_set", "42"))
	resc := make(chan WriteResult, 1)
	go func() { r, _ := h.q.Engine(ctx, engine(KindMode, "heat")); resc <- r }()
	eventually(t, "engine queued", func() bool { return h.q.queued() == 2 })
	idMode, _ := h.q.Submit(ctx, manual(KindMode, "cool"))
	idSet, _ := h.q.Submit(ctx, config("tank_set", "43"))
	if r := <-resc; r.Message != "superseded" {
		t.Fatalf("engine result = %+v", r)
	}
	release()
	waitStatus(t, h, idMode, StatusApplied)
	waitStatus(t, h, idSet, StatusApplied)
	for _, c := range h.dev.Calls() {
		if c.Arg == "tank_set=41" || c.Arg == "tank_set=42" || c.Arg == "heat" {
			t.Fatalf("declined value sent: %+v", c)
		}
	}
}

func TestSupersedeAcrossRestartLoad(t *testing.T) {
	h := newHarness(t, nil)
	pend := func(kind, key, v string) int64 {
		return h.store.put(Command{Class: ClassManual, Kind: kind, Key: key, Value: v,
			CreatedAt: t0, ExpiresAt: t0.Add(time.Hour), Status: StatusPending})
	}
	old := pend(KindPower, "", "1")
	newest := pend(KindPower, "", "0")
	mode := pend(KindMode, "", "tank")
	h.start()
	waitStatus(t, h, newest, StatusApplied)
	waitStatus(t, h, mode, StatusApplied)
	waitStatus(t, h, old, StatusSuperseded)
	if got := fmt.Sprint(callArgs(h.dev, "power")); got != "[0]" {
		t.Fatalf("power sent = %s, want only the newest", got)
	}
}

// R20: only the seven ESP mode names are ever sent; "unknown" (what the ESP
// reports before it has seen register 144) and anything else fail before sending.
func TestModeOutsideSevenNamesRejected(t *testing.T) {
	h := newHarness(t, nil)
	h.start()
	for _, m := range []string{"unknown", "foo", "HEAT", "heat tank", " "} {
		if _, err := h.q.Engine(context.Background(), engine(KindMode, m)); !errors.Is(err, ErrInvalidCommand) {
			t.Errorf("engine mode %q: err = %v, want ErrInvalidCommand", m, err)
		}
		if _, err := h.q.Submit(context.Background(), manual(KindMode, m)); !errors.Is(err, ErrInvalidCommand) {
			t.Errorf("manual mode %q: err = %v, want ErrInvalidCommand", m, err)
		}
	}
	if n := len(h.dev.Calls()); n != 0 {
		t.Fatalf("device calls = %d, want none", n)
	}
	for _, m := range Modes {
		if err := validCommand(Command{Kind: KindMode, Value: m}); err != nil {
			t.Errorf("mode %q rejected: %v", m, err)
		}
	}

	// The client refuses too, without an HTTP request.
	c, r := serve(t, func(w http.ResponseWriter, q *http.Request) { w.Write([]byte(`{"ok":true,"message":"ok"}`)) })
	if _, err := c.SetMode(context.Background(), "unknown"); !errors.Is(err, ErrInvalidCommand) {
		t.Fatalf("client SetMode unknown: err = %v", err)
	}
	if len(r.reqs) != 0 {
		t.Fatalf("client sent %d requests", len(r.reqs))
	}
	if res, err := c.SetMode(context.Background(), "auto+tank"); err != nil || !res.OK {
		t.Fatalf("auto+tank: %+v %v", res, err)
	}
}

func TestResetErrorCommandIsSentAndSupersedes(t *testing.T) {
	h := newHarness(t, nil)
	release := blockWorker(t, h)
	ctx := context.Background()
	id1, err := h.q.Submit(ctx, manual(KindResetError, ""))
	if err != nil {
		t.Fatal(err)
	}
	id2, _ := h.q.Submit(ctx, manual(KindResetError, ""))
	release()
	waitStatus(t, h, id2, StatusApplied)
	eventually(t, "queue drained", func() bool { return queueLen(h.q) == 0 })
	if n := len(callArgs(h.dev, "reset_error")); n != 1 {
		t.Fatalf("reset_error calls = %d, want 1", n)
	}
	if st := h.store.Get(id1).Status; st != StatusSuperseded {
		t.Fatalf("older status = %s, want superseded", st)
	}
}

func TestResetErrorRejectsValueOrKey(t *testing.T) {
	h := newHarness(t, nil)
	h.start()
	for _, c := range []Command{manual(KindResetError, "1"), {Class: ClassManual, Kind: KindResetError, Key: "x"}} {
		if _, err := h.q.Submit(context.Background(), c); !errors.Is(err, ErrInvalidCommand) {
			t.Errorf("%+v: err = %v, want ErrInvalidCommand", c, err)
		}
	}
}

func TestOnAppliedCalledForAppliedManualAndConfigOnly(t *testing.T) {
	var mu sync.Mutex
	var got []string
	h := newHarness(t, func(o *QueueOptions) {
		o.OnApplied = func(c Command) {
			cls := map[Class]string{ClassManual: "manual", ClassConfig: "config", ClassEngine: "engine"}[c.Class]
			mu.Lock()
			got = append(got, cls+":"+c.Kind+c.Key)
			mu.Unlock()
		}
	})
	h.dev.fn = func(c call) (WriteResult, error) {
		if c.Name == "mode" {
			return WriteResult{OK: false, Message: "mismatch"}, nil
		}
		return WriteResult{OK: true, Message: "ok"}, nil
	}
	h.start()
	ctx := context.Background()
	if _, err := h.q.Engine(ctx, engine(KindPower, "1")); err != nil {
		t.Fatal(err)
	}
	idP, _ := h.q.Submit(ctx, manual(KindPower, "0"))
	idM, _ := h.q.Submit(ctx, manual(KindMode, "heat"))
	idS, _ := h.q.Submit(ctx, config("tank_set", "50"))
	waitStatus(t, h, idP, StatusApplied)
	waitStatus(t, h, idM, StatusFailed)
	waitStatus(t, h, idS, StatusApplied)
	mu.Lock()
	defer mu.Unlock()
	if fmt.Sprint(got) != "[manual:power config:settingtank_set]" {
		t.Fatalf("OnApplied calls %v, want the applied manual power and config tank_set only", got)
	}
}
