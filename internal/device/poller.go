package device

import (
	"context"
	"fmt"
	"log"
	"sync"
	"time"
)

const (
	staleAfter     = 5 * time.Minute
	maxTankAgeSecs = 300
	settingsMaxAge = 10 * time.Minute
)

// Saver persists polled states and records events (store.PG satisfies it).
type Saver interface {
	SaveState(ctx context.Context, st State) error
	LogEvent(ctx context.Context, kind, message string, data map[string]any) error
}

// Obs is one observation for the rule engine.
type Obs struct {
	// State is the last successfully read state, nil before the first success.
	State *State
	// Fresh is true only when the last poll succeeded, the reading is valid and recent.
	Fresh   bool
	TankSet *int
	// Settings is the last read settings list by key (nil before the first
	// read); the task engine compares task settings against it.
	Settings    map[string]int
	Unreachable bool
}

type reader interface {
	State(ctx context.Context) (State, error)
	Settings(ctx context.Context) ([]Setting, error)
}

// Poller reads the heat pump state at a fixed interval.
type Poller struct {
	r        reader
	st       Saver
	interval time.Duration
	now      func() time.Time

	handlers []func(context.Context, Obs)

	mu          sync.Mutex
	last        *State
	lastOK      bool
	unreachable bool
	tankSet     *int
	settings    map[string]int
	tankSetAt   time.Time // last successful settings read
	tankSetTry  time.Time // last attempt
	prevValid   *State    // previous VALID state, for state_change

	// The current error (register 20) as last seen, for error_appeared and
	// error_cleared events; errKnown is false until the first reading reports it.
	errRaw   int
	errKnown bool
	errSince time.Time

	kick  chan struct{} // an extra poll requested by PollSoon
	reset chan struct{} // the interval changed (SetInterval)
	soon  *time.Timer   // pending PollSoon timer
}

func NewPoller(q *Queue, st Saver, interval time.Duration, now func() time.Time) *Poller {
	return newPoller(q, st, interval, now)
}

func newPoller(r reader, st Saver, interval time.Duration, now func() time.Time) *Poller {
	if now == nil {
		now = time.Now
	}
	return &Poller{r: r, st: st, interval: interval, now: now, kick: make(chan struct{}, 1), reset: make(chan struct{}, 1)}
}

// PollSoon asks Run for one extra poll after d, so the effect of an applied
// change shows without waiting for the next interval. A later call moves the
// pending extra poll instead of adding one. refreshSettings makes that poll
// re-read the settings too (a setting was just written).
func (p *Poller) PollSoon(d time.Duration, refreshSettings bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if refreshSettings {
		p.tankSetAt, p.tankSetTry = time.Time{}, time.Time{}
	}
	if p.soon != nil {
		p.soon.Stop()
	}
	p.soon = time.AfterFunc(d, func() {
		select {
		case p.kick <- struct{}{}:
		default:
		}
	})
}

// OnTick registers a handler called after every poll, including failed ones.
// Register handlers before Run.
func (p *Poller) OnTick(h func(context.Context, Obs)) {
	p.mu.Lock()
	p.handlers = append(p.handlers, h)
	p.mu.Unlock()
}

func (p *Poller) obsLocked() Obs {
	o := Obs{Unreachable: p.unreachable}
	if p.tankSet != nil {
		v := *p.tankSet
		o.TankSet = &v
	}
	if p.settings != nil {
		o.Settings = make(map[string]int, len(p.settings))
		for k, v := range p.settings {
			o.Settings[k] = v
		}
	}
	if p.last != nil {
		c := *p.last
		o.State = &c
		since := p.now().Sub(c.At)
		o.Fresh = p.lastOK && !p.unreachable && c.Valid && !c.At.IsZero() &&
			since >= 0 && since <= staleAfter &&
			c.TankAgeSeconds >= 0 &&
			time.Duration(c.TankAgeSeconds)*time.Second+since <= maxTankAgeSecs*time.Second
	}
	return o
}

// Latest returns the last observation; Fresh is recomputed against the current time.
func (p *Poller) Latest() Obs {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.obsLocked()
}

func (p *Poller) event(ctx context.Context, kind, msg string, data map[string]any) {
	if err := p.st.LogEvent(ctx, kind, msg, data); err != nil {
		log.Printf("poller: log event %s: %v", kind, err)
	}
}

func (p *Poller) refreshTankSet(ctx context.Context) {
	p.mu.Lock()
	now := p.now()
	need := p.tankSet == nil || now.Sub(p.tankSetAt) > settingsMaxAge
	if need && !p.tankSetTry.IsZero() && now.Sub(p.tankSetTry) < settingsMaxAge {
		need = false
	}
	if need {
		p.tankSetTry = now
	}
	p.mu.Unlock()
	if !need {
		return
	}
	ss, err := p.r.Settings(ctx)
	if err != nil {
		log.Printf("poller: read settings: %v", err)
		return
	}
	all := map[string]int{}
	var tank *int
	for _, s := range ss {
		if s.Value == nil {
			continue
		}
		all[s.Key] = *s.Value
		if s.Key == "tank_set" {
			v := *s.Value
			tank = &v
		}
	}
	p.mu.Lock()
	p.settings, p.tankSetAt = all, p.now()
	if tank != nil {
		p.tankSet = tank
	}
	p.mu.Unlock()
}

