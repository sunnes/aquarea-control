package device

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ErrQueueStopped is returned to callers waiting on, or arriving after, a
// queue whose Run has returned.
var ErrQueueStopped = errors.New("device queue stopped")

// ErrAbandoned wraps the context error of a caller that gave up while its
// write was being sent: the write may have been applied.
var ErrAbandoned = errors.New("abandoned while being sent (may have applied)")

const (
	outageBackoffMin = 5 * time.Second
	outageBackoffMax = time.Minute

	kindState    = "state"    // internal ClassRead kinds
	kindSettings = "settings" //
)

// QueueOptions configures a Queue. Zero values get defaults.
type QueueOptions struct {
	// MinGap is the minimum time between the end of one ESP call and the start
	// of the next (default 2 s).
	MinGap time.Duration
	// Backoffs are the waits before retrying a write that returned timeout or
	// no_slot (default 5 s, 15 s, 45 s).
	Backoffs []time.Duration
	// Sleep, when set, replaces every wait of the worker. It cannot be
	// interrupted, so it is meant for tests with a fake clock; leave it nil in
	// production, where waits end early when new work arrives or ctx ends.
	Sleep func(time.Duration)
	Now   func() time.Time
	// TTL returns the lifetimes per class; it is read on every enqueue so UI
	// edits apply to later commands while pending ones keep their expiry.
	// Default: DefaultTimeouts().Map().
	TTL func() map[Class]time.Duration
	// Limits, when set, is checked at send time for ClassConfig setting
	// commands; an error completes the command as failed with its text.
	Limits func(key string, v int) error
	// OnApplied, when set, is called after a Manual or Config write was applied
	// (not for Engine writes, whose caller waits for the answer). It must not block.
	OnApplied func(Command)
}

type outcome struct {
	wr       WriteResult
	state    State
	settings []Setting
	err      error
}

type item struct {
	seq       int64
	cmd       Command
	persisted bool
	done      chan outcome // buffered(1); nil for persisted commands
	notBefore time.Time    // retry/outage backoff: not sendable before this
	retries   int          // timeout/no_slot retries used
	outage    time.Duration
	inflight  bool
	// superseded: a newer command for the same parameter (SupersedeKey) was
	// queued while this one was in flight; it must never be sent again.
	superseded bool
}

// Queue serializes all ESP calls through a single worker (Run).
//
// Scheduling rule: among the items that are sendable now (not in a retry or
// outage backoff and not expired), the worker takes Manual first, then Engine,
// then Config, then reads; within a class, by arrival. Writes therefore never
// wait behind reads, and reads only wait for writes that can actually be sent
// now; a write in backoff never blocks anything. Reads are rare (one poll a
// minute) and each costs a single attempt, so they cannot starve, and writes
// are bounded by their lifetimes. Each pick is re-evaluated after every wait,
// so work that arrives during a min-gap or backoff wait still goes first.
type Queue struct {
	d   Device
	cs  CommandStore
	opt QueueOptions

	submitMu sync.Mutex // orders store enqueue and in-memory insert for Submit

	mu       sync.Mutex
	items    []*item
	seq      int64
	stopped  bool
	wake     chan struct{}
	lastCall time.Time // worker only
}

func NewQueue(d Device, cs CommandStore, opt QueueOptions) *Queue {
	if opt.MinGap <= 0 {
		opt.MinGap = 2 * time.Second
	}
	if opt.Backoffs == nil {
		opt.Backoffs = []time.Duration{5 * time.Second, 15 * time.Second, 45 * time.Second}
	}
	if opt.Now == nil {
		opt.Now = time.Now
	}
	if opt.TTL == nil {
		opt.TTL = func() map[Class]time.Duration { return DefaultTimeouts().Map() }
	}
	return &Queue{d: d, cs: cs, opt: opt, wake: make(chan struct{}, 1)}
}

func (q *Queue) ttl(c Class) time.Duration {
	if d, ok := q.opt.TTL()[c]; ok && d > 0 {
		return d
	}
	return DefaultTimeouts().Map()[c]
}

// validCommand checks a command before it is queued; its errors wrap
// ErrInvalidCommand.
func validCommand(c Command) error {
	if err := checkCommand(c); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidCommand, err)
	}
	return nil
}

