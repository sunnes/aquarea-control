package prices

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"sync"
	"testing"
	"time"
)

func TestClientFetchParsesEE(t *testing.T) {
	var gotStart, gotEnd string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotStart, gotEnd = r.URL.Query().Get("start"), r.URL.Query().Get("end")
		fmt.Fprint(w, `{"success":true,"data":{"ee":[{"timestamp":1794873600,"price":143.03},{"timestamp":1794874500,"price":-1.5}],"fi":[{"timestamp":1794873600,"price":1}]}}`)
	}))
	defer srv.Close()
	from := time.Date(2026, 11, 16, 22, 0, 0, 0, time.UTC)
	ps, err := NewClient(srv.URL, nil).Fetch(context.Background(), from, from.Add(48*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if gotStart != "2026-11-16T22:00:00.000Z" || gotEnd != "2026-11-18T21:59:59.999Z" {
		t.Fatalf("start/end = %s %s", gotStart, gotEnd)
	}
	if len(ps) != 2 || !ps[0].T.Equal(time.Unix(1794873600, 0)) || ps[0].EURMWh != 143.03 || ps[1].EURMWh != -1.5 {
		t.Fatalf("prices = %+v", ps)
	}
}

func TestClientFetchErrors(t *testing.T) {
	for name, h := range map[string]http.HandlerFunc{
		"not success": func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `{"success":false,"data":{}}`) },
		"500":         func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) },
		"garbage":     func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `<html>`) },
	} {
		srv := httptest.NewServer(h)
		_, err := NewClient(srv.URL, nil).Fetch(context.Background(), time.Now(), time.Now().Add(time.Hour))
		srv.Close()
		if err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

type memStore struct {
	mu sync.Mutex
	ps map[time.Time]float64
}

func (m *memStore) SavePrices(_ context.Context, _ string, ps []Price) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ps == nil {
		m.ps = map[time.Time]float64{}
	}
	for _, p := range ps {
		m.ps[p.T.UTC()] = p.EURMWh
	}
	return nil
}

func (m *memStore) bound(latest bool) *time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	var ts []time.Time
	for t := range m.ps {
		ts = append(ts, t)
	}
	if len(ts) == 0 {
		return nil
	}
	sort.Slice(ts, func(i, j int) bool { return ts[i].Before(ts[j]) })
	if latest {
		return &ts[len(ts)-1]
	}
	return &ts[0]
}

func (m *memStore) PriceLatest(context.Context, string) (*time.Time, error) {
	return m.bound(true), nil
}

type call struct{ from, to time.Time }

// fakeSource returns 15-minute slots for every requested range.
type fakeSource struct {
	calls  []call
	err    error
	failOn int // when > 0, the call with this number (1-based) fails
}

func (f *fakeSource) Fetch(_ context.Context, from, to time.Time) ([]Price, error) {
	f.calls = append(f.calls, call{from, to})
	if f.err != nil || len(f.calls) == f.failOn {
		return nil, errors.New("fetch failed")
	}
	var ps []Price
	for t := from; t.Before(to); t = t.Add(15 * time.Minute) {
		ps = append(ps, Price{T: t, EURMWh: 100})
	}
	return ps, nil
}

var tallinn, _ = time.LoadLocation("Europe/Tallinn")

func at(h, m int) time.Time { return time.Date(2026, 11, 17, h, m, 0, 0, tallinn) }

func TestTickFetchesTodayAndTomorrowWhenEmpty(t *testing.T) {
	st, src := &memStore{}, &fakeSource{}
	now := at(10, 0)
	f := NewFetcher(st, src, func() time.Time { return now })
	f.Tick(context.Background())
	if len(src.calls) != 1 || !src.calls[0].from.Equal(at(0, 0)) || !src.calls[0].to.Equal(at(0, 0).AddDate(0, 0, 2)) {
		t.Fatalf("calls = %+v", src.calls)
	}
	// Today is stored now; before 14:00 tomorrow is not asked for.
	src.calls = nil
	st.ps = nil
	_ = st.SavePrices(context.Background(), Area, mustRange(at(0, 0), at(0, 0).AddDate(0, 0, 1)))
	now = at(13, 59)
	f.Tick(context.Background())
	if len(src.calls) != 0 {
		t.Fatalf("before 14:00: calls = %+v", src.calls)
	}
	now = at(14, 1)
	f.Tick(context.Background())
	if len(src.calls) != 1 {
		t.Fatalf("after 14:00: calls = %+v", src.calls)
	}
	// Tomorrow stored: nothing more.
	f.Tick(context.Background())
	if len(src.calls) != 1 {
		t.Fatalf("tomorrow stored: calls = %+v", src.calls)
	}
}

func mustRange(from, to time.Time) []Price {
	var ps []Price
	for t := from; t.Before(to); t = t.Add(15 * time.Minute) {
		ps = append(ps, Price{T: t, EURMWh: 1})
	}
	return ps
}

func TestTickFetchErrorSavesNothing(t *testing.T) {
	st, src := &memStore{}, &fakeSource{err: errors.New("down")}
	f := NewFetcher(st, src, func() time.Time { return at(15, 0) })
	f.Tick(context.Background())
	if len(src.calls) != 1 || st.bound(true) != nil {
		t.Fatalf("calls %d stored %v", len(src.calls), st.bound(true))
	}
}

func TestStepFetchesOnlyTodayAndTomorrow(t *testing.T) {
	// A year-old store and an empty one: the first round asks for today and
	// tomorrow only, never older days.
	for _, st := range []*memStore{{}, func() *memStore {
		m := &memStore{}
		_ = m.SavePrices(context.Background(), Area, mustRange(at(0, 0).AddDate(-1, 0, 0), at(0, 0).AddDate(-1, 0, 1)))
		return m
	}()} {
		src := &fakeSource{}
		f := NewFetcher(st, src, func() time.Time { return at(15, 0) })
		f.step(context.Background())
		if len(src.calls) != 1 || !src.calls[0].from.Equal(at(0, 0)) || !src.calls[0].to.Equal(at(0, 0).AddDate(0, 0, 2)) {
			t.Fatalf("calls = %+v", src.calls)
		}
	}
}

func TestRefreshFetchesTodayAndTomorrowAlways(t *testing.T) {
	st, src := &memStore{}, &fakeSource{}
	_ = st.SavePrices(context.Background(), Area, mustRange(at(0, 0), at(0, 0).AddDate(0, 0, 2)))
	f := NewFetcher(st, src, func() time.Time { return at(10, 0) })
	n, err := f.Refresh(context.Background())
	if err != nil || n != 192 || len(src.calls) != 1 || !src.calls[0].from.Equal(at(0, 0)) || !src.calls[0].to.Equal(at(0, 0).AddDate(0, 0, 2)) {
		t.Fatalf("n %d err %v calls %+v", n, err, src.calls)
	}
	src.err = errors.New("down")
	if _, err := f.Refresh(context.Background()); err == nil {
		t.Fatal("error not returned")
	}
}
