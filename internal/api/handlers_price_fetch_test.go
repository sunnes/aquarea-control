package api

import (
	"testing"
	"time"

	"aquarea-control/internal/prices"
)

func TestPriceFetchGetAndPut(t *testing.T) {
	e := newEnv(t, "/aquarea")
	c := e.login(t, "/aquarea")
	e.srv.priceDefURL = func(id string) string {
		if id == "elering" {
			return "https://el.example/api"
		}
		return "https://np.example/api"
	}
	const p = "/aquarea/api/config/price-fetch"

	var got priceFetchJSON
	w := e.do("GET", p, "", withCookie(c))
	decode(t, w, &got)
	if w.Code != 200 || got.Enabled || got.Schedule.Mode != prices.ModeAuto || got.DefaultURL != "https://el.example/api" || got.Provider != "elering" ||
		len(got.Providers) != 2 || got.Providers[1].ID != "nordpool" || got.Providers[1].DefaultURL != "https://np.example/api" || got.Timezone != "UTC" {
		t.Fatalf("%d %+v", w.Code, got)
	}

	r := &fakeRefresher{status: prices.Status{LastAt: e.clk.Now(), LastOK: true, LastSlots: 192, LastKind: "scheduled", NextAt: e.clk.Now().Add(time.Hour)}}
	e.srv.priceRefresh = r
	for _, body := range []string{
		`{}`,
		`{"schedule":{"mode":"auto"}}`,
		`{"schedule":{"mode":"auto"},"sources":{"eleringUrl":""}}`,
		`{"schedule":{"mode":"weekly"},"url":""}`,
		`{"schedule":{"mode":"interval","everyMinutes":45},"url":""}`,
		`{"schedule":{"mode":"times","times":["25:00"]},"url":""}`,
		`{"schedule":{"mode":"times","times":[]},"url":""}`,
		`{"schedule":{"mode":"auto"},"url":"ftp://x.example"}`,
		`{"schedule":{"mode":"auto"},"url":"https://u:p@x.example"}`,
		`{"schedule":{"mode":"auto"},"url":"","x":1}`,
		`{"schedule":{"mode":"auto"},"provider":"entsoe","url":""}`,
	} {
		if w := e.do("PUT", p, body, withCookie(c)); w.Code != 400 {
			t.Errorf("%s: %d %s", body, w.Code, w.Body)
		}
	}
	w = e.do("PUT", p, `{"schedule":{"mode":"times","times":["14:15","06:00"]},"url":" https://mirror.example/price "}`, withCookie(c))
	got = priceFetchJSON{}
	decode(t, w, &got)
	if w.Code != 200 || !got.Enabled || got.Schedule.Mode != prices.ModeTimes || len(got.Schedule.Times) != 2 || got.Schedule.Times[0] != "06:00" {
		t.Fatalf("%d %+v", w.Code, got)
	}
	if e.prc.fetch.URL != "https://mirror.example/price" || r.reloads != 1 {
		t.Fatalf("stored %+v reloads %d", e.prc.fetch, r.reloads)
	}
	if got.Status.LastAt == nil || !got.Status.LastOK || got.Status.LastSlots != 192 || got.Status.NextAt == nil {
		t.Fatalf("status %+v", got.Status)
	}
	if n := len(e.rule.events); n == 0 || e.rule.events[n-1].Kind != "price_fetch_changed" {
		t.Fatalf("events %+v", e.rule.events)
	}
	for _, body := range []string{
		`{"schedule":{"mode":"interval","everyMinutes":60},"url":""}`,
		`{"schedule":{"mode":"off"},"url":""}`,
	} {
		if w := e.do("PUT", p, body, withCookie(c)); w.Code != 200 {
			t.Fatalf("%s: %d %s", body, w.Code, w.Body)
		}
	}
	if e.prc.fetch.Schedule.Mode != prices.ModeOff || e.prc.fetch.Schedule.EveryMinutes != 0 {
		t.Fatalf("stored %+v", e.prc.fetch)
	}
	// Switching to the Nord Pool plugin: stored, and its default URL shown.
	got = priceFetchJSON{}
	w = e.do("PUT", p, `{"schedule":{"mode":"auto"},"provider":"nordpool","url":""}`, withCookie(c))
	decode(t, w, &got)
	if w.Code != 200 || got.Provider != "nordpool" || got.DefaultURL != "https://np.example/api" || e.prc.fetch.Provider != "nordpool" {
		t.Fatalf("switch: %d %+v stored %+v", w.Code, got, e.prc.fetch)
	}
	if w := e.do("GET", p, ""); w.Code != 401 {
		t.Fatalf("unauthenticated: %d", w.Code)
	}
}
