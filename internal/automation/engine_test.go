package automation

import (
	"encoding/json"
	"maps"
	"slices"
	"testing"
	"time"
)

const (
	heatOffDo = `[{"kind":"mode","mode":"heat"},{"kind":"power","on":false}]`
	tankCold  = `{"kind":"tank_temp","op":"below","value":32}`
	tankHot   = `{"kind":"tank_temp","op":"above","value":44}`
	tankDo    = `[{"kind":"mode","mode":"tank"},{"kind":"power","on":true}]`
	heatDo    = `[{"kind":"mode","mode":"heat"},{"kind":"power","on":true}]`
	offDo     = `[{"kind":"power","on":false}]`
	h76When   = `{"kind":"error","code":"H76","which":"current"}`
	resetDo   = `[{"kind":"reset_error"}]`
)

// mkTask builds an engine task; stop "" = none, stopDo "" = none.
func mkTask(t *testing.T, id int64, pos int, when, do, stop string, run time.Duration, stopDo string) Task {
	t.Helper()
	w, err := ParseTree(json.RawMessage(when))
	if err != nil {
		t.Fatal(err)
	}
	d, err := ParseActions(json.RawMessage(do))
	if err != nil {
		t.Fatal(err)
	}
	tk := Task{ID: id, Name: "t" + string(rune('0'+id)), Enabled: true, Position: pos, When: w, Do: d, RunTime: run}
	if stop != "" {
		if tk.Stop, err = ParseUntil(json.RawMessage(stop), w); err != nil {
			t.Fatal(err)
		}
		tk.StopWhenEnds = stop == `{"kind":"when_ends"}`
	}
	if stopDo != "" {
		if tk.StopDo, err = ParseActions(json.RawMessage(stopDo)); err != nil {
			t.Fatal(err)
		}
	}
	return tk
}

func ptrT(t time.Time) *time.Time { return &t }

func withError(s Snapshot, code int) Snapshot {
	s.ErrorCode, s.LastErrorCode = &code, &code
	return s
}

var offHeat = map[string]string{"power": "0", "mode": "heat"}

func TestActivateTrigger(t *testing.T) {
	tk := mkTask(t, 6, 1, h76When, resetDo, "", 0, "")
	if !tk.Trigger() {
		t.Fatal("want a trigger task")
	}
	st, tr := Activate(tk, withError(snap(noon, f64(40), nil), 156))
	if tr == nil || !tr.Active || tr.Reason != ReasonConditions || st.ActiveSince == nil || !st.ActiveSince.Equal(noon) {
		t.Fatalf("activate: %+v %+v", st, tr)
	}
	tk.State = st
	st, tr = Activate(tk, withError(snap(noon.Add(time.Minute), f64(40), nil), 0))
	if tr == nil || tr.Active || tr.Reason != ReasonConditionsEnded || st.ActiveSince != nil || len(st.Pending) != 0 {
		t.Fatalf("deactivate: %+v %+v", st, tr)
	}
}

func TestActivateStartStop(t *testing.T) {
	tk := mkTask(t, 1, 2, tankCold, tankDo, tankHot, time.Hour, heatOffDo)
	st, tr := Activate(tk, snap(noon, f64(30), nil))
	if tr == nil || !tr.Active || st.ActiveSince == nil {
		t.Fatalf("start: %+v %+v", st, tr)
	}
	tk.State = st
	// Start conditions no longer hold, stop not reached: stays active.
	if st2, tr := Activate(tk, snap(noon.Add(10*time.Minute), f64(40), nil)); tr != nil || st2.ActiveSince == nil {
		t.Fatalf("mid-run: %+v %+v", st2, tr)
	}
	stopAt := noon.Add(20 * time.Minute)
	st, tr = Activate(tk, snap(stopAt, f64(45), nil))
	if tr == nil || tr.Active || tr.Reason != ReasonStop || st.ActiveSince != nil {
		t.Fatalf("stop: %+v %+v", st, tr)
	}
	want := map[string]StopValue{"power": {"0", stopAt}, "mode": {"heat", stopAt}}
	if !maps.Equal(st.Pending, want) {
		t.Fatalf("pending %+v, want %+v (stop values carry the stop time)", st.Pending, want)
	}
	// Fixed stop values carry the stop time.
	fixed := mkTask(t, 3, 4, tankCold, heatDo, tankHot, 0, offDo)
	fixed.State = TaskState{ActiveSince: ptrT(noon)}
	st, _ = Activate(fixed, snap(stopAt, f64(45), nil))
	if !maps.Equal(st.Pending, map[string]StopValue{"power": {"0", stopAt}}) {
		t.Fatalf("fixed pending %+v", st.Pending)
	}
	// Starting again clears pending entries.
	fixed.State = st
	st, _ = Activate(fixed, snap(stopAt.Add(time.Hour), f64(30), nil))
	if st.ActiveSince == nil || len(st.Pending) != 0 {
		t.Fatalf("restart: %+v", st)
	}
}

