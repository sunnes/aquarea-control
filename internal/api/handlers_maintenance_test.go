package api

import (
	"fmt"
	"testing"
	"time"

	"aquarea-control/internal/automation"
)

func TestMaintenanceStartExtendEnd(t *testing.T) {
	e := newEnv(t, "/aquarea")
	c := e.login(t, "/aquarea")
	const p = "/aquarea/api/config/maintenance"
	var got maintenanceJSON
	w := e.do("GET", p, "", withCookie(c))
	decode(t, w, &got)
	if w.Code != 200 || got.Active || got.Until != nil {
		t.Fatalf("%d %+v", w.Code, got)
	}
	for _, body := range []string{`{}`, `{"hours":0}`, `{"hours":4}`, `{"hours":48}`, `{"hours":1.5}`, `{"hours":1,"x":1}`, `{"indefinite":false}`, `{"indefinite":true,"hours":2}`, `{"hours":null}`} {
		if w := e.do("PUT", p, body, withCookie(c)); w.Code != 400 {
			t.Errorf("%s: %d %s", body, w.Code, w.Body)
		}
	}
	for _, h := range MaintenanceHours {
		if w := e.do("PUT", p, fmt.Sprintf(`{"hours":%d}`, h), withCookie(c)); w.Code != 200 {
			t.Fatalf("%d h: %d %s", h, w.Code, w.Body)
		}
	}
	w = e.do("PUT", p, `{"hours":2}`, withCookie(c))
	got = maintenanceJSON{}
	decode(t, w, &got)
	want := e.clk.Now().Add(2 * time.Hour)
	if !got.Active || got.Until == nil || !got.Until.Equal(want) || !e.rule.maint.Until.Equal(want) {
		t.Fatalf("after start: %+v, stored %v, want %v", got, e.rule.maint, want)
	}
	if n := len(e.rule.events); n == 0 || e.rule.events[n-1].Kind != "maintenance_started" {
		t.Fatalf("events = %+v", e.rule.events)
	}
	if e.rl.rule == 0 {
		t.Fatal("runner not woken")
	}

	// The dashboard state carries the end time.
	var st struct {
		Maintenance maintenanceJSON `json:"maintenance"`
	}
	decode(t, e.do("GET", "/aquarea/api/state", "", withCookie(c)), &st)
	if !st.Maintenance.Active || st.Maintenance.Until == nil || !st.Maintenance.Until.Equal(want) {
		t.Fatalf("state maintenance = %+v", st.Maintenance)
	}

	// Ending it: stored zero, logged once; ending again is a no-op.
	w = e.do("DELETE", p, "", withCookie(c))
	got = maintenanceJSON{}
	decode(t, w, &got)
	if w.Code != 200 || got.Active || e.rule.maint != (automation.Maintenance{}) {
		t.Fatalf("after end: %d %+v %v", w.Code, got, e.rule.maint)
	}
	n := len(e.rule.events)
	if e.rule.events[n-1].Kind != "maintenance_ended" {
		t.Fatalf("events = %+v", e.rule.events)
	}
	if w := e.do("DELETE", p, "", withCookie(c)); w.Code != 200 || len(e.rule.events) != n {
		t.Fatalf("second end: %d, events %+v", w.Code, e.rule.events)
	}

	// Expired by time: shown as off.
	e.do("PUT", p, `{"hours":1}`, withCookie(c))
	e.clk.Add(time.Hour)
	got = maintenanceJSON{}
	decode(t, e.do("GET", p, "", withCookie(c)), &got)
	if got.Active || got.Until != nil {
		t.Fatalf("after expiry: %+v", got)
	}
	st.Maintenance = maintenanceJSON{}
	decode(t, e.do("GET", "/aquarea/api/state", "", withCookie(c)), &st)
	if st.Maintenance.Active || st.Maintenance.Until != nil {
		t.Fatalf("state after expiry = %+v", st.Maintenance)
	}

	if w := e.do("GET", p, ""); w.Code != 401 {
		t.Fatalf("unauthenticated: %d", w.Code)
	}
}

func TestMaintenanceIndefinite(t *testing.T) {
	e := newEnv(t, "/aquarea")
	c := e.login(t, "/aquarea")
	const p = "/aquarea/api/config/maintenance"
	var got maintenanceJSON
	w := e.do("PUT", p, `{"indefinite":true}`, withCookie(c))
	decode(t, w, &got)
	if w.Code != 200 || !got.Active || !got.Indefinite || got.Until != nil || !e.rule.maint.Indefinite {
		t.Fatalf("%d %+v stored %+v", w.Code, got, e.rule.maint)
	}
	if n := len(e.rule.events); n == 0 || e.rule.events[n-1].Kind != "maintenance_started" || e.rule.events[n-1].Data["indefinite"] != true {
		t.Fatalf("events = %+v", e.rule.events)
	}
	e.clk.Add(11 * time.Hour) // no end time: still on (within the session lifetime)
	got = maintenanceJSON{}
	decode(t, e.do("GET", p, "", withCookie(c)), &got)
	if !got.Active || !got.Indefinite {
		t.Fatalf("later: %+v", got)
	}
	// A timed pause replaces it, and DELETE ends either.
	got = maintenanceJSON{}
	decode(t, e.do("PUT", p, `{"hours":1}`, withCookie(c)), &got)
	if got.Indefinite || got.Until == nil || e.rule.maint.Indefinite {
		t.Fatalf("timed after indefinite: %+v", got)
	}
	e.do("PUT", p, `{"indefinite":true}`, withCookie(c))
	if w := e.do("DELETE", p, "", withCookie(c)); w.Code != 200 || e.rule.maint != (automation.Maintenance{}) {
		t.Fatalf("end: %d %+v", w.Code, e.rule.maint)
	}
}
