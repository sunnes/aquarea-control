package automation

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"aquarea-control/internal/device"
)

// Part explains one condition (or block) of a tree against a snapshot: its
// current value, what it needs, whether it holds, and the gap in words.
type Part struct {
	Kind     string `json:"kind"`
	Met      string `json:"met"` // Tri.String(): true, false or unknown
	Value    string `json:"value,omitempty"`
	Needs    string `json:"needs,omitempty"`
	Gap      string `json:"gap,omitempty"` // only when Met is not true
	Children []Part `json:"children,omitempty"`
}

// Explain describes e against s. Met is always e.Eval(s), so the
// explanation cannot disagree with the engine.
func Explain(e Expr, s Snapshot) Part {
	met := e.Eval(s)
	p := Part{Met: met.String()}
	switch x := e.(type) {
	case allExpr:
		p.Kind = "all"
		for _, c := range x {
			p.Children = append(p.Children, Explain(c, s))
		}
	case anyExpr:
		p.Kind = "any"
		for _, c := range x {
			p.Children = append(p.Children, Explain(c, s))
		}
	case notExpr:
		p.Kind = "not"
		p.Children = []Part{Explain(x.e, s)}
	case temp:
		p.Kind = x.kind
		p.Needs = "≥ " + num1(x.value) + " °C"
		if x.below {
			p.Needs = "< " + num1(x.value) + " °C"
		}
		v := x.read(s)
		if !s.Fresh || v == nil {
			p.Value = "no reading"
			break
		}
		p.Value = num1(*v) + " °C"
		if met == False {
			if x.below {
				p.Gap = num1(*v-x.value) + " °C too warm"
			} else {
				p.Gap = num1(x.value-*v) + " °C too cold"
			}
		}
	case priceCond:
		p.Kind = "price"
		p.Needs = "≥ " + num2(x.value) + " c/kWh"
		if x.atMost {
			p.Needs = "≤ " + num2(x.value) + " c/kWh"
		}
		var v float64
		ok := false
		if s.Price != nil {
			v, ok = s.Price(s.Now, x.exchange)
		}
		if !ok {
			p.Value = "no price"
			break
		}
		p.Value = strconv.FormatFloat(v, 'f', 2, 64) + " c/kWh"
		if met == False {
			if x.atMost {
				p.Gap = fmt.Sprintf("%.2f c/kWh too high", v-x.value)
			} else {
				p.Gap = fmt.Sprintf("%.2f c/kWh too low", x.value-v)
			}
			if n, ok := nextPriceMet(x, s); ok {
				p.Gap += "; next at " + n.In(loc(s)).Format("15:04")
			}
		}
	case timeAt:
		p.Kind = "time_at"
		start := time.Date(2000, 1, 1, x.h, x.m, 0, 0, time.UTC)
		p.Needs = start.Format("15:04") + "–" + start.Add(AtWindow).Format("15:04")
		p.Value = s.local().Format("15:04")
		if met == False {
			l := s.local()
			next := x.on(time.Date(l.Year(), l.Month(), l.Day(), 12, 0, 0, 0, l.Location()))
			if !next.After(s.Now) {
				next = x.on(time.Date(l.Year(), l.Month(), l.Day()+1, 12, 0, 0, 0, l.Location()))
			}
			p.Gap = "next in " + formatSpan(next.Sub(s.Now))
		}
	case timeBetween:
		p.Kind = "time_between"
		p.Needs = clock(x.from) + "–" + clock(x.to)
		l := s.local()
		p.Value = l.Format("15:04")
		if met == False {
			m := l.Hour()*60 + l.Minute()
			p.Gap = "opens in " + formatSpan(time.Duration((x.from-m+1440)%1440)*time.Minute)
		}
	case weekday:
		p.Kind = "weekday"
		p.Value = s.local().Weekday().String()[:3]
		var days []string
		for _, d := range []time.Weekday{1, 2, 3, 4, 5, 6, 0} {
			if x&(1<<uint(d)) != 0 {
				days = append(days, d.String()[:3])
			}
		}
		p.Needs = strings.Join(days, ", ")
		if met == False {
			p.Gap = "not today"
		}
	case dateIs:
		p.Kind = "date"
		l := s.local()
		p.Value = l.Format(time.DateOnly)
		want := time.Date(x.y, x.m, x.d, 0, 0, 0, 0, time.UTC)
		p.Needs = want.Format(time.DateOnly)
		if met == False {
			days := int(math.Round(want.Sub(time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, time.UTC)).Hours() / 24))
			switch {
			case days == 1:
				p.Gap = "tomorrow"
			case days > 1:
				p.Gap = fmt.Sprintf("in %d days", days)
			default:
				p.Gap = "already past"
			}
		}
	case monthDays:
		p.Kind = "month_day"
		p.Value = strconv.Itoa(s.local().Day())
		p.Needs = x.text()
		if met == False {
			p.Gap = "not today"
		}
	case errorCond:
		p.Kind = "error"
		which, code := "last error", s.LastErrorCode
		if x.current {
			which, code = "current error", s.ErrorCode
		}
		p.Needs = errorName(x.raw)
		if code == nil {
			p.Value = which + ": no reading"
		} else if *code == 0 {
			p.Value = which + ": none"
		} else {
			p.Value = which + ": " + errorName(*code)
		}
	default:
		p.Kind = "unknown"
	}
	return p
}

// nextPriceMet is the first 15-minute slot within 48 h where the price
// condition alone holds.
func nextPriceMet(c priceCond, s Snapshot) (time.Time, bool) {
	t := s.Now.Truncate(15 * time.Minute).Add(15 * time.Minute)
	for end := s.Now.Add(48 * time.Hour); t.Before(end); t = t.Add(15 * time.Minute) {
		if c.Eval(Snapshot{Now: t, Loc: s.Loc, Price: s.Price}) == True {
			return t, true
		}
	}
	return time.Time{}, false
}

func loc(s Snapshot) *time.Location {
	if s.Loc == nil {
		return time.UTC
	}
	return s.Loc
}

func errorName(raw int) string {
	if e, ok := device.ErrorByRaw(raw); ok {
		return e.Code
	}
	return fmt.Sprintf("code %d", raw)
}

func clock(min int) string { return fmt.Sprintf("%02d:%02d", min/60, min%60) }

// num1 is a number rounded to one decimal without a trailing ".0".
func num1(v float64) string {
	return strconv.FormatFloat(math.Round(v*10)/10, 'f', -1, 64)
}

// num2 is a number rounded to two decimals without trailing zeros.
func num2(v float64) string {
	return strconv.FormatFloat(math.Round(v*100)/100, 'f', -1, 64)
}

// formatSpan reads like the UI: "6 h 34 min", "45 min", "2 d 3 h".
func formatSpan(d time.Duration) string {
	m := int(d / time.Minute)
	if m < 1 {
		return "under a minute"
	}
	days, h, mm := m/1440, m%1440/60, m%60
	switch {
	case days > 0:
		if h == 0 {
			return fmt.Sprintf("%d d", days)
		}
		return fmt.Sprintf("%d d %d h", days, h)
	case h > 0 && mm > 0:
		return fmt.Sprintf("%d h %d min", h, mm)
	case h > 0:
		return fmt.Sprintf("%d h", h)
	}
	return fmt.Sprintf("%d min", mm)
}