func TestActivateWhenEnds(t *testing.T) {
	tk := mkTask(t, 3, 4, tankCold, heatDo, `{"kind":"when_ends"}`, 0, offDo)
	tk.State = TaskState{ActiveSince: ptrT(noon)}
	_, tr := Activate(tk, snap(noon.Add(time.Minute), f64(40), nil))
	if tr == nil || tr.Reason != ReasonConditionsEnded {
		t.Fatalf("when_ends: %+v", tr)
	}
}

func TestActivateRunTime(t *testing.T) {
	tk := mkTask(t, 1, 2, tankCold, tankDo, tankHot, time.Hour, heatOffDo)
	tk.State = TaskState{ActiveSince: ptrT(noon)}
	if _, tr := Activate(tk, snap(noon.Add(59*time.Minute), f64(30), nil)); tr != nil {
		t.Fatalf("59 min: %+v", tr)
	}
	st, tr := Activate(tk, snap(noon.Add(time.Hour), f64(30), nil))
	if tr == nil || tr.Reason != ReasonRunTime || st.ActiveSince != nil {
		t.Fatalf("60 min: %+v %+v", st, tr)
	}
}

func TestActivateUnknownStopKeepsActive(t *testing.T) {
	tk := mkTask(t, 1, 2, tankCold, tankDo, tankHot, 0, heatOffDo)
	tk.State = TaskState{ActiveSince: ptrT(noon)}
	s := snap(noon.Add(time.Minute), f64(50), nil)
	s.Fresh = false
	if st, tr := Activate(tk, s); tr != nil || st.ActiveSince == nil {
		t.Fatalf("unknown stop: %+v %+v", st, tr)
	}
	// Unknown start does not start it.
	tk.State = TaskState{}
	if _, tr := Activate(tk, s); tr != nil {
		t.Fatalf("unknown start: %+v", tr)
	}
}

func TestActivateDisabledStops(t *testing.T) {
	tk := mkTask(t, 1, 2, tankCold, tankDo, tankHot, 0, heatOffDo)
	tk.State = TaskState{ActiveSince: ptrT(noon)}
	tk.Enabled = false
	st, tr := Activate(tk, snap(noon.Add(time.Minute), f64(30), nil))
	if tr == nil || tr.Active || tr.Reason != ReasonDisabled || len(st.Pending) != 2 {
		t.Fatalf("disabled: %+v %+v", st, tr)
	}
	// Disabled and inactive: nothing.
	tk.State = TaskState{}
	if _, tr := Activate(tk, snap(noon, f64(30), nil)); tr != nil {
		t.Fatalf("disabled inactive: %+v", tr)
	}
}

func TestMergeOwnerExample1(t *testing.T) {
	at := func(h, m int) time.Time { return tl(2026, 11, 28, h, m) }
	heat := mkTask(t, 3, 4, tankCold, heatDo, `{"kind":"when_ends"}`, 0, offDo)
	heat.State = TaskState{ActiveSince: ptrT(at(22, 0))}
	tank := mkTask(t, 1, 2, tankCold, tankDo, tankHot, time.Hour, heatOffDo)
	tank.State = TaskState{Pending: map[string]StopValue{"power": {"1", at(22, 30)}, "mode": {"heat", at(22, 30)}}}
	d := Merge([]Task{tank, heat})
	if d["power"].Value != "1" || d["mode"].Value != "heat" || d["power"].TaskID != 3 || d["mode"].Stop {
		t.Fatalf("desired %+v", d)
	}
}