func checkCommand(c Command) error {
	switch c.Kind {
	case KindPower, KindQuiet, KindHeater:
		if c.Value != "0" && c.Value != "1" {
			return fmt.Errorf("%s value %q: want 0 or 1", c.Kind, c.Value)
		}
	case KindMode:
		if !KnownMode(c.Value) {
			return fmt.Errorf("mode %q: want one of %s", c.Value, strings.Join(Modes, " "))
		}
	case KindResetError:
		if c.Key != "" || c.Value != "" {
			return fmt.Errorf("reset_error takes no key or value, got %q=%q", c.Key, c.Value)
		}
	case KindSetting:
		if c.Key == "" {
			return errors.New("setting key empty")
		}
		if _, err := strconv.Atoi(c.Value); err != nil {
			return fmt.Errorf("setting value %q: not an integer", c.Value)
		}
	default:
		return fmt.Errorf("unknown command kind %q", c.Kind)
	}
	return nil
}

func (q *Queue) signal() {
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

// add inserts an item; it fails only for in-memory items on a stopped queue.
// For writes, the latest command per parameter wins: every older queued write
// with the same SupersedeKey (any class) is removed and returned to be
// declined, and an older one in flight is marked superseded so a failed send
// is dropped instead of retried. Insert and supersede happen under one lock,
// so queue order and "latest" agree.
//
// Exception (R15, the engine always yields to the owner): an Engine write
// never overrides a queued or in-flight Manual or Config command for the same
// parameter. The new Engine item is then not queued and yielded is true.
func (q *Queue) add(it *item) (declined []*item, yielded bool, err error) {
	q.mu.Lock()
	if q.stopped && !it.persisted {
		q.mu.Unlock()
		return nil, false, ErrQueueStopped
	}
	if it.cmd.Class != ClassRead {
		key := it.cmd.SupersedeKey()
		if it.cmd.Class == ClassEngine {
			for _, x := range q.items {
				if (x.cmd.Class == ClassManual || x.cmd.Class == ClassConfig) && x.cmd.SupersedeKey() == key {
					q.mu.Unlock()
					return nil, true, nil
				}
			}
		}
		for i := 0; i < len(q.items); {
			x := q.items[i]
			if x.cmd.Class != ClassRead && x.cmd.SupersedeKey() == key {
				if !x.inflight {
					q.items = append(q.items[:i], q.items[i+1:]...)
					declined = append(declined, x)
					continue
				}
				x.superseded = true
			}
			i++
		}
	}
	q.seq++
	it.seq = q.seq
	q.items = append(q.items, it)
	q.mu.Unlock()
	q.signal()
	return declined, false, nil
}

// decline completes items overridden by a newer command for the same
// parameter; they are never sent. Engine waiters get {false, "superseded"};
// persisted rows are marked superseded (a no-op if the store already did).
func (q *Queue) decline(ctx context.Context, items []*item) {
	ctx = context.WithoutCancel(ctx)
	for _, it := range items {
		if it.done != nil {
			it.done <- outcome{wr: WriteResult{OK: false, Message: "superseded"}}
		} else if it.persisted {
			_ = q.cs.CompleteCommand(ctx, it.cmd.ID, StatusSuperseded, "")
		}
	}
}

func (q *Queue) removeLocked(it *item) bool {
	for i, x := range q.items {
		if x == it {
			q.items = append(q.items[:i], q.items[i+1:]...)
			return true
		}
	}
	return false
}

// queued reports the number of items waiting (test helper).
func (q *Queue) queued() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	n := 0
	for _, it := range q.items {
		if !it.inflight {
			n++
		}
	}
	return n
}

// call enqueues an in-memory item and waits for its outcome.
func (q *Queue) call(ctx context.Context, c Command) (outcome, error) {
	it := &item{cmd: c, done: make(chan outcome, 1)}
	declined, yielded, err := q.add(it)
	if err != nil {
		return outcome{}, err
	}
	if yielded {
		return outcome{wr: WriteResult{OK: false, Message: "yielded"}}, nil
	}
	q.decline(ctx, declined)
	select {
	case o := <-it.done:
		return o, o.err
	case <-ctx.Done():
		q.mu.Lock()
		inflight := it.inflight
		q.removeLocked(it) // if in flight, the worker finishes it and the result is dropped
		q.mu.Unlock()
		if inflight && c.Class != ClassRead {
			return outcome{}, fmt.Errorf("%w: %w", ErrAbandoned, ctx.Err())
		}
		return outcome{}, ctx.Err()
	}
}

