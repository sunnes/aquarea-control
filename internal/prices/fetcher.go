package prices

import (
	"context"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"
)

const (
	// TickInterval is how often the fetcher checks whether prices are missing.
	TickInterval = 30 * time.Minute
	// publishHour is the local (Europe/Tallinn) hour after which tomorrow's
	// prices are expected.
	publishHour = 14
	// complete: a day counts as stored when its last hour has a slot.
	complete = time.Hour
)

// Source fetches prices (*Client satisfies it).
type Source interface {
	Fetch(ctx context.Context, from, to time.Time) ([]Price, error)
}

// Store keeps prices (*store.PG satisfies it).
type Store interface {
	SavePrices(ctx context.Context, area string, ps []Price) error
	PriceLatest(ctx context.Context, area string) (*time.Time, error)
}

// Fetcher keeps today's and tomorrow's prices in the store, on the owner's
// schedule. Older days are never fetched: the store keeps what was fetched,
// so its history is the days the service ran.
type Fetcher struct {
	st  Store
	src Source
	now func() time.Time
	loc *time.Location
	mu  sync.Mutex // serialises Run's rounds and Refresh

	// Owner settings (UseSettings); without them the schedule is ModeAuto
	// and src is used as is.
	settings SettingsStore
	defURL   func(provider string) string
	build    func(provider, url string) (Source, error)
	// srcID is the provider src was built for.
	srcID    string
	schedLoc *time.Location // zone of ModeTimes times
	reload   chan struct{}

	// due is the next ModeInterval/ModeTimes fetch; dueKey the schedule it
	// was computed for.
	due    time.Time
	dueKey string

	stMu   sync.Mutex
	status Status
}

// Status is what the fetcher did last and plans next.
type Status struct {
	// LastAt is when the last fetch of prices ended (zero: none yet).
	LastAt time.Time
	LastOK bool
	// LastError is the last fetch's error ("" when it worked).
	LastError string
	// LastSlots is how many price slots it saved.
	LastSlots int
	// LastKind: "scheduled" or "manual".
	LastKind string
	// LastSource is the provider ID the last fetch used.
	LastSource string
	// NextAt is the next planned check or fetch (zero: none, schedule off).
	NextAt time.Time
	// Mode is the schedule in force.
	Mode string
}

// UseSettings makes the fetcher read the owner's schedule and source URLs
// from st on every round; an empty URL uses defURL(provider), build makes the
// provider's source (Build, the registered plugins)
// and loc is the zone of daily times. Call before Run.
func (f *Fetcher) UseSettings(st SettingsStore, defURL func(provider string) string, build func(provider, url string) (Source, error), loc *time.Location) {
	if loc == nil {
		loc = time.UTC
	}
	f.settings, f.defURL, f.build, f.schedLoc = st, defURL, build, loc
}

// Reload makes Run pick up changed settings now.
func (f *Fetcher) Reload() {
	select {
	case f.reload <- struct{}{}:
	default:
	}
}

// Status returns the last fetch and the next planned one.
func (f *Fetcher) Status() Status {
	f.stMu.Lock()
	defer f.stMu.Unlock()
	return f.status
}

func (f *Fetcher) record(kind string, n int, err error) {
	f.stMu.Lock()
	defer f.stMu.Unlock()
	f.status.LastAt, f.status.LastKind, f.status.LastSlots, f.status.LastSource = f.now(), kind, n, f.srcID
	f.status.LastOK, f.status.LastError = err == nil, ""
	if err != nil {
		f.status.LastError = err.Error()
	}
}

func (f *Fetcher) plan(mode string, next time.Time) {
	f.stMu.Lock()
	defer f.stMu.Unlock()
	f.status.Mode, f.status.NextAt = mode, next
}

// current loads the owner's settings and points src at the chosen provider
// and URL.
func (f *Fetcher) current(ctx context.Context) Schedule {
	if f.settings == nil {
		return Schedule{Mode: ModeAuto}
	}
	set, err := f.settings.PriceFetchSettings(ctx)
	if err != nil {
		log.Printf("prices: settings: %v; keeping the last ones", err)
		if f.src != nil {
			return Schedule{Mode: f.Status().Mode}.Normalize()
		}
		set = FetchSettings{}
	}
	if f.build != nil {
		id := set.ProviderID()
		u := strings.TrimSpace(set.URL)
		if u == "" && f.defURL != nil {
			u = f.defURL(id)
		}
		if src, err := f.build(id, u); err != nil {
			log.Printf("prices: %v; keeping the last source", err)
		} else {
			f.src, f.srcID = src, id
		}
	}
	return set.Schedule.Normalize()
}