func TestMergeNewerStopValueWins(t *testing.T) {
	at := func(h, m int) time.Time { return tl(2026, 11, 28, h, m) }
	heat := mkTask(t, 3, 4, tankCold, heatDo, `{"kind":"when_ends"}`, 0, offDo)
	heat.State = TaskState{Pending: map[string]StopValue{"power": {"0", at(22, 45)}}}
	tank := mkTask(t, 1, 2, tankCold, tankDo, tankHot, time.Hour, heatOffDo)
	tank.State = TaskState{Pending: map[string]StopValue{"power": {"1", at(22, 0)}, "mode": {"heat", at(22, 0)}}}
	d := Merge([]Task{tank, heat})
	if d["power"].Value != "0" || d["mode"].Value != "heat" || !d["power"].Stop || d["power"].TaskID != 3 {
		t.Fatalf("desired %+v", d)
	}
}

func TestMergeEqualTimeHigherWins(t *testing.T) {
	a := mkTask(t, 1, 1, tankCold, tankDo, tankHot, 0, offDo)
	b := mkTask(t, 2, 2, tankCold, heatDo, tankHot, 0, `[{"kind":"power","on":true}]`)
	a.State = TaskState{Pending: map[string]StopValue{"power": {"0", noon}}}
	b.State = TaskState{Pending: map[string]StopValue{"power": {"1", noon}}}
	if d := Merge([]Task{b, a}); d["power"].Value != "0" {
		t.Fatalf("equal time: %+v", d)
	}
}

func TestMergeActiveByPosition(t *testing.T) {
	tank := mkTask(t, 1, 2, tankCold, tankDo, tankHot, 0, heatOffDo)
	tank.State = TaskState{ActiveSince: ptrT(noon)}
	heat := mkTask(t, 3, 4, tankCold, heatDo, `{"kind":"when_ends"}`, 0, offDo)
	heat.State = TaskState{ActiveSince: ptrT(noon.Add(15 * time.Minute))}
	d := Merge([]Task{heat, tank})
	if d["mode"].Value != "tank" || d["power"].Value != "1" {
		t.Fatalf("desired %+v", d)
	}
}

func TestMergeEndIsLowest(t *testing.T) {
	top := mkTask(t, 1, 1, tankCold, tankDo, tankHot, 0, offDo)
	top.State = TaskState{Pending: map[string]StopValue{"power": {"0", noon.Add(time.Hour)}}}
	low := mkTask(t, 9, 9, tankCold, heatDo, `{"kind":"when_ends"}`, 0, "")
	low.State = TaskState{ActiveSince: ptrT(noon)}
	if d := Merge([]Task{top, low}); d["power"].Value != "1" || d["power"].TaskID != 9 {
		t.Fatalf("desired %+v", d)
	}
	// A disabled task's pending entries still count; its Do does not.
	low.Enabled = false
	if d := Merge([]Task{top, low}); d["power"].Value != "0" {
		t.Fatalf("disabled active task claimed: %+v", d)
	}
}

func TestActual(t *testing.T) {
	on := true
	s := snap(noon, f64(40), nil)
	s.Power, s.Mode = &on, "tank"
	a := Actual(s, map[string]int{"tank_set": 48})
	if !maps.Equal(a, map[string]string{"power": "1", "mode": "tank", "setting:tank_set": "48"}) {
		t.Fatalf("actual %v", a)
	}
	s.Fresh = false
	if a := Actual(s, map[string]int{"tank_set": 48}); len(a) != 1 || a["setting:tank_set"] != "48" {
		t.Fatalf("stale actual %v (settings come from the cache)", a)
	}
}

