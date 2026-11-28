package prices

import (
	"context"
	"sync"
	"testing"
	"time"
)

type fakeSettings struct {
	mu  sync.Mutex
	set FetchSettings
}

func (f *fakeSettings) PriceFetchSettings(context.Context) (FetchSettings, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.set, nil
}

func TestScheduleValidate(t *testing.T) {
	good := []Schedule{{}, {Mode: ModeOff}, {Mode: ModeInterval, EveryMinutes: 60}, {Mode: ModeTimes, Times: []string{"14:15", "00:05"}}}
	for _, s := range good {
		if err := s.Normalize().Validate(); err != nil {
			t.Errorf("%+v: %v", s, err)
		}
	}
	bad := []Schedule{{Mode: "x"}, {Mode: ModeInterval}, {Mode: ModeInterval, EveryMinutes: 45}, {Mode: ModeTimes},
		{Mode: ModeTimes, Times: []string{"24:00"}}, {Mode: ModeTimes, Times: []string{"9:00"}}, {Mode: ModeTimes, Times: []string{"10:00", "10:00"}},
		{Mode: ModeTimes, Times: []string{"00:00", "01:00", "02:00", "03:00", "04:00", "05:00", "06:00", "07:00", "08:00"}}}
	for _, s := range bad {
		if err := s.Normalize().Validate(); err == nil {
			t.Errorf("%+v: no error", s)
		}
	}
	if s := (Schedule{Mode: ModeTimes, EveryMinutes: 15, Times: []string{"14:00", "01:00"}}).Normalize(); s.EveryMinutes != 0 || s.Times[0] != "01:00" {
		t.Errorf("normalize = %+v", s)
	}
}

func TestValidateURL(t *testing.T) {
	for _, u := range []string{"", "https://a.example/api?x=1", "http://b.example/p"} {
		if err := ValidateURL(u); err != nil {
			t.Errorf("%q: %v", u, err)
		}
	}
	for _, u := range []string{"ftp://a.example/", "a.example/api", "https://", "https://u:p@a.example/", "javascript:alert(1)", "https://a.example/#x"} {
		if err := ValidateURL(u); err == nil {
			t.Errorf("%q: no error", u)
		}
	}
}

func TestNextTime(t *testing.T) {
	times := []string{"06:00", "14:15"}
	cases := []struct{ now, want time.Time }{
		{at(5, 0), at(6, 0)},
		{at(6, 0), at(14, 15)}, // strictly after
		{at(20, 0), at(6, 0).AddDate(0, 0, 1)},
	}
	for _, c := range cases {
		if got := nextTime(times, c.now, tallinn); !got.Equal(c.want) {
			t.Errorf("after %v: %v, want %v", c.now, got, c.want)
		}
	}
}

// harness: a fetcher with a settable clock and settings.
func schedHarness(t *testing.T, sch Schedule) (*Fetcher, *fakeSource, *fakeSettings, *time.Time) {
	t.Helper()
	st, src := &memStore{}, &fakeSource{}
	now := at(10, 0)
	f := NewFetcher(st, src, func() time.Time { return now })
	set := &fakeSettings{set: FetchSettings{Schedule: sch}}
	f.UseSettings(set, func(string) string { return "https://default.example" }, func(string, string) (Source, error) { return src, nil }, tallinn)
	return f, src, set, &now
}

func TestStepInterval(t *testing.T) {
	f, src, _, now := schedHarness(t, Schedule{Mode: ModeInterval, EveryMinutes: 60})
	ctx := context.Background()
	if w := f.step(ctx); len(src.calls) != 1 || w != 30*time.Minute {
		t.Fatalf("first: %d calls, wait %v", len(src.calls), w)
	}
	if st := f.Status(); !st.LastOK || st.LastKind != "scheduled" || st.LastSlots != 192 || !st.NextAt.Equal(at(11, 0)) || st.Mode != ModeInterval {
		t.Fatalf("status %+v", st)
	}
	*now = at(10, 30)
	f.step(ctx)
	if len(src.calls) != 1 {
		t.Fatalf("fetched early: %d", len(src.calls))
	}
	*now = at(11, 0)
	f.step(ctx)
	if len(src.calls) != 2 || !src.calls[1].from.Equal(time.Date(2026, 11, 17, 0, 0, 0, 0, tallinn)) {
		t.Fatalf("calls %+v", src.calls)
	}
}

