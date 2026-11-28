package api

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"aquarea-control/internal/prices"
	"aquarea-control/internal/store"
)

type fakePrices struct {
	mu         sync.Mutex
	ps         []prices.Price
	display    store.DisplaySettings
	components prices.Components
	fetch      prices.FetchSettings
}

func (f *fakePrices) PriceFetchSettings(context.Context) (prices.FetchSettings, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.fetch, nil
}

func (f *fakePrices) SavePriceFetchSettings(_ context.Context, s prices.FetchSettings) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fetch = s
	return nil
}

func (f *fakePrices) PriceComponents(context.Context) (prices.Components, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.components, nil
}

func (f *fakePrices) SavePriceComponents(_ context.Context, c prices.Components) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.components = c
	return nil
}

func (f *fakePrices) Prices(_ context.Context, _ string, from, to time.Time) ([]prices.Price, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []prices.Price
	for _, p := range f.ps {
		if !p.T.Before(from) && p.T.Before(to) {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].T.Before(out[j].T) })
	return out, nil
}

func (f *fakePrices) PriceDayNeighbours(_ context.Context, _ string, from, to time.Time) (prev, next *time.Time, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, p := range f.ps {
		t := p.T
		if t.Before(from) && (prev == nil || t.After(*prev)) {
			prev = &t
		}
		if !t.Before(to) && (next == nil || t.Before(*next)) {
			next = &t
		}
	}
	return prev, next, nil
}

func (f *fakePrices) Display(context.Context) (store.DisplaySettings, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.display, nil
}

func (f *fakePrices) SaveDisplay(_ context.Context, d store.DisplaySettings) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.display = d
	return nil
}

type pricesBody struct {
	Day      string    `json:"day"`
	Today    string    `json:"today"`
	Timezone string    `json:"timezone"`
	From     time.Time `json:"from"`
	To       time.Time `json:"to"`
	PrevDay  *string   `json:"prevDay"`
	NextDay  *string   `json:"nextDay"`
	Prices   []struct {
		T      time.Time `json:"t"`
		EURMWh float64   `json:"eurMwh"`
	} `json:"prices"`
}

func slots(from time.Time, n int) []prices.Price {
	var ps []prices.Price
	for i := 0; i < n; i++ {
		ps = append(ps, prices.Price{T: from.Add(time.Duration(i) * 15 * time.Minute), EURMWh: float64(i) - 3})
	}
	return ps
}

func TestPricesDay(t *testing.T) {
	e := newEnv(t, "/aquarea")
	c := e.login(t, "/aquarea")
	// 2026-11-15 and 2026-11-18 stored (UTC days); the env clock is 2026-11-16 12:00 UTC.
	e.prc.ps = append(slots(time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC), 96), slots(time.Date(2026, 11, 18, 0, 0, 0, 0, time.UTC), 96)...)
	w := e.do("GET", "/aquarea/api/prices?day=2026-11-18", "", withCookie(c))
	var b pricesBody
	decode(t, w, &b)
	if w.Code != 200 || b.Day != "2026-11-18" || b.Today != "2026-11-16" || b.Timezone != "UTC" || len(b.Prices) != 96 ||
		b.Prices[0].EURMWh != -3 || b.PrevDay == nil || *b.PrevDay != "2026-11-15" || b.NextDay != nil {
		t.Fatalf("%d %+v", w.Code, b)
	}
	// Default day = today: empty, neighbours on both sides.
	w = e.do("GET", "/aquarea/api/prices", "", withCookie(c))
	b = pricesBody{}
	decode(t, w, &b)
	if b.Day != "2026-11-16" || len(b.Prices) != 0 || b.PrevDay == nil || *b.PrevDay != "2026-11-15" || b.NextDay == nil || *b.NextDay != "2026-11-18" {
		t.Fatalf("today %+v", b)
	}
	if w := e.do("GET", "/aquarea/api/prices?day=18.11.2026", "", withCookie(c)); w.Code != 400 {
		t.Fatalf("bad day: %d", w.Code)
	}
	if w := e.do("GET", "/aquarea/api/prices", ""); w.Code != 401 {
		t.Fatalf("unauth: %d", w.Code)
	}
}

func TestPricesDayCutInTimezoneAcrossDST(t *testing.T) {
	e := newEnv(t, "/aquarea")
	loc, _ := time.LoadLocation("Europe/Tallinn")
	e.srv.loc = loc
	c := e.login(t, "/aquarea")
	// 2027-03-28 in Tallinn is 23 h: 2027-03-27T22:00Z .. 2027-03-28T21:00Z.
	e.prc.ps = slots(time.Date(2027, 3, 27, 20, 0, 0, 0, time.UTC), 30*4)
	w := e.do("GET", "/aquarea/api/prices?day=2027-03-28", "", withCookie(c))
	var b pricesBody
	decode(t, w, &b)
	if !b.From.Equal(time.Date(2027, 3, 27, 22, 0, 0, 0, time.UTC)) || !b.To.Equal(time.Date(2027, 3, 28, 21, 0, 0, 0, time.UTC)) {
		t.Fatalf("from/to = %v %v", b.From, b.To)
	}
	if len(b.Prices) != 92 || !b.Prices[0].T.Equal(time.Date(2027, 3, 27, 22, 0, 0, 0, time.UTC)) ||
		!b.Prices[91].T.Equal(time.Date(2027, 3, 28, 20, 45, 0, 0, time.UTC)) || b.PrevDay == nil || *b.PrevDay != "2027-03-27" {
		t.Fatalf("%d slots %+v", len(b.Prices), b)
	}
}