func TestDiffOrderAndUnknown(t *testing.T) {
	d := Desired{
		"power":            {Value: "1", TaskID: 1},
		"mode":             {Value: "tank", TaskID: 1},
		"setting:tank_set": {Value: "48", TaskID: 2},
		"reset_error":      {Value: "", TaskID: 6},
	}
	s := withError(snap(noon, f64(30), nil), 156)
	w := Diff(d, map[string]string{"power": "0", "mode": "heat"}, s)
	var got []string
	for _, x := range w {
		got = append(got, x.Param+"="+x.Value)
	}
	if want := []string{"power=1", "mode=tank", "reset_error="}; !slices.Equal(got, want) {
		t.Fatalf("diff %v, want %v", got, want)
	}
	// No hidden rule: a wanted reset is written even with no current error.
	if w := Diff(Desired{"reset_error": {Value: "", TaskID: 6}}, map[string]string{}, snap(noon, f64(30), nil)); len(w) != 1 || w[0].Param != "reset_error" {
		t.Fatalf("reset without a current error: %v", w)
	}
	// Power off goes last.
	d["power"] = Claim{Value: "0", TaskID: 1}
	w = Diff(d, map[string]string{"power": "1", "mode": "heat", "setting:tank_set": "45"}, snap(noon, f64(30), nil))
	got = nil
	for _, x := range w {
		got = append(got, x.Param+"="+x.Value)
	}
	if want := []string{"mode=tank", "setting:tank_set=48", "reset_error=", "power=0"}; !slices.Equal(got, want) {
		t.Fatalf("diff %v, want %v", got, want)
	}
	// In sync: empty.
	if w := Diff(Desired{"power": {Value: "1"}}, map[string]string{"power": "1"}, snap(noon, nil, nil)); len(w) != 0 {
		t.Fatalf("in sync: %v", w)
	}
}

func TestClearPending(t *testing.T) {
	a := mkTask(t, 1, 1, tankCold, tankDo, tankHot, 0, heatOffDo)
	a.State = TaskState{Pending: map[string]StopValue{"power": {"0", noon}, "mode": {"heat", noon}, "setting:tank_set": {"45", noon}}}
	b := mkTask(t, 2, 2, tankCold, tankDo, tankHot, 0, heatOffDo)
	b.State = TaskState{Pending: map[string]StopValue{"mode": {"tank", noon}}}
	ch := ClearPending([]Task{a, b}, map[string]string{"power": "0", "mode": "tank"}, []Write{{Param: "setting:tank_set", Value: "45", TaskID: 1}})
	if got := ch[1].Pending; !maps.Equal(got, map[string]StopValue{"mode": {"heat", noon}}) {
		t.Fatalf("a pending %v", got)
	}
	if st, ok := ch[2]; !ok || len(st.Pending) != 0 {
		t.Fatalf("b: %+v %v (matching actual clears it)", st, ok)
	}
	if _, ok := ClearPending([]Task{b}, map[string]string{"mode": "heat"}, nil)[2]; ok {
		t.Fatal("nothing to clear: no change expected")
	}
}

func TestGateNeedsNewerReading(t *testing.T) {
	last := noon
	cases := []struct {
		name    string
		now     time.Time
		period  time.Duration
		reading time.Time
		fresh   bool
		ok      bool
		why     string
	}{
		{"period 0, old reading", noon.Add(15 * time.Second), 0, noon.Add(-time.Second), true, false, "awaiting_reading"},
		{"period 0, newer reading", noon.Add(time.Minute), 0, noon.Add(30 * time.Second), true, true, ""},
		{"not fresh", noon.Add(time.Hour), 0, noon.Add(time.Minute), false, false, "no_reading"},
		{"within period", noon.Add(time.Minute), 3 * time.Minute, noon.Add(30 * time.Second), true, false, "protection"},
		{"period over", noon.Add(3 * time.Minute), 3 * time.Minute, noon.Add(2 * time.Minute), true, true, ""},
		{"never sent", noon, 3 * time.Minute, noon.Add(-time.Minute), true, true, ""},
	}
	for _, c := range cases {
		lb := last
		if c.name == "never sent" {
			lb = time.Time{}
		}
		ok, held, why := Gate(c.now, c.period, lb, c.reading, c.fresh)
		if ok != c.ok || why != c.why {
			t.Errorf("%s: ok %v why %q, want %v %q", c.name, ok, why, c.ok, c.why)
		}
		if c.why == "protection" && !held.Equal(lb.Add(c.period)) {
			t.Errorf("%s: held %v", c.name, held)
		}
	}
}
