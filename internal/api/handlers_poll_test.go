package api

import (
	"sync"
	"testing"
	"time"
)

type fakePoller struct {
	mu  sync.Mutex
	set []time.Duration
}

func (f *fakePoller) SetInterval(d time.Duration) {
	f.mu.Lock()
	f.set = append(f.set, d)
	f.mu.Unlock()
}

func TestPollSettingsGetAndPut(t *testing.T) {
	e := newEnv(t, "/aquarea")
	c := e.login(t, "/aquarea")
	var got pollSettingsJSON
	w := e.do("GET", "/aquarea/api/config/poll", "", withCookie(c))
	decode(t, w, &got)
	if w.Code != 200 || got.IntervalSeconds != 60 {
		t.Fatalf("default: %d %+v", w.Code, got)
	}
	for _, body := range []string{`{}`, `{"intervalSeconds":0}`, `{"intervalSeconds":301}`, `{"intervalSeconds":1.5}`, `{"intervalSeconds":5,"x":1}`} {
		if w := e.do("PUT", "/aquarea/api/config/poll", body, withCookie(c)); w.Code != 400 {
			t.Errorf("%s: %d %s", body, w.Code, w.Body)
		}
	}
	for _, v := range []string{"1", "300", "5"} {
		if w := e.do("PUT", "/aquarea/api/config/poll", `{"intervalSeconds":`+v+`}`, withCookie(c)); w.Code != 200 {
			t.Fatalf("%s: %d %s", v, w.Code, w.Body)
		}
	}
	if e.rule.poll != 5*time.Second {
		t.Fatalf("saved %v", e.rule.poll)
	}
	// The poller picks the new value up at once.
	if n := len(e.poll.set); n != 3 || e.poll.set[n-1] != 5*time.Second {
		t.Fatalf("poller got %v", e.poll.set)
	}
	decode(t, e.do("GET", "/aquarea/api/config/poll", "", withCookie(c)), &got)
	if got.IntervalSeconds != 5 {
		t.Fatalf("after save %+v", got)
	}
	if n := len(e.rule.events); n == 0 || e.rule.events[n-1].Kind != "poll_interval_changed" {
		t.Fatalf("events = %+v", e.rule.events)
	}
	if w := e.do("GET", "/aquarea/api/config/poll", ""); w.Code != 401 {
		t.Fatalf("unauthenticated: %d", w.Code)
	}
}