func TestDisplayConfig(t *testing.T) {
	e := newEnv(t, "/aquarea")
	c := e.login(t, "/aquarea")
	e.prc.display = store.DisplaySettings{ShowPrices: true}
	w := e.do("GET", "/aquarea/api/config/display", "", withCookie(c))
	if w.Code != 200 || w.Body.String() != "{\"showPrices\":true}\n" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w := e.do("PUT", "/aquarea/api/config/display", `{}`, withCookie(c)); w.Code != http.StatusBadRequest {
		t.Fatalf("missing field: %d", w.Code)
	}
	if w := e.do("PUT", "/aquarea/api/config/display", `{"showPrices":false}`, withCookie(c)); w.Code != 200 || e.prc.display.ShowPrices {
		t.Fatalf("%d %s %+v", w.Code, w.Body, e.prc.display)
	}
}

func TestPriceComponentsConfig(t *testing.T) {
	e := newEnv(t, "/aquarea")
	c := e.login(t, "/aquarea")
	e.prc.components = prices.DefaultComponents()
	w := e.do("GET", "/aquarea/api/config/prices", "", withCookie(c))
	if w.Code != 200 || w.Body.String() != `{"vatPercent":24,"network":9.57,"renewable":1.04,"supplySecurity":0.94,"excise":0.26,"margin":0}`+"\n" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	good := `{"vatPercent":24,"network":9.57,"renewable":1.04,"supplySecurity":0.94,"excise":0.26,"margin":1.2}`
	for name, body := range map[string]string{
		"missing":      `{"vatPercent":24}`,
		"negative":     strings.Replace(good, `"network":9.57`, `"network":-1`, 1),
		"vat too high": strings.Replace(good, `"vatPercent":24`, `"vatPercent":51`, 1),
		"fee too high": strings.Replace(good, `"excise":0.26`, `"excise":101`, 1),
	} {
		if w := e.do("PUT", "/aquarea/api/config/prices", body, withCookie(c)); w.Code != 400 {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	if w := e.do("PUT", "/aquarea/api/config/prices", good, withCookie(c)); w.Code != 200 || e.prc.components.Margin != 1.2 {
		t.Fatalf("%d %s %+v", w.Code, w.Body, e.prc.components)
	}
	// The day endpoint carries the rates the chart applies.
	w = e.do("GET", "/aquarea/api/prices?day=2026-11-16", "", withCookie(c))
	if !strings.Contains(w.Body.String(), `"components":{"vatPercent":24,"network":9.57,"renewable":1.04,"supplySecurity":0.94,"excise":0.26,"margin":1.2}`) {
		t.Fatalf("prices body %s", w.Body)
	}
}

type fakeRefresher struct {
	n     int
	err   error
	calls int
	// status and reloads serve the price fetch settings tests.
	status  prices.Status
	reloads int
}

func (f *fakeRefresher) Refresh(context.Context) (int, error) { f.calls++; return f.n, f.err }
func (f *fakeRefresher) Status() prices.Status                { return f.status }
func (f *fakeRefresher) Reload()                              { f.reloads++ }

func TestPricesRefresh(t *testing.T) {
	e := newEnv(t, "/aquarea")
	c := e.login(t, "/aquarea")
	if w := e.do("POST", "/aquarea/api/prices/refresh", "{}", withCookie(c)); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("no refresher: %d", w.Code)
	}
	r := &fakeRefresher{n: 192}
	e.srv.priceRefresh = r
	w := e.do("POST", "/aquarea/api/prices/refresh", "{}", withCookie(c))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"slots":192`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	// Again at once: refused, so the button cannot hammer the price API.
	if w := e.do("POST", "/aquarea/api/prices/refresh", "{}", withCookie(c)); w.Code != http.StatusTooManyRequests || r.calls != 1 {
		t.Fatalf("too soon: %d calls %d", w.Code, r.calls)
	}
	e.clk.Add(31 * time.Second)
	r.err = errors.New("nordpool: HTTP 500")
	if w := e.do("POST", "/aquarea/api/prices/refresh", "{}", withCookie(c)); w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), "HTTP 500") {
		t.Fatalf("failure: %d %s", w.Code, w.Body)
	}
}
