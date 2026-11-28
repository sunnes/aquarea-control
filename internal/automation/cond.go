// Package automation is the task engine: tasks made of a condition tree
// (WHEN), actions (DO), an optional end tree (UNTIL) with a safety limit,
// and what to do afterwards (THEN). Condition and action kinds are
// registered by name, so new kinds plug in without touching the engine.
package automation

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Tri is a three-valued truth: a condition on a reading that is not current
// is Unknown, and blocks combine with Kleene logic.
type Tri int8

const (
	False Tri = iota
	True
	Unknown
)

func (t Tri) String() string {
	switch t {
	case False:
		return "false"
	case True:
		return "true"
	}
	return "unknown"
}

// Snapshot is what conditions are evaluated against.
type Snapshot struct {
	Now time.Time
	Loc *time.Location
	// Fresh: the last poll succeeded and the reading is recent.
	Fresh bool
	// Valid: the tank reading is usable (no tank sensor error).
	Valid       bool
	Power       *bool
	Mode        string
	TankTemp    *float64
	OutdoorTemp *float64
	// Price looks up the electricity price; nil: every price is unknown.
	Price PriceLookup
	// ErrorCode is the heat pump's current error (register 20, 0 = none);
	// nil when not known (ESP unreachable, or not reported).
	ErrorCode *int
	// LastErrorCode is the last error (register 24, stays after the fault is
	// gone); nil when not known.
	LastErrorCode *int
}

func (s Snapshot) local() time.Time {
	if s.Loc == nil {
		return s.Now.UTC()
	}
	return s.Now.In(s.Loc)
}

// Expr is a parsed condition tree or leaf.
type Expr interface {
	Eval(Snapshot) Tri
}

// MaxDepth is the deepest block nesting allowed.
const MaxDepth = 3

var conditions = map[string]func(json.RawMessage) (Expr, error){}

// RegisterCondition adds a condition kind; parse validates and builds it.
func RegisterCondition(kind string, parse func(json.RawMessage) (Expr, error)) {
	conditions[kind] = parse
}

// ParseTree parses and validates a condition tree.
func ParseTree(raw json.RawMessage) (Expr, error) {
	return parseNode(raw, 0)
}

type node struct {
	Op       string            `json:"op"`
	Kind     string            `json:"kind"`
	Children []json.RawMessage `json:"children"`
}

func parseNode(raw json.RawMessage, depth int) (Expr, error) {
	var n node
	if err := json.Unmarshal(raw, &n); err != nil {
		return nil, fmt.Errorf("condition: %w", err)
	}
	if n.Kind == WhenEnds {
		return nil, errors.New("when_ends (until WHEN no longer holds) is only allowed as the whole UNTIL")
	}
	if n.Kind != "" {
		parse, ok := conditions[n.Kind]
		if !ok {
			return nil, fmt.Errorf("unknown condition %q", n.Kind)
		}
		return parse(raw)
	}
	if depth >= MaxDepth {
		return nil, fmt.Errorf("blocks may be nested at most %d deep", MaxDepth)
	}
	var kids []Expr
	for _, c := range n.Children {
		e, err := parseNode(c, depth+1)
		if err != nil {
			return nil, err
		}
		kids = append(kids, e)
	}
	switch n.Op {
	case "all", "any":
		if len(kids) == 0 {
			return nil, fmt.Errorf("an %s block needs at least one condition", n.Op)
		}
		if n.Op == "all" {
			return allExpr(kids), nil
		}
		return anyExpr(kids), nil
	case "not":
		if len(kids) != 1 {
			return nil, errors.New("a not block takes exactly one condition or block")
		}
		return notExpr{kids[0]}, nil
	}
	return nil, fmt.Errorf("unknown block %q (all, any or not)", n.Op)
}

type allExpr []Expr
type anyExpr []Expr
type notExpr struct{ e Expr }