// State reads the heat pump state: one attempt, a transport error is returned at once.
func (q *Queue) State(ctx context.Context) (State, error) {
	o, err := q.call(ctx, Command{Class: ClassRead, Kind: kindState})
	return o.state, err
}

// Settings reads the settings list: one attempt, like State.
func (q *Queue) Settings(ctx context.Context) ([]Setting, error) {
	o, err := q.call(ctx, Command{Class: ClassRead, Kind: kindSettings})
	return o.settings, err
}

// Engine sends a rule-1 write and waits for its result. It is kept in memory
// only; if it cannot be sent before its TTL it returns {OK:false, "expired"}.
func (q *Queue) Engine(ctx context.Context, c Command) (WriteResult, error) {
	if err := validCommand(c); err != nil {
		return WriteResult{}, err
	}
	now := q.opt.Now()
	c.Class, c.ID, c.Status, c.Result = ClassEngine, 0, StatusPending, ""
	c.CreatedAt, c.ExpiresAt = now, now.Add(q.ttl(ClassEngine))
	o, err := q.call(ctx, c)
	return o.wr, err
}

// Submit persists a Manual or Config command and queues it; it returns the id
// without waiting for the ESP. The outcome is recorded through the CommandStore.
func (q *Queue) Submit(ctx context.Context, c Command) (int64, error) {
	if c.Class != ClassManual && c.Class != ClassConfig {
		return 0, fmt.Errorf("submit: class %s is not persisted", c.Class)
	}
	if err := validCommand(c); err != nil {
		return 0, err
	}
	q.submitMu.Lock()
	defer q.submitMu.Unlock()
	now := q.opt.Now()
	c.ID, c.Status, c.Result = 0, StatusPending, ""
	c.CreatedAt, c.ExpiresAt = now, now.Add(q.ttl(c.Class))
	id, err := q.cs.EnqueueCommand(ctx, c)
	if err != nil {
		return 0, err
	}
	c.ID = id
	// The store has marked older pending rows with this SupersedeKey superseded;
	// add declines the matching in-memory items (Engine waiters included).
	declined, _, _ := q.add(&item{cmd: c, persisted: true}) // persisted Manual/Config never yields
	q.decline(ctx, declined)
	return id, nil
}

// load adds persisted pending commands not already queued (restart survival).
func (q *Queue) load(ctx context.Context) error {
	// Hold submitMu so no Submit can supersede a row between the snapshot and
	// queueing it (an older value would otherwise be queued after the newer).
	q.submitMu.Lock()
	defer q.submitMu.Unlock()
	cmds, err := q.cs.PendingCommands(ctx)
	if err != nil {
		return err
	}
	// Only the newest pending row per parameter is queued; older ones are
	// declined. A row whose parameter already has a queued Manual/Config item
	// (submitted since start, hence newer) is declined as well; a queued Engine
	// item never wins over the owner's row (R15).
	newest := map[string]int64{}
	for _, c := range cmds {
		if k := c.SupersedeKey(); c.ID > newest[k] {
			newest[k] = c.ID
		}
	}
	q.mu.Lock()
	have := map[int64]bool{}
	queuedKeys := map[string]bool{}
	for _, it := range q.items {
		if it.persisted {
			have[it.cmd.ID] = true
		}
		if it.cmd.Class == ClassManual || it.cmd.Class == ClassConfig {
			queuedKeys[it.cmd.SupersedeKey()] = true
		}
	}
	q.mu.Unlock()
	var declined []*item
	for _, c := range cmds {
		if have[c.ID] || (c.Class != ClassManual && c.Class != ClassConfig) {
			continue
		}
		it := &item{cmd: c, persisted: true}
		if k := c.SupersedeKey(); c.ID != newest[k] || queuedKeys[k] {
			declined = append(declined, it)
			continue
		}
		// No same-key owner item is queued; a queued Engine item for this
		// parameter is declined (the owner's command wins, R15).
		declined2, _, _ := q.add(it)
		declined = append(declined, declined2...)
	}
	q.decline(ctx, declined)
	return nil
}

