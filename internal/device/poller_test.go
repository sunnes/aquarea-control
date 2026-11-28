package device

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

type fakeReader struct {
	mu          sync.Mutex
	st          State
	err         error
	tankSet     *int
	setErr      error
	stateCalls  int
	settingCall int
}

func (f *fakeReader) State(ctx context.Context) (State, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stateCalls++
	return f.st, f.err
}

func (f *fakeReader) Settings(ctx context.Context) ([]Setting, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.settingCall++
	if f.setErr != nil {
		return nil, f.setErr
	}
	return []Setting{{Key: "other", Value: intp(1)}, {Key: "tank_set", Value: f.tankSet}}, nil
}

func (f *fakeReader) set(st State, err error) {
	f.mu.Lock()
	f.st, f.err = st, err
	f.mu.Unlock()
}

type memSaver struct {
	mu      sync.Mutex
	states  []State
	events  []evt
	saveErr error
}

type evt struct {
	Kind, Msg string
	Data      map[string]any
}

func (m *memSaver) SaveState(ctx context.Context, st State) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.states = append(m.states, st)
	return m.saveErr
}

func (m *memSaver) LogEvent(ctx context.Context, kind, msg string, data map[string]any) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.events = append(m.events, evt{kind, msg, data})
	return nil
}

func (m *memSaver) kinds(kind string) []evt {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []evt
	for _, e := range m.events {
		if e.Kind == kind {
			out = append(out, e)
		}
	}
	return out
}

func intp(i int) *int { return &i }

