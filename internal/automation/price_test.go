package automation

import (
	"context"
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	"aquarea-control/internal/prices"
)

var fees = prices.Components{VATPercent: 24, Network: 9.57, Renewable: 1.04, SupplySecurity: 0.94, Excise: 0.26, Margin: 0}

func at(h, m int) time.Time { return time.Date(2026, 11, 18, h, m, 0, 0, tallinn) }

// slots builds 15-minute prices from 'from' on, EUR/MWh.
func slots(from time.Time, eur ...float64) []prices.Price {
	var ps []prices.Price
	for i, v := range eur {
		ps = append(ps, prices.Price{T: from.Add(time.Duration(i) * 15 * time.Minute), EURMWh: v})
	}
	return ps
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestPriceTableConsumerAndExchangePrice(t *testing.T) {
	tab := NewPriceTable(slots(at(22, 0), 100, 30), fees)
	v, ok := tab.At(at(22, 5), false)
	// 100 EUR/MWh = 10 c/kWh, with VAT 12.4, plus fees 9.57+1.04+0.94+0.26 = 11.81.
	if !ok || !near(v, 24.21) {
		t.Fatalf("total at 22:05 = %v %v, want 24.21", v, ok)
	}
	if v, ok := tab.At(at(22, 5), true); !ok || !near(v, 10) {
		t.Fatalf("exchange at 22:05 = %v %v, want 10 (no VAT)", v, ok)
	}
	if v, _ := tab.At(at(22, 20), true); !near(v, 3) {
		t.Fatalf("second slot exchange = %v, want 3", v)
	}
	if _, ok := tab.At(at(22, 30), false); ok {
		t.Fatal("22:30 is after the last known slot: want unknown")
	}
	if _, ok := tab.At(at(21, 59), false); ok {
		t.Fatal("21:59 is before the first slot: want unknown")
	}
	hourly := NewPriceTable([]prices.Price{{T: at(1, 0), EURMWh: 50}, {T: at(2, 0), EURMWh: 60}}, fees)
	if v, ok := hourly.At(at(1, 45), true); !ok || !near(v, 5) {
		t.Fatalf("hourly data: 01:45 = %v %v, want the 01:00 hour (5)", v, ok)
	}
}

func TestPriceConditionParseAndEval(t *testing.T) {
	tab := NewPriceTable(slots(at(22, 0), 40, 50, 60), fees) // totals 16.77, 18.01, 19.25
	s := func(tm time.Time) Snapshot { return Snapshot{Now: tm, Loc: tallinn, Price: tab.At} }
	cases := []struct {
		js   string
		now  time.Time
		want Tri
	}{
		{`{"kind":"price","op":"at_most","value":18.01}`, at(22, 15), True}, // inclusive
		{`{"kind":"price","op":"at_most","value":18}`, at(22, 15), False},
		{`{"kind":"price","op":"at_least","value":19.25}`, at(22, 30), True}, // inclusive
		{`{"kind":"price","op":"at_least","value":19.25}`, at(22, 15), False},
		{`{"kind":"price","op":"at_most","value":5,"basis":"exchange"}`, at(22, 15), True},
		{`{"kind":"price","op":"at_most","value":5,"basis":"exchange"}`, at(22, 30), False},
		{`{"kind":"price","op":"at_most","value":100}`, at(23, 0), Unknown}, // no price for the slot
	}
	for _, c := range cases {
		if got := mustTree(t, c.js).Eval(s(c.now)); got != c.want {
			t.Errorf("%s at %s = %v, want %v", c.js, c.now.Format("15:04"), got, c.want)
		}
	}
	if got := mustTree(t, `{"kind":"price","op":"at_most","value":5}`).Eval(Snapshot{Now: at(22, 0)}); got != Unknown {
		t.Fatalf("no price lookup = %v, want unknown", got)
	}
	for _, bad := range []string{
		`{"kind":"price","op":"below","value":5}`,
		`{"kind":"price","op":"at_most"}`,
		`{"kind":"price","op":"at_most","value":1001}`,
		`{"kind":"price","op":"at_most","value":-101}`,
		`{"kind":"price","op":"at_most","value":5,"basis":"spot"}`,
	} {
		if _, err := ParseTree(json.RawMessage(bad)); err == nil {
			t.Errorf("%s: want an error", bad)
		}
	}
}

func TestNightCheapHeatingExample(t *testing.T) {
	// WHEN price ≤ 18 c/kWh AND 22:00–07:00.
	when := mustTree(t, `{"op":"all","children":[{"kind":"price","op":"at_most","value":18},{"kind":"time_between","from":"22:00","to":"07:00"}]}`)
	tab := NewPriceTable(slots(at(21, 30), 10, 10, 10, 10, 90, 10), fees) // 21:30..22:45; 22:30 expensive
	s := func(tm time.Time) Snapshot { return Snapshot{Now: tm, Loc: tallinn, Price: tab.At} }
	for tm, want := range map[time.Time]Tri{at(21, 45): False, at(22, 0): True, at(22, 30): False, at(22, 45): True} {
		if got := when.Eval(s(tm)); got != want {
			t.Errorf("%s: %v, want %v", tm.Format("15:04"), got, want)
		}
	}
	until, err := ParseUntil(json.RawMessage(`{"kind":"when_ends"}`), when)
	if err != nil {
		t.Fatal(err)
	}
	if until.Eval(s(at(22, 15))) != False || until.Eval(s(at(22, 30))) != True {
		t.Fatal("until WHEN no longer holds: want false while cheap at night, true when the price rises")
	}
	if until.Eval(s(at(23, 30))) != Unknown {
		t.Fatal("until with no price: want unknown (keep running, the safety limit applies)")
	}
}

func TestParseUntil(t *testing.T) {
	when := mustTree(t, `{"kind":"tank_temp","op":"below","value":40}`)
	if e, err := ParseUntil(json.RawMessage(`{"kind":"tank_temp","op":"above","value":50}`), when); err != nil || e == nil {
		t.Fatalf("an ordinary tree: %v", err)
	}
	if e, err := ParseUntil(nil, when); err != nil || e != nil {
		t.Fatalf("no until: %v %v, want nil nil", e, err)
	}
	if e, err := ParseUntil(json.RawMessage(`null`), when); err != nil || e != nil {
		t.Fatalf("null until: %v %v, want nil nil", e, err)
	}
	_, err := ParseUntil(json.RawMessage(`{"op":"any","children":[{"kind":"when_ends"}]}`), when)
	if err == nil || !strings.Contains(err.Error(), "when_ends") {
		t.Fatalf("when_ends inside a tree: %v, want an error naming it", err)
	}
	if _, err := ParseTree(json.RawMessage(`{"kind":"when_ends"}`)); err == nil {
		t.Fatal("when_ends is not a WHEN condition")
	}
}

func TestPriceCacheReloadsAfterTTL(t *testing.T) {
	loads := 0
	now := at(12, 0)
	c := NewPriceCache(func(ctx context.Context, from, to time.Time) ([]prices.Price, error) {
		loads++
		if !from.Before(now) || !to.After(now.Add(24*time.Hour)) {
			t.Errorf("window %v..%v does not cover now and the next day", from, to)
		}
		return slots(at(12, 0), 100), nil
	}, func(ctx context.Context) (prices.Components, error) { return fees, nil }, func() time.Time { return now })
	look := c.Lookup(context.Background())
	if v, ok := look(at(12, 5), true); !ok || !near(v, 10) {
		t.Fatalf("lookup = %v %v", v, ok)
	}
	c.Lookup(context.Background())
	if loads != 1 {
		t.Fatalf("loads %d within the TTL, want 1", loads)
	}
	now = now.Add(PriceCacheTTL + time.Second)
	c.Lookup(context.Background())
	if loads != 2 {
		t.Fatalf("loads %d after the TTL, want 2", loads)
	}
}

func TestPriceTableMissingQuarterIsUnknown(t *testing.T) {
	// 15-minute data with the 22:15 row missing: 22:15–22:30 has no price.
	tab := NewPriceTable([]prices.Price{{T: at(22, 0), EURMWh: 10}, {T: at(22, 30), EURMWh: 20}, {T: at(22, 45), EURMWh: 30}}, fees)
	if _, ok := tab.At(at(22, 20), true); ok {
		t.Fatal("22:20: the 22:15 row is missing, want unknown, not the 22:00 price")
	}
	if v, ok := tab.At(at(22, 10), true); !ok || !near(v, 1) {
		t.Fatalf("22:10 = %v %v, want 1", v, ok)
	}
	// Three missing quarters (22:15–22:45) inside 15-minute data are not an hourly slot either.
	tab = NewPriceTable([]prices.Price{{T: at(21, 45), EURMWh: 5}, {T: at(22, 0), EURMWh: 10}, {T: at(23, 0), EURMWh: 20}}, fees)
	if _, ok := tab.At(at(22, 30), true); ok {
		t.Fatal("22:30 inside 15-minute data with missing rows: want unknown")
	}
	// Hourly data keeps its hour, also for the last slot.
	hourly := NewPriceTable([]prices.Price{{T: at(1, 0), EURMWh: 50}, {T: at(2, 0), EURMWh: 60}}, fees)
	if v, ok := hourly.At(at(2, 45), true); !ok || !near(v, 6) {
		t.Fatalf("hourly last slot 02:45 = %v %v, want 6", v, ok)
	}
}