// wait pauses the worker for d; without an injected Sleep it ends early on new
// work or ctx cancellation.
func (q *Queue) wait(ctx context.Context, d time.Duration) {
	if q.opt.Sleep != nil {
		q.opt.Sleep(d)
		return
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-q.wake:
	case <-ctx.Done():
	}
}

func rank(c Class) int {
	switch c {
	case ClassManual:
		return 0
	case ClassEngine:
		return 1
	case ClassConfig:
		return 2
	}
	return 3
}

// Run is the single worker. It loads pending persisted commands, then serves
// the queue until ctx is cancelled; waiting in-memory callers then get
// ErrQueueStopped. Persisted commands stay pending in the store.
func (q *Queue) Run(ctx context.Context) {
	defer q.stop()
	loaded := false
	var nextLoad time.Time
	loadBackoff := outageBackoffMin
	for ctx.Err() == nil {
		now := q.opt.Now()
		if !loaded && !now.Before(nextLoad) {
			if err := q.load(ctx); err != nil {
				nextLoad = now.Add(loadBackoff)
				loadBackoff = min(loadBackoff*2, outageBackoffMax)
			} else {
				loaded = true
			}
		}

		for _, it := range q.takeExpired(now) {
			q.expire(ctx, it)
		}

		q.mu.Lock()
		it, next := q.pickLocked(now)
		if it != nil {
			if gap := q.lastCall.Add(q.opt.MinGap).Sub(now); !q.lastCall.IsZero() && gap > 0 {
				q.mu.Unlock()
				q.wait(ctx, gap)
				continue
			}
			it.inflight = true
		}
		q.mu.Unlock()

		if it != nil {
			q.execute(ctx, it)
			continue
		}
		if !loaded && (next.IsZero() || nextLoad.Before(next)) {
			next = nextLoad
		}
		if next.IsZero() {
			select {
			case <-q.wake:
			case <-ctx.Done():
			}
			continue
		}
		q.wait(ctx, next.Sub(now))
	}
}

func (q *Queue) stop() {
	q.mu.Lock()
	q.stopped = true
	items := q.items
	q.items = nil
	q.mu.Unlock()
	for _, it := range items {
		if it.done != nil {
			it.done <- outcome{err: ErrQueueStopped}
		}
	}
}

// takeExpired removes queued commands whose lifetime has passed.
func (q *Queue) takeExpired(now time.Time) []*item {
	q.mu.Lock()
	defer q.mu.Unlock()
	var out []*item
	for i := 0; i < len(q.items); {
		it := q.items[i]
		if !it.inflight && it.cmd.Class != ClassRead && !it.cmd.ExpiresAt.IsZero() && !now.Before(it.cmd.ExpiresAt) {
			q.items = append(q.items[:i], q.items[i+1:]...)
			out = append(out, it)
			continue
		}
		i++
	}
	return out
}

// pickLocked returns the next sendable item by the scheduling rule, or the
// earliest time something becomes sendable or expires (zero: queue empty).
func (q *Queue) pickLocked(now time.Time) (*item, time.Time) {
	var best *item
	var next time.Time
	earlier := func(t time.Time) {
		if !t.IsZero() && (next.IsZero() || t.Before(next)) {
			next = t
		}
	}
	for _, it := range q.items {
		if it.inflight {
			continue
		}
		if now.Before(it.notBefore) {
			earlier(it.notBefore)
			earlier(it.cmd.ExpiresAt)
			continue
		}
		if best == nil || rank(it.cmd.Class) < rank(best.cmd.Class) ||
			(rank(it.cmd.Class) == rank(best.cmd.Class) && it.seq < best.seq) {
			best = it
		}
	}
	return best, next
}

func (q *Queue) expire(ctx context.Context, it *item) {
	switch it.cmd.Class {
	case ClassEngine:
		it.done <- outcome{wr: WriteResult{OK: false, Message: "expired"}}
	case ClassManual:
		q.complete(ctx, it, StatusFailed, "expired")
	case ClassConfig:
		q.complete(ctx, it, StatusExpired, "expired")
	}
}