func (a allExpr) Eval(s Snapshot) Tri {
	out := True
	for _, e := range a {
		switch e.Eval(s) {
		case False:
			return False
		case Unknown:
			out = Unknown
		}
	}
	return out
}

func (a anyExpr) Eval(s Snapshot) Tri {
	out := False
	for _, e := range a {
		switch e.Eval(s) {
		case True:
			return True
		case Unknown:
			out = Unknown
		}
	}
	return out
}

func (n notExpr) Eval(s Snapshot) Tri {
	switch n.e.Eval(s) {
	case True:
		return False
	case False:
		return True
	}
	return Unknown
}

func tri(b bool) Tri {
	if b {
		return True
	}
	return False
}

// --- kinds ---

func init() {
	RegisterCondition("time_at", parseTimeAt)
	RegisterCondition("time_between", parseTimeBetween)
	RegisterCondition("weekday", parseWeekday)
	RegisterCondition("date", parseDate)
	RegisterCondition("month_day", parseMonthDay)
	RegisterCondition("tank_temp", tempParser("tank_temp", 0, 90, func(s Snapshot) *float64 {
		if !s.Valid {
			return nil
		}
		return s.TankTemp
	}))
	RegisterCondition("outdoor_temp", tempParser("outdoor_temp", -60, 60, func(s Snapshot) *float64 { return s.OutdoorTemp }))
}

// ParseClock parses "HH:MM" (00:00–23:59).
func ParseClock(v string) (h, m int, err error) {
	digit := func(i int) bool { return v[i] >= '0' && v[i] <= '9' }
	if len(v) != 5 || v[2] != ':' || !digit(0) || !digit(1) || !digit(3) || !digit(4) {
		return 0, 0, fmt.Errorf("time %q: want HH:MM", v)
	}
	h, m = int(v[0]-'0')*10+int(v[1]-'0'), int(v[3]-'0')*10+int(v[4]-'0')
	if h > 23 || m > 59 {
		return 0, 0, fmt.Errorf("time %q: want HH:MM between 00:00 and 23:59", v)
	}
	return h, m, nil
}

// AtWindow is how long a "time at" condition stays true, so a short restart
// at that minute does not lose the run (edge triggering fires it once).
const AtWindow = 5 * time.Minute

type timeAt struct{ h, m int }

func parseTimeAt(raw json.RawMessage) (Expr, error) {
	var v struct {
		Time string `json:"time"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, err
	}
	h, m, err := ParseClock(v.Time)
	if err != nil {
		return nil, err
	}
	return timeAt{h, m}, nil
}

func (t timeAt) on(day time.Time) time.Time {
	return time.Date(day.Year(), day.Month(), day.Day(), t.h, t.m, 0, 0, day.Location())
}

func (t timeAt) Eval(s Snapshot) Tri {
	l := s.local()
	for _, d := range []int{0, -1} { // a window that started yesterday before midnight
		start := t.on(time.Date(l.Year(), l.Month(), l.Day()+d, 12, 0, 0, 0, l.Location()))
		if !s.Now.Before(start) && s.Now.Before(start.Add(AtWindow)) {
			return True
		}
	}
	return False
}

type timeBetween struct{ from, to int } // minutes of the day

func parseTimeBetween(raw json.RawMessage) (Expr, error) {
	var v struct {
		From string `json:"from"`
		To   string `json:"to"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, err
	}
	fh, fm, err := ParseClock(v.From)
	if err != nil {
		return nil, err
	}
	th, tm, err := ParseClock(v.To)
	if err != nil {
		return nil, err
	}
	b := timeBetween{fh*60 + fm, th*60 + tm}
	if b.from == b.to {
		return nil, errors.New("time between: from and to must differ")
	}
	return b, nil
}

func (b timeBetween) Eval(s Snapshot) Tri {
	l := s.local()
	m := l.Hour()*60 + l.Minute()
	if b.from < b.to {
		return tri(m >= b.from && m < b.to)
	}
	return tri(m >= b.from || m < b.to)
}