// NewFetcher builds a fetcher; days are cut in Europe/Tallinn (the market's
// publication time is given there).
func NewFetcher(st Store, src Source, now func() time.Time) *Fetcher {
	if now == nil {
		now = time.Now
	}
	loc, err := time.LoadLocation("Europe/Tallinn")
	if err != nil {
		loc = time.UTC
	}
	return &Fetcher{st: st, src: src, now: now, loc: loc, reload: make(chan struct{}, 1), schedLoc: time.UTC}
}

// Run works the schedule until ctx ends, waking early on Reload.
func (f *Fetcher) Run(ctx context.Context) {
	for {
		wait := f.step(ctx)
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		case <-f.reload:
			t.Stop()
		}
	}
}

// step is one round of Run: it works the schedule and returns how long to
// wait for the next round. With ModeOff nothing is fetched.
func (f *Fetcher) step(ctx context.Context) time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	sch := f.current(ctx)
	now := f.now()
	if sch.Mode == ModeOff {
		f.due, f.dueKey = time.Time{}, ""
		f.plan(sch.Mode, time.Time{})
		return 24 * time.Hour // a Reload wakes it
	}
	if sch.Mode == ModeAuto {
		f.due, f.dueKey = time.Time{}, ""
		f.Tick(ctx)
		f.plan(sch.Mode, now.Add(TickInterval))
		return TickInterval
	}
	key := fmt.Sprintf("%s|%d|%v", sch.Mode, sch.EveryMinutes, sch.Times)
	if key != f.dueKey || f.due.IsZero() {
		f.dueKey = key
		f.due = f.firstDue(sch, now)
	}
	if !now.Before(f.due) {
		day := f.today()
		n, err := f.fetchCount(ctx, day, day.AddDate(0, 0, 2))
		if err != nil {
			log.Printf("prices: scheduled fetch: %v", err)
		}
		f.record("scheduled", n, err)
		f.due = f.nextDue(sch, now)
	}
	f.plan(sch.Mode, f.due)
	// Wake at the due time, and at least every TickInterval (clock changes).
	return max(time.Second, min(f.due.Sub(now), TickInterval))
}

// firstDue is when a newly set schedule fetches first: an interval counts
// from the last fetch (now when there was none); times wait for the next one.
func (f *Fetcher) firstDue(sch Schedule, now time.Time) time.Time {
	if sch.Mode == ModeInterval {
		last := f.Status().LastAt
		if last.IsZero() {
			return now
		}
		return last.Add(time.Duration(sch.EveryMinutes) * time.Minute)
	}
	return nextTime(sch.Times, now, f.schedLoc)
}

func (f *Fetcher) nextDue(sch Schedule, now time.Time) time.Time {
	if sch.Mode == ModeInterval {
		return now.Add(time.Duration(sch.EveryMinutes) * time.Minute)
	}
	return nextTime(sch.Times, now, f.schedLoc)
}

func (f *Fetcher) today() time.Time {
	y, m, d := f.now().In(f.loc).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, f.loc)
}

// Tick fetches today and tomorrow when today is missing, or when tomorrow is
// missing after 14:00 Tallinn time. At most one request.
func (f *Fetcher) Tick(ctx context.Context) {
	day := f.today()
	tomorrow, after := day.AddDate(0, 0, 1), day.AddDate(0, 0, 2)
	latest, err := f.st.PriceLatest(ctx, Area)
	if err != nil {
		log.Printf("prices: latest: %v", err)
		return
	}
	needToday := latest == nil || latest.Before(tomorrow.Add(-complete))
	needTomorrow := latest == nil || latest.Before(after.Add(-complete))
	if !needToday && !(needTomorrow && f.now().In(f.loc).Hour() >= publishHour) {
		return
	}
	n, err := f.fetchCount(ctx, day, after)
	if err != nil {
		log.Printf("prices: fetch %s: %v", day.Format(time.DateOnly), err)
	}
	f.record("scheduled", n, err)
}

// fetchCount fetches and saves [from, to) and returns how many slots came.
func (f *Fetcher) fetchCount(ctx context.Context, from, to time.Time) (int, error) {
	ps, err := f.src.Fetch(ctx, from, to)
	if err != nil {
		return 0, err
	}
	return len(ps), f.st.SavePrices(ctx, Area, ps)
}

// Refresh fetches today and tomorrow now, whatever is stored (the owner's
// Refresh button), and returns how many slots were saved.
func (f *Fetcher) Refresh(ctx context.Context) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.current(ctx) // the owner's latest source URL
	day := f.today()
	n, err := f.fetchCount(ctx, day, day.AddDate(0, 0, 2))
	f.record("manual", n, err)
	return n, err
}
