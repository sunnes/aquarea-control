package automation

import (
	"encoding/json"
	"testing"
	"time"
)

var tallinn, _ = time.LoadLocation("Europe/Tallinn")

func f64(v float64) *float64 { return &v }

func snap(now time.Time, tank, outdoor *float64) Snapshot {
	return Snapshot{Now: now, Loc: tallinn, Fresh: true, Valid: true, TankTemp: tank, OutdoorTemp: outdoor}
}

func mustTree(t *testing.T, js string) Expr {
	t.Helper()
	e, err := ParseTree(json.RawMessage(js))
	if err != nil {
		t.Fatalf("ParseTree(%s): %v", js, err)
	}
	return e
}

// Wed 2026-11-18 12:00 Tallinn.
var noon = time.Date(2026, 11, 18, 12, 0, 0, 0, tallinn)

func TestKleene(t *testing.T) {
	T, F, U := `{"kind":"tank_temp","op":"below","value":50}`, `{"kind":"tank_temp","op":"below","value":10}`, `{"kind":"outdoor_temp","op":"below","value":0}`
	s := snap(noon, f64(40), nil) // outdoor unknown
	cases := []struct {
		js   string
		want Tri
	}{
		{`{"op":"all","children":[` + T + `,` + T + `]}`, True},
		{`{"op":"all","children":[` + T + `,` + F + `]}`, False},
		{`{"op":"all","children":[` + F + `,` + U + `]}`, False},
		{`{"op":"all","children":[` + T + `,` + U + `]}`, Unknown},
		{`{"op":"any","children":[` + F + `,` + T + `]}`, True},
		{`{"op":"any","children":[` + T + `,` + U + `]}`, True},
		{`{"op":"any","children":[` + F + `,` + U + `]}`, Unknown},
		{`{"op":"not","children":[` + T + `]}`, False},
		{`{"op":"not","children":[` + U + `]}`, Unknown},
		{T, True},
	}
	for _, c := range cases {
		if got := mustTree(t, c.js).Eval(s); got != c.want {
			t.Errorf("%s = %v, want %v", c.js, got, c.want)
		}
	}
}

func TestConditionKinds(t *testing.T) {
	at := func(h, m int) time.Time { return time.Date(2026, 11, 18, h, m, 0, 0, tallinn) }
	cases := []struct {
		js   string
		s    Snapshot
		want Tri
	}{
		{`{"kind":"time_at","time":"06:00"}`, snap(at(6, 0), nil, nil), True},
		{`{"kind":"time_at","time":"06:00"}`, snap(at(6, 4), nil, nil), True},
		{`{"kind":"time_at","time":"06:00"}`, snap(at(6, 5), nil, nil), False},
		{`{"kind":"time_at","time":"06:00"}`, snap(at(5, 59), nil, nil), False},
		{`{"kind":"time_between","from":"22:00","to":"06:00"}`, snap(at(23, 0), nil, nil), True},
		{`{"kind":"time_between","from":"22:00","to":"06:00"}`, snap(at(5, 59), nil, nil), True},
		{`{"kind":"time_between","from":"22:00","to":"06:00"}`, snap(at(6, 0), nil, nil), False},
		{`{"kind":"time_between","from":"08:00","to":"17:00"}`, snap(at(12, 0), nil, nil), True},
		{`{"kind":"weekday","days":[3]}`, snap(noon, nil, nil), True},
		{`{"kind":"weekday","days":[0,6]}`, snap(noon, nil, nil), False},
		{`{"kind":"date","date":"2026-11-18"}`, snap(noon, nil, nil), True},
		{`{"kind":"date","date":"2026-11-19"}`, snap(noon, nil, nil), False},
		{`{"kind":"tank_temp","op":"below","value":40}`, snap(noon, f64(39.9), nil), True},
		{`{"kind":"tank_temp","op":"below","value":40}`, snap(noon, f64(40), nil), False},
		{`{"kind":"tank_temp","op":"above","value":50}`, snap(noon, f64(50), nil), True},
		{`{"kind":"tank_temp","op":"above","value":50}`, snap(noon, nil, nil), Unknown},
		{`{"kind":"outdoor_temp","op":"below","value":-10}`, snap(noon, nil, f64(-12)), True},
		{`{"kind":"outdoor_temp","op":"above","value":-10}`, snap(noon, nil, f64(-12)), False},
	}
	for _, c := range cases {
		if got := mustTree(t, c.js).Eval(c.s); got != c.want {
			t.Errorf("%s at %s = %v, want %v", c.js, c.s.Now.Format("15:04"), got, c.want)
		}
	}
	// Temperatures are unknown when the reading is not current, tank also when invalid.
	s := snap(noon, f64(30), f64(-20))
	s.Fresh = false
	if got := mustTree(t, `{"kind":"outdoor_temp","op":"below","value":0}`).Eval(s); got != Unknown {
		t.Errorf("stale outdoor = %v", got)
	}
	s = snap(noon, f64(30), f64(-20))
	s.Valid = false
	if got := mustTree(t, `{"kind":"tank_temp","op":"below","value":40}`).Eval(s); got != Unknown {
		t.Errorf("invalid tank = %v", got)
	}
	if got := mustTree(t, `{"kind":"outdoor_temp","op":"below","value":0}`).Eval(s); got != True {
		t.Errorf("outdoor with invalid tank = %v", got)
	}
}

