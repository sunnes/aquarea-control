package api

import (
	"testing"
	"time"
)

func TestTaskSettingsGetAndPut(t *testing.T) {
	e := newEnv(t, "/aquarea")
	c := e.login(t, "/aquarea")
	var got taskSettingsJSON
	w := e.do("GET", "/aquarea/api/config/tasks", "", withCookie(c))
	decode(t, w, &got)
	if w.Code != 200 || got.ProtectionMinutes != 3 {
		t.Fatalf("%d %+v", w.Code, got)
	}
	for _, body := range []string{`{}`, `{"protectionMinutes":-1}`, `{"protectionMinutes":1441}`, `{"protectionMinutes":2.5}`, `{"protectionMinutes":3,"x":1}`} {
		if w := e.do("PUT", "/aquarea/api/config/tasks", body, withCookie(c)); w.Code != 400 {
			t.Errorf("%s: %d %s", body, w.Code, w.Body)
		}
	}
	for _, v := range []string{"0", "1440", "7"} {
		if w := e.do("PUT", "/aquarea/api/config/tasks", `{"protectionMinutes":`+v+`}`, withCookie(c)); w.Code != 200 {
			t.Fatalf("%s: %d %s", v, w.Code, w.Body)
		}
	}
	if e.rule.protection != 7*time.Minute {
		t.Fatalf("saved protection = %v", e.rule.protection)
	}
	if n := len(e.rule.events); n == 0 || e.rule.events[n-1].Kind != "task_settings_changed" {
		t.Fatalf("events = %+v", e.rule.events)
	}
	if w := e.do("GET", "/aquarea/api/config/tasks", ""); w.Code != 401 {
		t.Fatalf("unauthenticated: %d", w.Code)
	}
}