func TestStepTimesAndOff(t *testing.T) {
	f, src, set, now := schedHarness(t, Schedule{Mode: ModeTimes, Times: []string{"14:15"}})
	ctx := context.Background()
	f.step(ctx)
	if len(src.calls) != 0 || !f.Status().NextAt.Equal(at(14, 15)) {
		t.Fatalf("calls %d next %v", len(src.calls), f.Status().NextAt)
	}
	*now = at(14, 15)
	f.step(ctx)
	if len(src.calls) != 1 || !f.Status().NextAt.Equal(at(14, 15).AddDate(0, 0, 1)) {
		t.Fatalf("calls %d next %v", len(src.calls), f.Status().NextAt)
	}
	set.mu.Lock()
	set.set.Schedule = Schedule{Mode: ModeOff}
	set.mu.Unlock()
	*now = at(14, 15).AddDate(0, 0, 1)
	f.step(ctx)
	if len(src.calls) != 1 || !f.Status().NextAt.IsZero() || f.Status().Mode != ModeOff {
		t.Fatalf("off: calls %d status %+v", len(src.calls), f.Status())
	}
}

func TestOffFetchesNothingAndRefreshStillWorks(t *testing.T) {
	f, src, _, _ := schedHarness(t, Schedule{Mode: ModeOff})
	f.step(context.Background())
	if len(src.calls) != 0 {
		t.Fatalf("fetched while off: %d", len(src.calls))
	}
	if n, err := f.Refresh(context.Background()); err != nil || n != 192 || f.Status().LastKind != "manual" {
		t.Fatalf("refresh %d %v %+v", n, err, f.Status())
	}
}

func TestSettingsProviderAndURLReachTheSource(t *testing.T) {
	st := &memStore{}
	now := at(10, 0)
	var got []string
	set := &fakeSettings{}
	f := NewFetcher(st, nil, func() time.Time { return now })
	defs := map[string]string{"elering": "https://el-default.example", "nordpool": "https://np-default.example"}
	f.UseSettings(set, func(id string) string { return defs[id] },
		func(id, u string) (Source, error) { got = append(got, id+" "+u); return &fakeSource{}, nil }, tallinn)
	refresh := func(fs FetchSettings) {
		t.Helper()
		set.mu.Lock()
		set.set = fs
		set.mu.Unlock()
		if _, err := f.Refresh(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	refresh(FetchSettings{})
	refresh(FetchSettings{URL: " https://mirror.example/price "})
	refresh(FetchSettings{Provider: "nordpool"})
	want := []string{"elering https://el-default.example", "elering https://mirror.example/price", "nordpool https://np-default.example"}
	if len(got) != 3 || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("built %q", got)
	}
	if f.Status().LastSource != "nordpool" {
		t.Fatalf("last source %q", f.Status().LastSource)
	}
}

func TestProvidersRegistered(t *testing.T) {
	ps := Providers()
	if len(ps) != 2 || ps[0].ID != "elering" || ps[1].ID != "nordpool" {
		t.Fatalf("providers %+v", ps)
	}
	for _, p := range ps {
		if p.Name == "" || p.Note == "" || p.DefaultURL == "" || p.New == nil {
			t.Errorf("incomplete %+v", p)
		}
	}
	if p, ok := ProviderByID(""); !ok || p.ID != DefaultProvider {
		t.Fatalf("default = %+v", p)
	}
	if _, err := Build("nope", "https://x.example"); err == nil {
		t.Fatal("unknown provider built")
	}
	if src, err := Build("nordpool", "https://x.example"); err != nil || src == nil {
		t.Fatalf("nordpool: %v", err)
	}
	defer func() {
		if recover() == nil {
			t.Fatal("duplicate registration accepted")
		}
	}()
	Register(Provider{ID: "elering"})
}