func TestTimeAtAcrossSpringForward(t *testing.T) {
	e := mustTree(t, `{"kind":"time_at","time":"03:30"}`)
	// 2027-03-28 Tallinn: 03:00 → 04:00; 03:30 is 04:30 that day.
	if got := e.Eval(snap(time.Date(2027, 3, 28, 4, 31, 0, 0, tallinn), nil, nil)); got != True {
		t.Fatalf("04:31 = %v", got)
	}
}

func TestParseTreeRejects(t *testing.T) {
	leaf := `{"kind":"tank_temp","op":"below","value":40}`
	deep := `{"op":"all","children":[{"op":"any","children":[{"op":"not","children":[{"op":"all","children":[` + leaf + `]}]}]}]}`
	for name, js := range map[string]string{
		"depth 4":       deep,
		"not two":       `{"op":"not","children":[` + leaf + `,` + leaf + `]}`,
		"empty all":     `{"op":"all","children":[]}`,
		"unknown op":    `{"op":"xor","children":[` + leaf + `]}`,
		"unknown kind":  `{"kind":"moon","phase":"full"}`,
		"bad time":      `{"kind":"time_at","time":"25:00"}`,
		"bad between":   `{"kind":"time_between","from":"22:00","to":"22:00"}`,
		"bad weekday":   `{"kind":"weekday","days":[7]}`,
		"no days":       `{"kind":"weekday","days":[]}`,
		"bad date":      `{"kind":"date","date":"18.11.2026"}`,
		"bad op":        `{"kind":"tank_temp","op":"equal","value":40}`,
		"tank range":    `{"kind":"tank_temp","op":"below","value":120}`,
		"outdoor range": `{"kind":"outdoor_temp","op":"below","value":-80}`,
		"not json":      `[`,
	} {
		if _, err := ParseTree(json.RawMessage(js)); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	ok := `{"op":"all","children":[{"op":"any","children":[{"op":"not","children":[` + leaf + `]}]}]}`
	if _, err := ParseTree(json.RawMessage(ok)); err != nil {
		t.Errorf("depth 3 rejected: %v", err)
	}
}

// Days of month: true on any of the listed days (1–31) of every month; a month
// without a listed day is simply skipped (no "last day" rule).
func TestMonthDays(t *testing.T) {
	day := func(y int, m time.Month, d int) Snapshot {
		return snap(time.Date(y, m, d, 12, 0, 0, 0, tallinn), nil, nil)
	}
	e := mustTree(t, `{"kind":"month_day","days":[10]}`)
	if e.Eval(day(2026, 11, 10)) != True || e.Eval(day(2026, 12, 10)) != True || e.Eval(day(2026, 11, 11)) != False {
		t.Fatal("day 10: true on the 10th of every month only")
	}
	r := mustTree(t, `{"kind":"month_day","days":[4,5,6,25]}`)
	for d, want := range map[int]Tri{3: False, 4: True, 5: True, 6: True, 7: False, 25: True} {
		if got := r.Eval(day(2026, 11, d)); got != want {
			t.Errorf("days 4-6,25 on the %d: %v, want %v", d, got, want)
		}
	}
	d31 := mustTree(t, `{"kind":"month_day","days":[31]}`)
	if d31.Eval(day(2026, 4, 30)) != False || d31.Eval(day(2026, 5, 31)) != True {
		t.Fatal("day 31: skipped in April, true on 31 May")
	}
	// The local day decides (Tallinn): 23:30 UTC on the 9th is the 10th there.
	if e.Eval(snap(time.Date(2026, 11, 9, 23, 30, 0, 0, time.UTC), nil, nil)) != True {
		t.Fatal("local day")
	}
	for _, bad := range []string{`{"kind":"month_day","days":[0]}`, `{"kind":"month_day","days":[32]}`, `{"kind":"month_day","days":[]}`,
		`{"kind":"month_day"}`, `{"kind":"month_day","days":[1.5]}`, `{"kind":"month_day","day":15}`} {
		if _, err := ParseTree(json.RawMessage(bad)); err == nil {
			t.Errorf("%s: want an error (days: 1 to 31, at least one)", bad)
		}
	}
	p := Explain(r, day(2026, 11, 14))
	if p.Kind != "month_day" || p.Met != "false" || p.Value != "14" || p.Needs != "days 4–6, 25" || p.Gap != "not today" {
		t.Fatalf("explain %+v", p)
	}
	if p := Explain(e, day(2026, 11, 10)); p.Needs != "day 10" || p.Met != "true" {
		t.Fatalf("explain one day %+v", p)
	}
}