type weekday uint8

func parseWeekday(raw json.RawMessage) (Expr, error) {
	var v struct {
		Days []int `json:"days"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, err
	}
	var w weekday
	for _, d := range v.Days {
		if d < 0 || d > 6 {
			return nil, errors.New("weekday: days are 0 (Sunday) to 6 (Saturday)")
		}
		w |= 1 << d
	}
	if w == 0 {
		return nil, errors.New("weekday: choose at least one day")
	}
	return w, nil
}

func (w weekday) Eval(s Snapshot) Tri { return tri(w&(1<<uint(s.local().Weekday())) != 0) }

type dateIs struct {
	y int
	m time.Month
	d int
}

func parseDate(raw json.RawMessage) (Expr, error) {
	var v struct {
		Date string `json:"date"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, err
	}
	t, err := time.Parse(time.DateOnly, v.Date)
	if err != nil {
		return nil, fmt.Errorf("date %q: want YYYY-MM-DD", v.Date)
	}
	return dateIs{t.Year(), t.Month(), t.Day()}, nil
}

func (d dateIs) Eval(s Snapshot) Tri {
	y, m, dd := s.local().Date()
	return tri(y == d.y && m == d.m && dd == d.d)
}

// monthDays is true on any of the listed days (1–31) of every month, in the
// local zone (bit d set: day d). A month without a listed day is skipped:
// there is no "last day" rule.
type monthDays uint32

func parseMonthDay(raw json.RawMessage) (Expr, error) {
	var v struct {
		Days []int `json:"days"`
	}
	if err := json.Unmarshal(raw, &v); err != nil || len(v.Days) == 0 {
		return nil, fmt.Errorf("days of month: list at least one day from 1 to 31")
	}
	var m monthDays
	for _, d := range v.Days {
		if d < 1 || d > 31 {
			return nil, fmt.Errorf("days of month: %d is not a day from 1 to 31", d)
		}
		m |= 1 << uint(d)
	}
	return m, nil
}

func (m monthDays) Eval(s Snapshot) Tri { return tri(m&(1<<uint(s.local().Day())) != 0) }

// text is the days in words, ranges joined: "day 10", "days 4–6, 25".
func (m monthDays) text() string {
	var parts []string
	n := 0
	for d := 1; d <= 31; d++ {
		if m&(1<<uint(d)) == 0 {
			continue
		}
		e := d
		for e+1 <= 31 && m&(1<<uint(e+1)) != 0 {
			e++
		}
		n += e - d + 1
		if e > d {
			parts = append(parts, fmt.Sprintf("%d–%d", d, e))
		} else {
			parts = append(parts, strconv.Itoa(d))
		}
		d = e
	}
	if n == 1 {
		return "day " + parts[0]
	}
	return "days " + strings.Join(parts, ", ")
}

type temp struct {
	kind  string
	below bool
	value float64
	read  func(Snapshot) *float64
}

func tempParser(kind string, lo, hi float64, read func(Snapshot) *float64) func(json.RawMessage) (Expr, error) {
	return func(raw json.RawMessage) (Expr, error) {
		var v struct {
			Op    string   `json:"op"`
			Value *float64 `json:"value"`
		}
		if err := json.Unmarshal(raw, &v); err != nil {
			return nil, err
		}
		if v.Op != "below" && v.Op != "above" {
			return nil, fmt.Errorf("%s: op must be below or above", kind)
		}
		if v.Value == nil || *v.Value < lo || *v.Value > hi {
			return nil, fmt.Errorf("%s: value must be between %v and %v °C", kind, lo, hi)
		}
		return temp{kind: kind, below: v.Op == "below", value: *v.Value, read: read}, nil
	}
}

func (c temp) Eval(s Snapshot) Tri {
	v := c.read(s)
	if !s.Fresh || v == nil {
		return Unknown
	}
	if c.below {
		return tri(*v < c.value)
	}
	return tri(*v >= c.value)
}

// --- next time ---