func (p *Poller) poll(ctx context.Context) {
	st, err := p.r.State(ctx)
	if ctx.Err() != nil {
		return // shutdown is not an outage
	}
	if err != nil {
		p.mu.Lock()
		was := p.unreachable
		p.unreachable, p.lastOK = true, false
		p.mu.Unlock()
		if !was {
			p.event(ctx, "esp_unreachable", err.Error(), nil)
		}
		p.notify(ctx)
		return
	}
	p.refreshTankSet(ctx)

	p.mu.Lock()
	was := p.unreachable
	p.unreachable, p.lastOK = false, true
	if p.tankSet != nil {
		v := *p.tankSet
		st.TankSet = &v
	}
	prev := p.prevValid
	c := st
	p.last = &c
	if st.Valid {
		p.prevValid = &c
	}
	p.mu.Unlock()

	if was {
		p.event(ctx, "esp_reachable", "esp reachable again", nil)
	}
	p.trackError(ctx, st.ErrorCode)
	if st.Valid && prev != nil {
		if prev.Power != st.Power {
			f, t := onOff(prev.Power), onOff(st.Power)
			p.event(ctx, "state_change", fmt.Sprintf("power %s->%s", f, t), map[string]any{"from": f, "to": t, "field": "power"})
		}
		if prev.Mode != st.Mode {
			p.event(ctx, "state_change", fmt.Sprintf("mode %s->%s", prev.Mode, st.Mode), map[string]any{"from": prev.Mode, "to": st.Mode, "field": "mode"})
		}
		for _, sw := range []struct {
			name     string
			from, to *bool
		}{{KindQuiet, prev.Quiet, st.Quiet}, {KindHeater, prev.Heater, st.Heater}} {
			if sw.from != nil && sw.to != nil && *sw.from != *sw.to {
				f, t := onOff(*sw.from), onOff(*sw.to)
				p.event(ctx, "state_change", fmt.Sprintf("%s %s->%s", sw.name, f, t), map[string]any{"from": f, "to": t, "field": sw.name})
			}
		}
	}
	if err := p.st.SaveState(ctx, st); err != nil {
		log.Printf("poller: save state: %v", err)
	}
	p.notify(ctx)
}

// trackError logs a heat pump error appearing and clearing (any successful
// reading counts: H72 itself makes the tank reading invalid).
func (p *Poller) trackError(ctx context.Context, cur *int) {
	if cur == nil {
		return
	}
	p.mu.Lock()
	now := p.now()
	first, prev, since := !p.errKnown, p.errRaw, p.errSince
	p.errKnown = true
	if first || prev != *cur {
		p.errRaw, p.errSince = *cur, now
	}
	p.mu.Unlock()
	data := func(raw int) map[string]any {
		e, _ := ErrorByRaw(raw)
		return map[string]any{"raw": raw, "code": e.Code}
	}
	if first {
		if *cur != 0 {
			d := data(*cur)
			d["at_start"] = true
			p.event(ctx, "error_appeared", DescribeError(*cur)+" (present when the app started)", d)
		}
		return
	}
	if prev == *cur {
		return
	}
	if prev != 0 {
		d := data(prev)
		d["seconds"] = int(now.Sub(since).Seconds())
		p.event(ctx, "error_cleared", fmt.Sprintf("%s (after %s)", DescribeError(prev), lasted(now.Sub(since))), d)
	}
	if *cur != 0 {
		p.event(ctx, "error_appeared", DescribeError(*cur), data(*cur))
	}
}

// lasted formats how long an error lasted: "less than a minute", "3 min", "2 h 5 min".
func lasted(d time.Duration) string {
	m := int(d.Round(time.Minute) / time.Minute)
	switch {
	case d < time.Minute:
		return "less than a minute"
	case m < 60:
		return fmt.Sprintf("%d min", m)
	case m%60 == 0:
		return fmt.Sprintf("%d h", m/60)
	}
	return fmt.Sprintf("%d h %d min", m/60, m%60)
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

func (p *Poller) notify(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	p.mu.Lock()
	hs := append([]func(context.Context, Obs){}, p.handlers...)
	p.mu.Unlock()
	for _, h := range hs {
		p.call(ctx, h, p.Latest())
	}
}

func (p *Poller) call(ctx context.Context, h func(context.Context, Obs), o Obs) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("poller: tick handler panic: %v", r)
		}
	}()
	h(ctx, o)
}

// SetInterval changes how often Run polls; it takes effect at once (the
// next poll comes one new interval from now). Non-positive values are ignored.
func (p *Poller) SetInterval(d time.Duration) {
	if d <= 0 {
		return
	}
	p.mu.Lock()
	p.interval = d
	p.mu.Unlock()
	select {
	case p.reset <- struct{}{}:
	default:
	}
}

// Interval is how often Run polls.
func (p *Poller) Interval() time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.interval
}

// Run polls immediately, then every interval and when PollSoon asks, until ctx is cancelled.
func (p *Poller) Run(ctx context.Context) {
	t := time.NewTicker(p.Interval())
	defer t.Stop()
	p.poll(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			p.poll(ctx)
		case <-p.kick:
			p.poll(ctx)
		case <-p.reset:
			t.Reset(p.Interval())
		}
	}
}