type pclock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *pclock) Now() time.Time      { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *pclock) Add(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

func goodState(at time.Time) State {
	return State{At: at, Power: true, Mode: "heat", TankTemp: 45, Valid: true, TankAgeSeconds: 10}
}

func newTestPoller(f *fakeReader, s *memSaver, c *pclock) *Poller {
	return newPoller(f, s, time.Minute, c.Now)
}

func TestPollSavesStateAndNotifies(t *testing.T) {
	c := &pclock{t: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	f := &fakeReader{st: goodState(c.Now()), tankSet: intp(45)}
	s := &memSaver{}
	p := newTestPoller(f, s, c)
	var got []Obs
	p.OnTick(func(ctx context.Context, o Obs) { got = append(got, o) })
	p.poll(context.Background())
	if len(s.states) != 1 || s.states[0].TankSet == nil || *s.states[0].TankSet != 45 {
		t.Fatalf("saved %+v", s.states)
	}
	if len(got) != 1 || !got[0].Fresh || got[0].Unreachable || got[0].TankSet == nil || *got[0].TankSet != 45 || got[0].State.TankTemp != 45 {
		t.Fatalf("obs %+v", got)
	}
	if l := p.Latest(); !l.Fresh || l.State == nil {
		t.Fatalf("latest %+v", l)
	}
	if len(s.kinds("state_change")) != 0 {
		t.Fatal("no state_change on first poll")
	}
	// tank_set cached: not re-read within 10 minutes, re-read after
	c.Add(time.Minute)
	f.set(goodState(c.Now()), nil)
	p.poll(context.Background())
	if f.settingCall != 1 {
		t.Fatalf("settings calls %d", f.settingCall)
	}
	c.Add(11 * time.Minute)
	f.set(goodState(c.Now()), nil)
	f.setErr = errors.New("boom")
	p.poll(context.Background())
	if f.settingCall != 2 || p.Latest().TankSet == nil || *p.Latest().TankSet != 45 {
		t.Fatalf("calls %d latest %+v", f.settingCall, p.Latest())
	}
}

func TestObsStaleAfterFiveMinutes(t *testing.T) {
	c := &pclock{t: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	st0 := goodState(c.Now())
	st0.TankAgeSeconds = 0
	f := &fakeReader{st: st0}
	p := newTestPoller(f, &memSaver{}, c)
	p.poll(context.Background())
	c.Add(5 * time.Minute)
	if !p.Latest().Fresh {
		t.Fatal("exactly 5m is still fresh")
	}
	c.Add(time.Second)
	if p.Latest().Fresh {
		t.Fatal("should be stale")
	}
	// old tank register age
	f.set(State{At: c.Now(), Power: true, Mode: "heat", Valid: true, TankAgeSeconds: 301}, nil)
	p.poll(context.Background())
	if p.Latest().Fresh {
		t.Fatal("age 301 is not fresh")
	}
}

func TestUnreachableSetOnErrorAndClearedOnSuccess(t *testing.T) {
	c := &pclock{t: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	f := &fakeReader{st: goodState(c.Now())}
	s := &memSaver{}
	p := newTestPoller(f, s, c)
	var got []Obs
	p.OnTick(func(ctx context.Context, o Obs) { got = append(got, o) })
	p.poll(context.Background())
	f.set(State{}, errors.New("down"))
	c.Add(time.Minute)
	p.poll(context.Background())
	c.Add(time.Minute)
	p.poll(context.Background())
	l := p.Latest()
	if !l.Unreachable || l.Fresh || l.State == nil || l.State.TankTemp != 45 {
		t.Fatalf("%+v", l)
	}
	if len(got) != 3 || !got[2].Unreachable {
		t.Fatalf("ticks %+v", got)
	}
	if n := len(s.kinds("esp_unreachable")); n != 1 {
		t.Fatalf("unreachable events %d", n)
	}
	f.set(goodState(c.Now()), nil)
	c.Add(time.Minute)
	p.poll(context.Background())
	l = p.Latest()
	if l.Unreachable || !l.Fresh {
		t.Fatalf("%+v", l)
	}
	if len(s.kinds("esp_reachable")) != 1 || len(s.kinds("esp_unreachable")) != 1 {
		t.Fatalf("%+v", s.events)
	}
}

func TestModeOrPowerChangeLoggedAsEvent(t *testing.T) {
	c := &pclock{t: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	f := &fakeReader{st: goodState(c.Now())}
	s := &memSaver{}
	p := newTestPoller(f, s, c)
	p.poll(context.Background())
	st := goodState(c.Now())
	st.Power = false
	f.set(st, nil)
	p.poll(context.Background())
	st.Mode = "tank"
	f.set(st, nil)
	p.poll(context.Background())
	p.poll(context.Background())
	ev := s.kinds("state_change")
	if len(ev) != 2 {
		t.Fatalf("%+v", s.events)
	}
	if ev[0].Msg != "power on->off" || ev[0].Data["field"] != "power" {
		t.Fatalf("%+v", ev[0])
	}
	if ev[1].Msg != "mode heat->tank" || ev[1].Data["from"] != "heat" || ev[1].Data["to"] != "tank" || ev[1].Data["field"] != "mode" {
		t.Fatalf("%+v", ev[1])
	}
}

func TestInvalidTankReadingIsNotFresh(t *testing.T) {
	c := &pclock{t: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	f := &fakeReader{st: State{At: c.Now(), Power: true, Mode: "heat", TankTemp: 48, Valid: false, TankAgeSeconds: 1}}
	s := &memSaver{}
	p := newTestPoller(f, s, c)
	p.poll(context.Background())
	if l := p.Latest(); l.Fresh || l.Unreachable {
		t.Fatalf("%+v", l)
	}
	// an invalid reading does not count as previous state for state_change
	f.set(goodState(c.Now()), nil)
	p.poll(context.Background())
	if !p.Latest().Fresh || len(s.kinds("state_change")) != 0 {
		t.Fatalf("%+v", s.events)
	}
}

func TestRunPollsImmediatelyAndOnTickerAndSurvivesSaveError(t *testing.T) {
	f := &fakeReader{st: goodState(time.Now())}
	s := &memSaver{saveErr: errors.New("db down")}
	p := NewPoller(nil, s, 20*time.Millisecond, time.Now)
	p.r = f
	ticks := make(chan Obs, 100)
	p.OnTick(func(ctx context.Context, o Obs) { ticks <- o })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { p.Run(ctx); close(done) }()
	<-ticks
	<-ticks
	<-ticks
	cancel()
	<-done
}

func TestFreshUsesEffectiveAge(t *testing.T) {
	c := &pclock{t: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	f := &fakeReader{}
	p := newTestPoller(f, &memSaver{}, c)
	st := goodState(c.Now())
	st.TankAgeSeconds = 240
	f.set(st, nil)
	p.poll(context.Background())
	if !p.Latest().Fresh {
		t.Fatal("age 240 fresh at poll time")
	}
	c.Add(61 * time.Second)
	if p.Latest().Fresh {
		t.Fatal("age 240+61 must be stale")
	}
	cases := map[string]func(*State){
		"age -1":    func(s *State) { s.TankAgeSeconds = -1 },
		"zero At":   func(s *State) { s.At = time.Time{} },
		"future At": func(s *State) { s.At = c.Now().Add(time.Minute) },
	}
	for name, mod := range cases {
		s := goodState(c.Now())
		mod(&s)
		f.set(s, nil)
		p.poll(context.Background())
		if p.Latest().Fresh {
			t.Fatalf("%s must not be fresh", name)
		}
	}
}

type blockReader struct{ fakeReader }

func (b *blockReader) State(ctx context.Context) (State, error) {
	<-ctx.Done()
	return State{}, ctx.Err()
}

func TestShutdownIsNotAnOutage(t *testing.T) {
	c := &pclock{t: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	s := &memSaver{}
	p := newPoller(&blockReader{}, s, time.Minute, c.Now)
	calls := 0
	p.OnTick(func(context.Context, Obs) { calls++ })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { p.poll(ctx); close(done) }()
	cancel()
	<-done
	if len(s.events) != 0 || calls != 0 || p.Latest().Unreachable {
		t.Fatalf("events %+v calls %d", s.events, calls)
	}
}

func TestTankSetRetryLimited(t *testing.T) {
	c := &pclock{t: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	f := &fakeReader{tankSet: nil}
	p := newTestPoller(f, &memSaver{}, c)
	for i := 0; i < 5; i++ {
		f.set(goodState(c.Now()), nil)
		p.poll(context.Background())
		c.Add(time.Minute)
	}
	if f.settingCall != 1 {
		t.Fatalf("settings calls %d", f.settingCall)
	}
	c.Add(10 * time.Minute)
	f.set(goodState(c.Now()), nil)
	p.poll(context.Background())
	if f.settingCall != 2 {
		t.Fatalf("settings calls %d", f.settingCall)
	}
}

func TestHandlerPanicIsolatedAndTankSetCopied(t *testing.T) {
	c := &pclock{t: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	f := &fakeReader{tankSet: intp(45)}
	p := newTestPoller(f, &memSaver{}, c)
	var got []Obs
	p.OnTick(func(ctx context.Context, o Obs) {
		if o.TankSet != nil {
			*o.TankSet = 99
		}
	})
	p.OnTick(func(context.Context, Obs) { panic("boom") })
	p.OnTick(func(ctx context.Context, o Obs) { got = append(got, o) })
	for i := 0; i < 2; i++ {
		f.set(goodState(c.Now()), nil)
		p.poll(context.Background())
		c.Add(time.Minute)
	}
	if len(got) != 2 {
		t.Fatalf("recorder ran %d times", len(got))
	}
	if p.Latest().TankSet == nil || *p.Latest().TankSet != 45 {
		t.Fatalf("cache aliased: %+v", p.Latest().TankSet)
	}
	if f.stateCalls != 2 {
		t.Fatal("polling must continue")
	}
}

func TestPollSoonReadsAgainAfterTheDelayAndCoalesces(t *testing.T) {
	f := &fakeReader{st: goodState(time.Now())}
	p := NewPoller(nil, &memSaver{}, time.Hour, time.Now)
	p.r = f
	ticks := make(chan Obs, 10)
	p.OnTick(func(ctx context.Context, o Obs) { ticks <- o })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go p.Run(ctx)
	<-ticks // the immediate poll
	start := time.Now()
	p.PollSoon(50*time.Millisecond, false)
	p.PollSoon(80*time.Millisecond, false) // a later change moves the extra read, never adds one
	select {
	case <-ticks:
	case <-time.After(2 * time.Second):
		t.Fatal("no extra poll after PollSoon")
	}
	if el := time.Since(start); el < 80*time.Millisecond {
		t.Fatalf("extra poll after %v, want ≥ 80ms (the last PollSoon)", el)
	}
	select {
	case <-ticks:
		t.Fatal("PollSoon twice gave two extra polls")
	case <-time.After(200 * time.Millisecond):
	}
}

func TestPollSoonCanRefreshTankSet(t *testing.T) {
	c := &pclock{t: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	f := &fakeReader{tankSet: intp(48)}
	p := newTestPoller(f, &memSaver{}, c)
	f.set(goodState(c.Now()), nil)
	p.poll(context.Background())
	p.PollSoon(time.Hour, true) // tank_set was just changed: the next poll re-reads it
	f.mu.Lock()
	f.tankSet = intp(52)
	f.mu.Unlock()
	p.poll(context.Background())
	if got := p.Latest().TankSet; got == nil || *got != 52 {
		t.Fatalf("tank set %v, want 52 re-read at once", got)
	}
}

// The engine compares task settings against this cache: the whole settings
// list, from the same read as tank_set (no extra ESP calls).
func TestPollerCachesAllSettings(t *testing.T) {
	c := &pclock{t: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	f := &fakeReader{tankSet: intp(48)}
	p := newTestPoller(f, &memSaver{}, c)
	f.set(goodState(c.Now()), nil)
	p.poll(context.Background())
	if got := p.Latest().Settings; len(got) != 2 || got["tank_set"] != 48 || got["other"] != 1 {
		t.Fatalf("settings %v", got)
	}
	// The cache is a copy.
	p.Latest().Settings["tank_set"] = 1
	if p.Latest().Settings["tank_set"] != 48 {
		t.Fatal("cache aliased")
	}
	c.Add(time.Minute)
	f.set(goodState(c.Now()), nil)
	p.poll(context.Background())
	if f.settingCall != 1 {
		t.Fatalf("settings re-read within 10 min: %d calls", f.settingCall)
	}
	p.PollSoon(time.Hour, true)
	f.mu.Lock()
	f.tankSet = intp(50)
	f.mu.Unlock()
	p.poll(context.Background())
	if f.settingCall != 2 || p.Latest().Settings["tank_set"] != 50 {
		t.Fatalf("forced refresh: calls %d settings %v", f.settingCall, p.Latest().Settings)
	}
}

// The refresh interval is a setting: changing it takes effect without a restart.
func TestPollerSetInterval(t *testing.T) {
	c := &pclock{t: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	f := &fakeReader{tankSet: intp(48)}
	f.set(goodState(c.Now()), nil)
	p := newTestPoller(f, &memSaver{}, c)
	p.SetInterval(time.Hour)
	if p.Interval() != time.Hour {
		t.Fatalf("interval %v", p.Interval())
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); p.Run(ctx) }()
	time.Sleep(50 * time.Millisecond)
	f.mu.Lock()
	first := f.stateCalls
	f.mu.Unlock()
	if first != 1 {
		t.Fatalf("polls before the change: %d, want 1 (the first poll only)", first)
	}
	p.SetInterval(10 * time.Millisecond)
	time.Sleep(150 * time.Millisecond)
	cancel()
	<-done
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stateCalls < 4 {
		t.Fatalf("polls after SetInterval(10ms): %d, want several", f.stateCalls)
	}
}
