package api

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"aquarea-control/internal/automation"
	"aquarea-control/internal/device"
)

type loggedEvent struct {
	Kind string
	Data map[string]any
}

type fakeRule struct {
	mu         sync.Mutex
	timeouts   device.Timeouts
	protection time.Duration
	poll       time.Duration
	maint      automation.Maintenance
	events     []loggedEvent
	order      []string
	// afterSaveTimeouts runs after SaveTimeouts stored the values (test hook).
	afterSaveTimeouts func()
}

func newFakeRule() *fakeRule {
	return &fakeRule{
		timeouts:   device.DefaultTimeouts(),
		protection: 3 * time.Minute,
	}
}

func (f *fakeRule) Timeouts(context.Context) (device.Timeouts, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.timeouts, nil
}
func (f *fakeRule) SaveTimeouts(_ context.Context, t device.Timeouts) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.timeouts = t
	f.order = append(f.order, "save")
	if f.afterSaveTimeouts != nil {
		f.afterSaveTimeouts()
	}
	return nil
}
func (f *fakeRule) Protection(context.Context) (time.Duration, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.protection, nil
}
func (f *fakeRule) SaveProtection(_ context.Context, d time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.protection = d
	return nil
}
func (f *fakeRule) PollInterval(context.Context) (time.Duration, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.poll, f.poll > 0, nil
}
func (f *fakeRule) SavePollInterval(_ context.Context, d time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.poll = d
	return nil
}
func (f *fakeRule) Maintenance(context.Context) (automation.Maintenance, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.maint, nil
}
func (f *fakeRule) SaveMaintenance(_ context.Context, m automation.Maintenance) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.maint = m
	return nil
}
func (f *fakeRule) LogEvent(_ context.Context, kind, _ string, data map[string]any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, loggedEvent{kind, data})
	return nil
}

type fakeReloader struct {
	mu   sync.Mutex
	rule int
}

func (f *fakeReloader) Reload() { f.mu.Lock(); f.rule++; f.mu.Unlock() }

type ttlHook struct {
	rs     *fakeRule
	n      int
	seen   device.Timeouts
	ctxErr error
}

func (h *ttlHook) Reload(ctx context.Context) {
	h.n++
	h.ctxErr = ctx.Err()
	h.seen, _ = h.rs.Timeouts(ctx)
}

func TestTimeoutsGetReturnsDefaults(t *testing.T) {
	e := newEnv(t, "/aquarea")
	c := e.login(t, "/aquarea")
	w := e.do("GET", "/aquarea/api/config/timeouts", "", withCookie(c))
	var got timeoutsJSON
	decode(t, w, &got)
	if w.Code != 200 || got != (timeoutsJSON{5, 5, 10080}) {
		t.Fatalf("%d %+v", w.Code, got)
	}
}

func TestTimeoutsPutRejectsBelowOneMinuteAndAboveThirtyDays(t *testing.T) {
	e := newEnv(t, "/aquarea")
	c := e.login(t, "/aquarea")
	for _, body := range []string{
		`{"engineMinutes":0,"manualMinutes":5,"configMinutes":10}`,
		`{"engineMinutes":5,"manualMinutes":-1,"configMinutes":10}`,
		`{"engineMinutes":5,"manualMinutes":5,"configMinutes":43201}`,
		`{"engineMinutes":5,"manualMinutes":5}`,
		`{"engineMinutes":5,"manualMinutes":5,"configMinutes":10,"x":1}`,
		`{"engineMinutes":5.5,"manualMinutes":5,"configMinutes":10}`,
	} {
		if w := e.do("PUT", "/aquarea/api/config/timeouts", body, withCookie(c)); w.Code != 400 {
			t.Errorf("%s: %d %s", body, w.Code, w.Body)
		}
	}
	if len(e.rule.order) != 0 {
		t.Fatal("saved")
	}
	w := e.do("PUT", "/aquarea/api/config/timeouts", `{"engineMinutes":1,"manualMinutes":43200,"configMinutes":60}`, withCookie(c))
	if w.Code != 200 {
		t.Fatalf("bounds should be inclusive: %d %s", w.Code, w.Body)
	}
}

func TestTimeoutChangeAffectsOnlyNewCommands(t *testing.T) {
	// The API saves first and then calls the reload hook, which must observe the
	// new values; pending commands keep their expiry (queue behaviour, covered
	// in the device package).
	e := newEnv(t, "/aquarea")
	hook := e.ttl
	c := e.login(t, "/aquarea")
	w := e.do("PUT", "/aquarea/api/config/timeouts", `{"engineMinutes":2,"manualMinutes":3,"configMinutes":60}`, withCookie(c))
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	want := device.Timeouts{Engine: 2 * time.Minute, Manual: 3 * time.Minute, Config: time.Hour}
	if hook.n != 1 || hook.seen != want {
		t.Fatalf("hook n=%d seen=%+v", hook.n, hook.seen)
	}
	if len(e.rule.events) != 1 || e.rule.events[0].Kind != "timeouts_changed" {
		t.Fatalf("events %+v", e.rule.events)
	}
	var got timeoutsJSON
	decode(t, w, &got)
	if got != (timeoutsJSON{2, 3, 60}) {
		t.Fatalf("%+v", got)
	}
}

func TestTimeoutsReloadSurvivesClientDisconnect(t *testing.T) {
	// A client that disconnects right after the save must not stop the reload:
	// the new lifetimes are in the database and must reach the queue too.
	e := newEnv(t, "/aquarea")
	c := e.login(t, "/aquarea")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.rule.afterSaveTimeouts = cancel
	withCtx := func(r *http.Request) { *r = *r.WithContext(ctx) }
	w := e.do("PUT", "/aquarea/api/config/timeouts", `{"engineMinutes":2,"manualMinutes":3,"configMinutes":60}`, withCookie(c), withCtx)
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if e.ttl.n != 1 || e.ttl.ctxErr != nil {
		t.Fatalf("reload n=%d ctx err=%v; want one reload with a live context", e.ttl.n, e.ttl.ctxErr)
	}
}

func TestPutTimeoutsValidatesInFixedOrder(t *testing.T) {
	e := newEnv(t, "/aquarea")
	c := e.login(t, "/aquarea")
	for i := 0; i < 20; i++ {
		w := e.do("PUT", "/aquarea/api/config/timeouts", `{"engineMinutes":0,"manualMinutes":0,"configMinutes":0}`, withCookie(c))
		if !strings.Contains(w.Body.String(), "engineMinutes") {
			t.Fatalf("%s", w.Body)
		}
	}
}