// complete reports the final outcome of a write and drops it from the queue.
func (q *Queue) complete(ctx context.Context, it *item, s Status, result string) {
	q.mu.Lock()
	q.removeLocked(it)
	q.mu.Unlock()
	if it.persisted {
		// A store error leaves the row pending; it is re-sent after a restart,
		// which is safe because every command sets an absolute value.
		_ = q.cs.CompleteCommand(ctx, it.cmd.ID, s, result)
	}
}

// requeue makes an item sendable again at t. A superseded item is dropped
// and declined instead, never retried.
func (q *Queue) requeue(ctx context.Context, it *item, t time.Time) {
	q.mu.Lock()
	if it.superseded {
		q.removeLocked(it)
		q.mu.Unlock()
		q.decline(ctx, []*item{it})
		return
	}
	it.inflight = false
	it.notBefore = t
	q.mu.Unlock()
}

func (q *Queue) execute(ctx context.Context, it *item) {
	c := it.cmd
	if c.Class == ClassRead {
		var o outcome
		if c.Kind == kindState {
			o.state, o.err = q.d.State(ctx)
		} else {
			o.settings, o.err = q.d.Settings(ctx)
		}
		q.lastCall = q.opt.Now()
		q.mu.Lock()
		q.removeLocked(it)
		q.mu.Unlock()
		it.done <- o
		return
	}

	var wr WriteResult
	var err error
	switch c.Kind {
	case KindPower:
		wr, err = q.d.SetPower(ctx, c.Value == "1")
	case KindMode:
		wr, err = q.d.SetMode(ctx, c.Value)
	case KindResetError:
		wr, err = q.d.ResetError(ctx)
	case KindQuiet, KindHeater:
		wr, err = q.d.SetSwitch(ctx, c.Kind, c.Value == "1")
	case KindSetting:
		v, convErr := strconv.Atoi(c.Value)
		if convErr == nil && c.Class == ClassConfig && q.opt.Limits != nil {
			convErr = q.opt.Limits(c.Key, v)
		}
		if convErr != nil {
			q.finishWrite(ctx, it, WriteResult{Message: convErr.Error()})
			return
		}
		wr, err = q.d.SetSetting(ctx, c.Key, v)
	default:
		q.finishWrite(ctx, it, WriteResult{Message: "unknown kind " + c.Kind})
		return
	}
	now := q.opt.Now()
	q.lastCall = now

	if err != nil {
		if ctx.Err() != nil {
			q.requeue(ctx, it, time.Time{}) // shutting down; stop() reports it
			return
		}
		// Transport error: the ESP is unreachable. Not a write retry; back off
		// (5 s doubling to 60 s) and keep trying until the command's TTL.
		it.outage = nextOutage(it.outage)
		q.requeue(ctx, it, now.Add(it.outage))
		return
	}
	if !wr.OK && (wr.Message == "timeout" || wr.Message == "no_slot") {
		if it.retries < len(q.opt.Backoffs) {
			d := q.opt.Backoffs[it.retries]
			it.retries++
			q.requeue(ctx, it, now.Add(d))
			return
		}
		if c.Class == ClassConfig {
			// Retries exhausted (and never reset): stays pending, tried again
			// by the outage loop until it expires. The backoff continues from
			// the last retry wait and keeps doubling up to once a minute.
			if n := len(q.opt.Backoffs); n > 0 && it.outage < q.opt.Backoffs[n-1] {
				it.outage = q.opt.Backoffs[n-1]
			}
			it.outage = nextOutage(it.outage)
			q.requeue(ctx, it, now.Add(it.outage))
			return
		}
	}
	q.finishWrite(ctx, it, wr)
}

func nextOutage(cur time.Duration) time.Duration {
	if cur <= 0 {
		return outageBackoffMin
	}
	return min(cur*2, outageBackoffMax)
}

// finishWrite delivers a final write result (ok, mismatch, exhausted retries,
// or a local rejection that never reached the ESP).
func (q *Queue) finishWrite(ctx context.Context, it *item, wr WriteResult) {
	if it.cmd.Class == ClassEngine {
		q.mu.Lock()
		q.removeLocked(it)
		q.mu.Unlock()
		it.done <- outcome{wr: wr}
		return
	}
	if wr.OK {
		q.complete(ctx, it, StatusApplied, "ok")
		if q.opt.OnApplied != nil {
			q.opt.OnApplied(it.cmd)
		}
		return
	}
	q.complete(ctx, it, StatusFailed, wr.Message)
}
