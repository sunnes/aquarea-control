package automation

import (
	"testing"
	"time"
)

func tl(y int, mo time.Month, d, h, m int) time.Time { return time.Date(y, mo, d, h, m, 0, 0, tallinn) }

func TestExplainParts(t *testing.T) {
	zero := 0
	price := func(t time.Time, _ bool) (float64, bool) {
		if t.Before(tl(2026, 11, 20, 0, 15)) {
			return 29.13, true
		}
		return 25.0, true
	}
	night := tl(2026, 11, 19, 23, 41)
	withPrice := snap(night, nil, nil)
	withPrice.Price = price
	noPrice := snap(night, nil, nil)
	errSnap := snap(night, nil, nil)
	errSnap.LastErrorCode = &zero
	cases := []struct {
		name, js string
		s        Snapshot
		want     Part
	}{
		{"tank below", `{"kind":"tank_temp","op":"below","value":40}`, snap(night, f64(44), nil),
			Part{Kind: "tank_temp", Met: "false", Value: "44 °C", Needs: "< 40 °C", Gap: "4 °C too warm"}},
		{"tank above", `{"kind":"tank_temp","op":"above","value":44}`, snap(night, f64(39.5), nil),
			Part{Kind: "tank_temp", Met: "false", Value: "39.5 °C", Needs: "≥ 44 °C", Gap: "4.5 °C too cold"}},
		{"outdoor unknown", `{"kind":"outdoor_temp","op":"below","value":7}`, snap(night, nil, nil),
			Part{Kind: "outdoor_temp", Met: "unknown", Value: "no reading", Needs: "< 7 °C"}},
		{"price high", `{"kind":"price","op":"at_most","value":28}`, withPrice,
			Part{Kind: "price", Met: "false", Value: "29.13 c/kWh", Needs: "≤ 28 c/kWh", Gap: "1.13 c/kWh too high; next at 00:15"}},
		{"price unknown", `{"kind":"price","op":"at_most","value":28}`, noPrice,
			Part{Kind: "price", Met: "unknown", Value: "no price", Needs: "≤ 28 c/kWh"}},
		{"between", `{"kind":"time_between","from":"22:00","to":"07:00"}`, snap(tl(2026, 11, 19, 15, 26), nil, nil),
			Part{Kind: "time_between", Met: "false", Value: "15:26", Needs: "22:00–07:00", Gap: "opens in 6 h 34 min"}},
		{"time at", `{"kind":"time_at","time":"06:15"}`, snap(night, nil, nil),
			Part{Kind: "time_at", Met: "false", Value: "23:41", Needs: "06:15–06:20", Gap: "next in 6 h 34 min"}},
		{"weekday", `{"kind":"weekday","days":[1,2,3,4,5]}`, snap(tl(2026, 11, 21, 12, 0), nil, nil),
			Part{Kind: "weekday", Met: "false", Value: "Sat", Needs: "Mon, Tue, Wed, Thu, Fri", Gap: "not today"}},
		{"date", `{"kind":"date","date":"2026-11-25"}`, snap(tl(2026, 11, 20, 12, 0), nil, nil),
			Part{Kind: "date", Met: "false", Value: "2026-11-20", Needs: "2026-11-25", Gap: "in 5 days"}},
		{"error", `{"kind":"error","code":"H76","which":"last"}`, errSnap,
			Part{Kind: "error", Met: "false", Value: "last error: none", Needs: "H76"}},
	}
	for _, c := range cases {
		got := Explain(mustTree(t, c.js), c.s)
		if got.Kind != c.want.Kind || got.Met != c.want.Met || got.Value != c.want.Value || got.Needs != c.want.Needs || got.Gap != c.want.Gap || len(got.Children) != 0 {
			t.Errorf("%s:\n got %+v\nwant %+v", c.name, got, c.want)
		}
	}
}

func TestExplainBlocks(t *testing.T) {
	js := `{"op":"all","children":[{"kind":"tank_temp","op":"below","value":40},{"op":"not","children":[{"kind":"price","op":"at_most","value":28}]}]}`
	e := mustTree(t, js)
	s := snap(noon, f64(30), nil)
	s.Price = func(time.Time, bool) (float64, bool) { return 20, true }
	p := Explain(e, s)
	if p.Kind != "all" || p.Met != e.Eval(s).String() || len(p.Children) != 2 {
		t.Fatalf("all: %+v", p)
	}
	if c := p.Children[0]; c.Kind != "tank_temp" || c.Met != "true" || c.Gap != "" {
		t.Fatalf("first child: %+v", c)
	}
	n := p.Children[1]
	if n.Kind != "not" || n.Met != "false" || len(n.Children) != 1 || n.Children[0].Kind != "price" || n.Children[0].Met != "true" {
		t.Fatalf("not: %+v", n)
	}
	if p.Met != "false" {
		t.Fatalf("all met = %s", p.Met)
	}
}
