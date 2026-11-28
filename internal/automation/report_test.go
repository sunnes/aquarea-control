package automation

import (
	"testing"
	"time"
)

func TestReportDesiredStatuses(t *testing.T) {
	on := true
	s := withError(snap(noon, f64(30), nil), 0)
	s.Power, s.Mode = &on, "heat"
	tank := mkTask(t, 1, 2, tankCold, `[{"kind":"mode","mode":"tank"},{"kind":"power","on":true},{"kind":"setting","key":"heat_shift","value":2}]`, tankHot, time.Hour, heatOffDo)
	tank.Name = "Tank heating"
	tank.State = TaskState{ActiveSince: ptrT(noon.Add(-10 * time.Minute))}
	readAt := noon.Add(-10 * time.Second)
	last := noon.Add(-time.Minute)
	r := BuildReport([]Task{tank}, s, nil, &readAt, 3*time.Minute, last, false)
	got := map[string]ParamReport{}
	var order []string
	for _, p := range r.Desired {
		got[p.Param] = p
		order = append(order, p.Param)
	}
	if len(order) != 3 || order[0] != "power" || order[1] != "mode" {
		t.Fatalf("order %v", order)
	}
	if p := got["power"]; p.Status != "in_sync" || p.Want != "1" || p.Actual != "1" || p.From != "Tank heating" || p.Stop {
		t.Fatalf("power %+v", p)
	}
	if p := got["mode"]; p.Status != "held" || p.Actual != "heat" || p.Want != "tank" {
		t.Fatalf("mode %+v", p)
	}
	if p := got["setting:heat_shift"]; p.Status != "no_reading" {
		t.Fatalf("setting %+v", p)
	}
	if r.HeldUntil == nil || !r.HeldUntil.Equal(last.Add(3*time.Minute)) {
		t.Fatalf("held until %v", r.HeldUntil)
	}
	// Period over: will be sent.
	r = BuildReport([]Task{tank}, s, map[string]int{"heat_shift": 2}, &readAt, 3*time.Minute, noon.Add(-time.Hour), false)
	for _, p := range r.Desired {
		if p.Param == "mode" && p.Status != "will_send" || p.Param == "setting:heat_shift" && p.Status != "in_sync" {
			t.Fatalf("after period: %+v", p)
		}
	}
	if r.HeldUntil != nil || r.Waiting != "" {
		t.Fatalf("held %v waiting %q", r.HeldUntil, r.Waiting)
	}
	// Reading older than the last batch: waiting for one.
	r = BuildReport([]Task{tank}, s, nil, &readAt, 0, noon, false)
	if r.Waiting != "waiting for a reading after the last change" {
		t.Fatalf("waiting %q", r.Waiting)
	}
}

func TestReportTasks(t *testing.T) {
	s := snap(noon, f64(30), nil)
	active := mkTask(t, 1, 2, tankCold, tankDo, tankHot, time.Hour, heatOffDo)
	active.Name = "Tank heating"
	active.State = TaskState{ActiveSince: ptrT(noon.Add(-10 * time.Minute))}
	stopped := mkTask(t, 3, 3, tankCold, heatDo, `{"kind":"when_ends"}`, 0, offDo)
	stopped.State = TaskState{Pending: map[string]StopValue{"power": {"0", noon.Add(-time.Minute)}}}
	trig := mkTask(t, 6, 1, h76When, resetDo, "", 0, "")
	off := mkTask(t, 7, 4, tankCold, heatDo, "", 0, "")
	off.Enabled = false
	r := BuildReport([]Task{stopped, off, active, trig}, s, nil, nil, 3*time.Minute, time.Time{}, false)
	if len(r.Tasks) != 4 || r.Tasks[0].ID != 6 || r.Tasks[1].ID != 1 || r.Tasks[3].ID != 7 {
		t.Fatalf("order %+v", r.Tasks)
	}
	a := r.Tasks[1]
	if a.Type != "start_stop" || a.ActiveSince == nil || a.RunEnds == nil || !a.RunEnds.Equal(noon.Add(50*time.Minute)) ||
		a.Stop == nil || a.Stop.Kind != "tank_temp" || a.Start.Met != "true" {
		t.Fatalf("active %+v", a)
	}
	if st := r.Tasks[2]; st.ActiveSince != nil || st.Stop != nil || st.Pending["power"].Value != "0" {
		t.Fatalf("stopped %+v", st)
	}
	if tr := r.Tasks[0]; tr.Type != "trigger" || tr.Stop != nil {
		t.Fatalf("trigger %+v", tr)
	}
	if r.Summary != "1 active, 2 inactive, 1 off" {
		t.Fatalf("summary %q", r.Summary)
	}
	if r.Reading.Fresh != true || r.Reading.Tank == nil || *r.Reading.Tank != 30 {
		t.Fatalf("reading %+v", r.Reading)
	}
}

// Review #6: the report agrees with the engine in maintenance mode and on a
// stale reading.
func TestReportMaintenanceAndStale(t *testing.T) {
	on := true
	s := snap(noon, f64(30), nil)
	s.Power, s.Mode = &on, "heat"
	tank := mkTask(t, 1, 2, tankCold, tankDo, tankHot, time.Hour, heatOffDo)
	tank.State = TaskState{ActiveSince: ptrT(noon.Add(-10 * time.Minute))}
	readAt := noon.Add(-10 * time.Second)
	r := BuildReport([]Task{tank}, s, nil, &readAt, 3*time.Minute, time.Time{}, true)
	for _, p := range r.Desired {
		if p.Param == "mode" && p.Status != "held" {
			t.Fatalf("maintenance: %+v", p)
		}
	}
	if r.Waiting != "maintenance mode: nothing is sent" {
		t.Fatalf("waiting %q", r.Waiting)
	}
	// A stale reading: a differing setting is "no reading", not "will send".
	s.Fresh = false
	r = BuildReport([]Task{mkTask(t, 2, 1, tankCold, `[{"kind":"setting","key":"tank_set","value":48}]`, "", 0, "")}, s, map[string]int{"tank_set": 45}, &readAt, 0, time.Time{}, false)
	for _, p := range r.Desired {
		if p.Status != "no_reading" {
			t.Fatalf("stale: %+v", p)
		}
	}
}

// The report agrees with the engine: a wanted reset is always "will send" (or
// held), never "in sync", whatever the current error.
func TestReportResetIsAlwaysSent(t *testing.T) {
	s := withError(snap(noon, f64(30), nil), 0)
	h76 := mkTask(t, 6, 1, `{"kind":"error","code":"H76","which":"last"}`, resetDo, "", 0, "")
	h76.State = TaskState{ActiveSince: ptrT(noon.Add(-time.Hour))}
	readAt := noon.Add(-10 * time.Second)
	r := BuildReport([]Task{h76}, s, nil, &readAt, 3*time.Minute, time.Time{}, false)
	if len(r.Desired) != 1 || r.Desired[0].Param != "reset_error" || r.Desired[0].Status != "will_send" {
		t.Fatalf("desired %+v", r.Desired)
	}
}
