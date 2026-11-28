package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"golang.org/x/crypto/bcrypt"

	"aquarea-control/internal/device"
	"aquarea-control/internal/store"
)

const (
	testPassword = "correct horse battery"
	testSecret   = "0123456789abcdef0123456789abcdef"
)

var testHash = func() string {
	h, err := bcrypt.GenerateFromPassword([]byte(testPassword), bcrypt.MinCost)
	if err != nil {
		panic(err)
	}
	return string(h)
}()

// --- fakes ---

type fakeCommander struct {
	mu            sync.Mutex
	submitted     []device.Command
	settingsCalls int
	settings      []device.Setting
	settingsErr   error
	block         chan struct{} // when set, Settings waits on it
	nextID        int64
}

func (f *fakeCommander) Submit(_ context.Context, c device.Command) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	f.submitted = append(f.submitted, c)
	return f.nextID, nil
}

func (f *fakeCommander) Settings(context.Context) ([]device.Setting, error) {
	f.mu.Lock()
	f.settingsCalls++
	b := f.block
	f.mu.Unlock()
	if b != nil {
		<-b
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.settingsErr != nil {
		return nil, f.settingsErr
	}
	return append([]device.Setting(nil), f.settings...), nil
}

func (f *fakeCommander) calls() (int, []device.Command) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.settingsCalls, append([]device.Command(nil), f.submitted...)
}

type fakeObserver struct{ obs device.Obs }

func (f *fakeObserver) Latest() device.Obs { return f.obs }

type fakeStore struct {
	mu        sync.Mutex
	latest    *device.State
	history   []device.State
	since     time.Time
	events    []store.Event
	alerts    []store.Alert
	commands  []device.Command
	lastLimit int
	rangeFrom time.Time
	rangeTo   time.Time
}

func (f *fakeStore) LatestState(context.Context) (*device.State, error) { return f.latest, nil }
func (f *fakeStore) StateHistory(_ context.Context, since time.Time) ([]device.State, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.since = since
	return f.history, nil
}
func (f *fakeStore) Events(_ context.Context, limit int) ([]store.Event, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastLimit = limit
	return f.events, nil
}
func (f *fakeStore) Alerts(context.Context) ([]store.Alert, error) { return f.alerts, nil }
func (f *fakeStore) EventsBetween(_ context.Context, from, to time.Time, limit int) ([]store.Event, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rangeFrom, f.rangeTo, f.lastLimit = from, to, limit
	var out []store.Event
	for _, e := range f.events {
		if !e.At.Before(from) && e.At.Before(to) && len(out) < limit {
			out = append(out, e)
		}
	}
	return out, nil
}
func (f *fakeStore) CommandsBetween(_ context.Context, from, to time.Time, limit int) ([]device.Command, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rangeFrom, f.rangeTo, f.lastLimit = from, to, limit
	var out []device.Command
	for _, c := range f.commands {
		if !c.CreatedAt.Before(from) && c.CreatedAt.Before(to) && len(out) < limit {
			out = append(out, c)
		}
	}
	return out, nil
}
func (f *fakeStore) ClearAlerts(context.Context) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := int64(len(f.alerts))
	f.alerts = nil
	return n, nil
}
func (f *fakeStore) Commands(_ context.Context, limit int) ([]device.Command, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastLimit = limit
	return f.commands, nil
}

func (f *fakeStore) Command(_ context.Context, id int64) (*device.Command, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.commands {
		if c.ID == id {
			return &c, nil
		}
	}
	return nil, nil
}

var quiet = log.New(io.Discard, "", 0)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time      { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) Add(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

type env struct {
	srv  *Server
	h    http.Handler
	cmd  *fakeCommander
	obs  *fakeObserver
	st   *fakeStore
	clk  *clock
	rule *fakeRule
	rl   *fakeReloader
	ttl  *ttlHook
	tsk  *fakeTasks
	prc  *fakePrices
	rep  *fakeReporter
	poll *fakePoller
}

func intp(v int) *int { return &v }

func newEnv(t *testing.T, base string) *env {
	t.Helper()
	e := &env{
		cmd: &fakeCommander{settings: []device.Setting{
			{Key: "heat_curve", Reg: 30, Min: -5, Max: 5, Value: intp(0)},
			{Key: "tank_set", Reg: 137, Min: 40, Max: 55, Value: intp(50)},
		}},
		obs:  &fakeObserver{},
		st:   &fakeStore{},
		clk:  &clock{t: time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)},
		rule: newFakeRule(),
		rl:   &fakeReloader{},
		tsk:  &fakeTasks{},
		prc:  &fakePrices{},
		rep:  &fakeReporter{},
		poll: &fakePoller{},
	}
	e.ttl = &ttlHook{rs: e.rule}
	s, err := New(Options{
		BasePath: base, PasswordHash: testHash, SessionSecret: testSecret,
		Commander: e.cmd, Observer: e.obs, Store: e.st, Now: e.clk.Now, Logger: quiet,
		ConfigStore: e.rule, TaskReloader: e.rl, TimeoutsReloader: e.ttl,
		TaskStore: e.tsk, Location: time.UTC, PriceStore: e.prc, TaskReporter: e.rep,
		PollSetter: e.poll, PollDefault: time.Minute,
		Static: fstest.MapFS{
			"index.html":    {Data: []byte("<!doctype html><title>aquarea</title>")},
			"assets/app.js": {Data: []byte("console.log(1)")},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	e.srv, e.h = s, s.Handler()
	return e
}

type reqOpt func(*http.Request)

func withCookie(c *http.Cookie) reqOpt { return func(r *http.Request) { r.AddCookie(c) } }
func withIP(remote string) reqOpt      { return func(r *http.Request) { r.RemoteAddr = remote } }
func withHeader(k, v string) reqOpt    { return func(r *http.Request) { r.Header.Set(k, v) } }

func (e *env) do(method, path, body string, opts ...reqOpt) *httptest.ResponseRecorder {
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	r := httptest.NewRequest(method, path, rd)
	if method != http.MethodGet && method != http.MethodHead {
		r.Header.Set("Content-Type", "application/json")
	}
	for _, o := range opts {
		o(r)
	}
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	return w
}

func sessionCookie(t *testing.T, w *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, c := range w.Result().Cookies() {
		if c.Name == SessionCookie {
			return c
		}
	}
	return nil
}

func (e *env) login(t *testing.T, base string) *http.Cookie {
	t.Helper()
	w := e.do("POST", base+"/api/login", `{"password":"`+testPassword+`"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("login: %d %s", w.Code, w.Body)
	}
	c := sessionCookie(t, w)
	if c == nil {
		t.Fatal("no session cookie")
	}
	return c
}

func decode(t *testing.T, w *httptest.ResponseRecorder, v any) {
	t.Helper()
	if err := json.Unmarshal(w.Body.Bytes(), v); err != nil {
		t.Fatalf("decode %q: %v", w.Body, err)
	}
}

// --- required tests ---

func TestUnauthenticatedGets401(t *testing.T) {
	e := newEnv(t, "/aquarea")
	for _, p := range []string{"state", "history", "events", "settings", "commands"} {
		if w := e.do("GET", "/aquarea/api/"+p, ""); w.Code != http.StatusUnauthorized {
			t.Errorf("GET %s: %d", p, w.Code)
		}
	}
	for p, body := range map[string]string{"power": `{"on":true}`, "mode": `{"mode":"heat"}`, "settings/tank_set": `{"value":45}`} {
		if w := e.do("POST", "/aquarea/api/"+p, body); w.Code != http.StatusUnauthorized {
			t.Errorf("POST %s: %d", p, w.Code)
		}
	}
	if _, subs := e.cmd.calls(); len(subs) != 0 {
		t.Fatalf("submitted without session: %+v", subs)
	}

	good := e.login(t, "/aquarea")
	for _, bad := range []string{"", "x", good.Value + "x", "a.b", strings.Replace(good.Value, ".", "", 1)} {
		c := &http.Cookie{Name: SessionCookie, Value: bad}
		if w := e.do("GET", "/aquarea/api/state", "", withCookie(c)); w.Code != http.StatusUnauthorized {
			t.Errorf("tampered cookie %q: %d", bad, w.Code)
		}
	}
	// A cookie signed with another secret is rejected.
	other, _ := New(Options{BasePath: "/aquarea", PasswordHash: testHash, SessionSecret: strings.Repeat("z", 32),
		Commander: e.cmd, Observer: e.obs, Store: e.st, Now: e.clk.Now, Static: fstest.MapFS{"index.html": {}}})
	foreign := other.newSession(e.clk.Now())
	if w := e.do("GET", "/aquarea/api/state", "", withCookie(&http.Cookie{Name: SessionCookie, Value: foreign})); w.Code != http.StatusUnauthorized {
		t.Errorf("foreign-secret cookie: %d", w.Code)
	}
	if w := e.do("GET", "/aquarea/api/state", "", withCookie(good)); w.Code != http.StatusOK {
		t.Fatalf("valid cookie: %d", w.Code)
	}
	e.clk.Add(12*time.Hour + time.Second)
	if w := e.do("GET", "/aquarea/api/state", "", withCookie(good)); w.Code != http.StatusUnauthorized {
		t.Fatalf("expired cookie: %d", w.Code)
	}
}

func TestLoginSetsSecureHttpOnlyCookie(t *testing.T) {
	e := newEnv(t, "/aquarea")
	w := e.do("POST", "/aquarea/api/login", `{"password":"`+testPassword+`"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	c := sessionCookie(t, w)
	if c == nil {
		t.Fatal("no cookie")
	}
	if !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Path != "/aquarea" || c.MaxAge != 12*3600 {
		t.Fatalf("cookie attributes: %+v", c)
	}
	if strings.Contains(c.Value, testPassword) {
		t.Fatal("password in cookie")
	}
	if w := e.do("GET", "/aquarea/api/state", "", withCookie(c)); w.Code != http.StatusOK {
		t.Fatalf("state with cookie: %d", w.Code)
	}
	// Root base path uses Path=/.
	r := newEnv(t, "/")
	if c := r.login(t, ""); c.Path != "/" {
		t.Fatalf("root path cookie: %q", c.Path)
	}
}

func TestLoginRateLimited(t *testing.T) {
	e := newEnv(t, "/aquarea")
	bad := `{"password":"wrong"}`
	for i := 1; i <= 5; i++ {
		if w := e.do("POST", "/aquarea/api/login", bad); w.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: %d", i, w.Code)
		}
	}
	// 6th attempt in the minute is refused even with the right password.
	w := e.do("POST", "/aquarea/api/login", `{"password":"`+testPassword+`"}`)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("6th attempt: %d", w.Code)
	}
	if ra, err := strconv.Atoi(w.Header().Get("Retry-After")); err != nil || ra < 1 || ra > 60 {
		t.Fatalf("Retry-After %q", w.Header().Get("Retry-After"))
	}
	if sessionCookie(t, w) != nil {
		t.Fatal("cookie set while rate limited")
	}
	// Another client is not affected.
	if w := e.do("POST", "/aquarea/api/login", `{"password":"`+testPassword+`"}`, withIP("198.51.100.7:4000")); w.Code != http.StatusOK {
		t.Fatalf("other client: %d", w.Code)
	}
	// After the window the client may try again.
	e.clk.Add(61 * time.Second)
	if w := e.do("POST", "/aquarea/api/login", `{"password":"`+testPassword+`"}`); w.Code != http.StatusOK {
		t.Fatalf("after window: %d", w.Code)
	}
}

func TestWrongPasswordNeverSetsCookie(t *testing.T) {
	e := newEnv(t, "/aquarea")
	for _, body := range []string{`{"password":"wrong"}`, `{"password":""}`, `{}`, `{"password":"` + strings.Repeat("a", 200) + `"}`, `not json`} {
		w := e.do("POST", "/aquarea/api/login", body, withIP("203.0.113."+strconv.Itoa(len(body)%250)+":1"))
		if w.Code == http.StatusOK || sessionCookie(t, w) != nil || w.Header().Get("Set-Cookie") != "" {
			t.Fatalf("%q: %d cookie %q", body, w.Code, w.Header().Get("Set-Cookie"))
		}
	}
}

func TestModeRejectsUnknownMode(t *testing.T) {
	e := newEnv(t, "/aquarea")
	c := e.login(t, "/aquarea")
	for _, m := range []string{"", "HEAT", "dry", "heat+cool", "tank ", "auto+tank+x"} {
		b, _ := json.Marshal(map[string]string{"mode": m})
		if w := e.do("POST", "/aquarea/api/mode", string(b), withCookie(c)); w.Code != http.StatusBadRequest {
			t.Errorf("mode %q: %d", m, w.Code)
		}
	}
	if _, subs := e.cmd.calls(); len(subs) != 0 {
		t.Fatalf("queued: %+v", subs)
	}
	for _, m := range []string{"heat", "cool", "auto", "tank", "heat+tank", "cool+tank", "auto+tank"} {
		w := e.do("POST", "/aquarea/api/mode", `{"mode":"`+m+`"}`, withCookie(c))
		if w.Code != http.StatusAccepted {
			t.Fatalf("mode %q: %d %s", m, w.Code, w.Body)
		}
		var r struct{ CommandID int64 }
		decode(t, w, &r)
		if r.CommandID == 0 {
			t.Fatalf("no commandId: %s", w.Body)
		}
	}
	_, subs := e.cmd.calls()
	if got := subs[len(subs)-1]; got.Class != device.ClassManual || got.Kind != device.KindMode || got.Value != "auto+tank" {
		t.Fatalf("command %+v", got)
	}
}

func TestSettingOutOfRangeRejectedWithoutESPCall(t *testing.T) {
	e := newEnv(t, "/aquarea")
	c := e.login(t, "/aquarea")
	for _, body := range []string{`{"value":70}`, `{"value":39}`, `{"value":45.5}`, `{"value":"45"}`, `{}`} {
		if w := e.do("POST", "/aquarea/api/settings/tank_set", body, withCookie(c)); w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", body, w.Code)
		}
	}
	for _, key := range []string{"nope", "heat_shift"} {
		if w := e.do("POST", "/aquarea/api/settings/"+key, `{"value":1}`, withCookie(c)); w.Code != http.StatusBadRequest {
			t.Errorf("unknown key %s: %d", key, w.Code)
		}
	}
	calls, subs := e.cmd.calls()
	if len(subs) != 0 {
		t.Fatalf("queued: %+v", subs)
	}
	if calls != 1 {
		t.Fatalf("settings read %d times, want 1 (cached)", calls)
	}
	w := e.do("POST", "/aquarea/api/settings/tank_set", `{"value":55}`, withCookie(c))
	if w.Code != http.StatusAccepted {
		t.Fatalf("in range: %d %s", w.Code, w.Body)
	}
	_, subs = e.cmd.calls()
	if len(subs) != 1 || subs[0].Class != device.ClassConfig || subs[0].Kind != device.KindSetting || subs[0].Key != "tank_set" || subs[0].Value != "55" {
		t.Fatalf("command %+v", subs)
	}
}

func TestSettingsListNeverRefreshes(t *testing.T) {
	e := newEnv(t, "/aquarea")
	c := e.login(t, "/aquarea")
	e.st.commands = []device.Command{
		{ID: 9, Class: device.ClassConfig, Kind: device.KindSetting, Key: "tank_set", Value: "52", Status: device.StatusPending, CreatedAt: e.clk.Now()},
		{ID: 8, Class: device.ClassConfig, Kind: device.KindSetting, Key: "tank_set", Value: "51", Status: device.StatusSuperseded},
		{ID: 7, Class: device.ClassManual, Kind: device.KindMode, Value: "heat", Status: device.StatusApplied},
	}
	for _, q := range []string{"", "?refresh=1", "?refresh=true"} {
		if w := e.do("GET", "/aquarea/api/settings"+q, "", withCookie(c)); w.Code != http.StatusOK {
			t.Fatalf("%q: %d", q, w.Code)
		}
	}
	if calls, _ := e.cmd.calls(); calls != 1 {
		t.Fatalf("ESP settings read %d times within 60 s, want 1", calls)
	}
	w := e.do("GET", "/aquarea/api/settings", "", withCookie(c))
	var r struct {
		Stale    bool
		Settings []struct {
			Key      string
			Min, Max int
			Value    *int
			Command  *struct {
				ID     int64
				Value  string
				Status string
			}
		}
	}
	decode(t, w, &r)
	if r.Stale || len(r.Settings) != 2 || r.Settings[1].Key != "tank_set" || r.Settings[1].Command == nil ||
		r.Settings[1].Command.ID != 9 || r.Settings[1].Command.Status != "pending" || r.Settings[0].Command != nil {
		t.Fatalf("merged settings: %s", w.Body)
	}
	e.clk.Add(61 * time.Second)
	e.do("GET", "/aquarea/api/settings", "", withCookie(c))
	if calls, _ := e.cmd.calls(); calls != 2 {
		t.Fatalf("after 60 s: %d reads, want 2", calls)
	}
}

func TestRoutesServedUnderBasePath(t *testing.T) {
	e := newEnv(t, "/aquarea")
	c := e.login(t, "/aquarea")
	if w := e.do("GET", "/aquarea/api/state", "", withCookie(c)); w.Code != http.StatusOK {
		t.Fatalf("/aquarea/api/state: %d", w.Code)
	}
	for _, p := range []string{"/api/state", "/api/login", "/", "/index.html", "/aquareax/api/state"} {
		method := "GET"
		if strings.HasSuffix(p, "login") {
			method = "POST"
		}
		if w := e.do(method, p, `{"password":"`+testPassword+`"}`, withCookie(c)); w.Code != http.StatusNotFound {
			t.Errorf("%s %s: %d", method, p, w.Code)
		}
	}
	r := newEnv(t, "/")
	rc := r.login(t, "")
	if w := r.do("GET", "/api/state", "", withCookie(rc)); w.Code != http.StatusOK {
		t.Fatalf("root base: %d", w.Code)
	}
}

func TestStaticIndexServedWithBasePath(t *testing.T) {
	e := newEnv(t, "/aquarea")
	for _, p := range []string{"/aquarea/", "/aquarea/control", "/aquarea/history/day"} {
		w := e.do("GET", p, "")
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "<title>aquarea</title>") {
			t.Errorf("%s: %d %q", p, w.Code, w.Body)
		}
		if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
			t.Errorf("%s: content type %q", p, ct)
		}
	}
	if w := e.do("GET", "/aquarea/assets/app.js", ""); w.Code != http.StatusOK || w.Body.String() != "console.log(1)" {
		t.Fatalf("asset: %d %q", w.Code, w.Body)
	}
	if w := e.do("GET", "/aquarea", ""); w.Code != http.StatusMovedPermanently || w.Header().Get("Location") != "/aquarea/" {
		t.Fatalf("bare base: %d %q", w.Code, w.Header().Get("Location"))
	}
	// Unknown API paths are JSON 404s, never the SPA.
	if w := e.do("GET", "/aquarea/api/nope", ""); w.Code != http.StatusNotFound || strings.Contains(w.Body.String(), "<title>") {
		t.Fatalf("api 404: %d %q", w.Code, w.Body)
	}
	// The embedded web/dist is served by default: the built app, or the
	// "UI not built" page when the web build has not run (build output is never
	// committed).
	s, err := New(Options{BasePath: "/aquarea", PasswordHash: testHash, SessionSecret: testSecret,
		Commander: e.cmd, Observer: e.obs, Store: e.st})
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, httptest.NewRequest("GET", "/aquarea/", nil))
	if (w.Code != http.StatusOK && w.Code != http.StatusServiceUnavailable) ||
		!strings.Contains(strings.ToLower(w.Body.String()), "<html") {
		t.Fatalf("embedded index: %d %q", w.Code, w.Body)
	}
}

func TestStaticServesNotBuiltPageWithoutIndex(t *testing.T) {
	e := newEnv(t, "/aquarea")
	s, err := New(Options{BasePath: "/aquarea", PasswordHash: testHash, SessionSecret: testSecret,
		Commander: e.cmd, Observer: e.obs, Store: e.st, Logger: quiet, Static: fstest.MapFS{".gitkeep": {}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/aquarea/", "/aquarea/login", "/aquarea/index.html", "/aquarea/.gitkeep"} {
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, httptest.NewRequest("GET", p, nil))
		body := w.Body.String()
		if w.Code != http.StatusServiceUnavailable {
			t.Errorf("%s: status %d, want 503", p, w.Code)
		}
		if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
			t.Errorf("%s: content type %q", p, ct)
		}
		if !strings.Contains(body, "UI not built") || !strings.Contains(body, "npm run build") {
			t.Errorf("%s: body %q", p, body)
		}
		// The strict CSP forbids inline scripts and styles.
		if strings.Contains(body, "<script") || strings.Contains(body, "<style") || strings.Contains(body, "style=") {
			t.Errorf("%s: page is not CSP-clean: %q", p, body)
		}
		if w.Header().Get("Content-Security-Policy") == "" {
			t.Errorf("%s: no CSP header", p)
		}
	}
	// The API is unaffected.
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, httptest.NewRequest("GET", "/aquarea/api/state", nil))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("api without session: %d", w.Code)
	}
}

func TestServerRefusesEmptyPasswordHash(t *testing.T) {
	base := Options{BasePath: "/", PasswordHash: testHash, SessionSecret: testSecret,
		Commander: &fakeCommander{}, Observer: &fakeObserver{}, Store: &fakeStore{}}
	cases := map[string]func(*Options){
		"empty hash":    func(o *Options) { o.PasswordHash = "" },
		"blank hash":    func(o *Options) { o.PasswordHash = "   " },
		"invalid hash":  func(o *Options) { o.PasswordHash = "not-a-bcrypt-hash" },
		"empty secret":  func(o *Options) { o.SessionSecret = "" },
		"short secret":  func(o *Options) { o.SessionSecret = "short" },
		"bad base path": func(o *Options) { o.BasePath = "aquarea/" },
		"nil commander": func(o *Options) { o.Commander = nil },
		"nil observer":  func(o *Options) { o.Observer = nil },
		"nil store":     func(o *Options) { o.Store = nil },
	}
	for name, mut := range cases {
		o := base
		mut(&o)
		if _, err := New(o); err == nil {
			t.Errorf("%s: New accepted it", name)
		}
	}
	if _, err := New(base); err != nil {
		t.Fatalf("valid options: %v", err)
	}
}

// --- further behaviour ---

func TestStateChangingRequestsRequireJSON(t *testing.T) {
	e := newEnv(t, "/aquarea")
	c := e.login(t, "/aquarea")
	for _, ct := range []string{"", "text/plain", "application/x-www-form-urlencoded", "multipart/form-data; boundary=x"} {
		for _, p := range []string{"login", "logout", "mode", "power", "settings/tank_set", "reset_error"} {
			w := e.do("POST", "/aquarea/api/"+p, `{"mode":"heat","on":true,"value":45}`, withCookie(c), withHeader("Content-Type", ct))
			if w.Code != http.StatusUnsupportedMediaType {
				t.Errorf("%s with %q: %d", p, ct, w.Code)
			}
		}
	}
	if _, subs := e.cmd.calls(); len(subs) != 0 {
		t.Fatalf("queued: %+v", subs)
	}
	if w := e.do("POST", "/aquarea/api/mode", `{"mode":"heat"}`, withCookie(c), withHeader("Content-Type", "application/json; charset=utf-8")); w.Code != http.StatusAccepted {
		t.Fatalf("json with charset: %d", w.Code)
	}
}

func TestPowerSubmitsManualCommand(t *testing.T) {
	e := newEnv(t, "/aquarea")
	c := e.login(t, "/aquarea")
	for body, want := range map[string]string{`{"on":true}`: "1", `{"on":false}`: "0"} {
		w := e.do("POST", "/aquarea/api/power", body, withCookie(c))
		if w.Code != http.StatusAccepted {
			t.Fatalf("%s: %d", body, w.Code)
		}
		_, subs := e.cmd.calls()
		if got := subs[len(subs)-1]; got.Class != device.ClassManual || got.Kind != device.KindPower || got.Value != want {
			t.Fatalf("%s: %+v", body, got)
		}
	}
	for _, body := range []string{`{}`, `{"on":"yes"}`, `{"on":1}`, `{"on":true,"x":1}`, `{"on":true}{"on":false}`} {
		if w := e.do("POST", "/aquarea/api/power", body, withCookie(c)); w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", body, w.Code)
		}
	}
}

func TestLogoutClearsCookieAndRevokesSession(t *testing.T) {
	e := newEnv(t, "/aquarea")
	c := e.login(t, "/aquarea")
	e.clk.Add(time.Second)
	w := e.do("POST", "/aquarea/api/logout", `{}`, withCookie(c))
	if w.Code != http.StatusNoContent {
		t.Fatalf("logout: %d", w.Code)
	}
	cleared := sessionCookie(t, w)
	if cleared == nil || cleared.MaxAge >= 0 || cleared.Value != "" || cleared.Path != "/aquarea" || !cleared.Secure || !cleared.HttpOnly {
		t.Fatalf("cleared cookie: %+v", cleared)
	}
	if w := e.do("GET", "/aquarea/api/state", "", withCookie(c)); w.Code != http.StatusUnauthorized {
		t.Fatalf("old cookie after logout: %d", w.Code)
	}
	e.clk.Add(time.Second)
	n := e.login(t, "/aquarea")
	if w := e.do("GET", "/aquarea/api/state", "", withCookie(n)); w.Code != http.StatusOK {
		t.Fatalf("new login after logout: %d", w.Code)
	}
}

func TestLoginGlobalFailureCap(t *testing.T) {
	e := newEnv(t, "/aquarea")
	for i := 0; i < 20; i++ {
		ip := "198.51.100." + strconv.Itoa(i/4+1) + ":1"
		if w := e.do("POST", "/aquarea/api/login", `{"password":"x"}`, withIP(ip)); w.Code != http.StatusUnauthorized {
			t.Fatalf("failure %d: %d", i, w.Code)
		}
	}
	w := e.do("POST", "/aquarea/api/login", `{"password":"`+testPassword+`"}`, withIP("203.0.113.50:1"))
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Fatalf("over global cap: %d", w.Code)
	}
	e.clk.Add(61 * time.Second)
	if w := e.do("POST", "/aquarea/api/login", `{"password":"`+testPassword+`"}`, withIP("203.0.113.50:1")); w.Code != http.StatusOK {
		t.Fatalf("after window: %d", w.Code)
	}
}

func TestClientIPFromXRealIPOnlyBehindLocalProxy(t *testing.T) {
	// Behind nginx on the same host: X-Real-IP distinguishes clients.
	e := newEnv(t, "/aquarea")
	for i := 0; i < 5; i++ {
		e.do("POST", "/aquarea/api/login", `{"password":"x"}`, withIP("127.0.0.1:5000"), withHeader("X-Real-IP", "198.51.100.1"))
	}
	if w := e.do("POST", "/aquarea/api/login", `{"password":"x"}`, withIP("127.0.0.1:5000"), withHeader("X-Real-IP", "198.51.100.1")); w.Code != http.StatusTooManyRequests {
		t.Fatalf("same real ip: %d", w.Code)
	}
	if w := e.do("POST", "/aquarea/api/login", `{"password":"x"}`, withIP("10.0.0.2:5000"), withHeader("X-Real-IP", "198.51.100.2")); w.Code != http.StatusUnauthorized {
		t.Fatalf("other real ip via private proxy: %d", w.Code)
	}
	// A public client cannot spoof X-Real-IP to escape its limit.
	p := newEnv(t, "/aquarea")
	for i := 0; i < 5; i++ {
		p.do("POST", "/aquarea/api/login", `{"password":"x"}`, withIP("203.0.113.9:1"), withHeader("X-Real-IP", "192.0.2."+strconv.Itoa(i+1)))
	}
	if w := p.do("POST", "/aquarea/api/login", `{"password":"x"}`, withIP("203.0.113.9:1"), withHeader("X-Real-IP", "192.0.2.99")); w.Code != http.StatusTooManyRequests {
		t.Fatalf("spoofed X-Real-IP: %d", w.Code)
	}
}

func TestConcurrentWrongLoginsCannotExceedLimit(t *testing.T) {
	e := newEnv(t, "/aquarea")
	var unauthorized atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 30; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if w := e.do("POST", "/aquarea/api/login", `{"password":"x"}`); w.Code == http.StatusUnauthorized {
				unauthorized.Add(1)
			}
		}()
	}
	wg.Wait()
	if n := unauthorized.Load(); n != 5 {
		t.Fatalf("%d password checks ran, want 5", n)
	}
}

func TestSecurityHeadersAndNoStore(t *testing.T) {
	e := newEnv(t, "/aquarea")
	c := e.login(t, "/aquarea")
	for _, p := range []string{"/aquarea/api/state", "/aquarea/"} {
		w := e.do("GET", p, "", withCookie(c))
		h := w.Header()
		if h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Referrer-Policy") != "same-origin" ||
			!strings.Contains(h.Get("Content-Security-Policy"), "default-src 'self'") ||
			!strings.Contains(h.Get("Content-Security-Policy"), "frame-ancestors 'none'") {
			t.Errorf("%s headers: %v", p, h)
		}
	}
	for _, w := range []*httptest.ResponseRecorder{
		e.do("GET", "/aquarea/api/state", "", withCookie(c)),
		e.do("GET", "/aquarea/api/state", ""),
		e.do("POST", "/aquarea/api/login", `{"password":"x"}`, withIP("198.51.100.200:1")),
	} {
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("api Cache-Control %q", w.Header().Get("Cache-Control"))
		}
		if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
			t.Errorf("api content type %q", ct)
		}
	}
}

func TestEventsAndCommandsRange(t *testing.T) {
	e := newEnv(t, "/aquarea")
	c := e.login(t, "/aquarea")
	t0 := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	// 2001 events and commands inside [t0, t0+1h), one at the excluded end.
	for i := 0; i < 2001; i++ {
		at := t0.Add(time.Duration(i) * time.Second)
		e.st.events = append(e.st.events, store.Event{ID: int64(i + 1), At: at, Kind: "k"})
		e.st.commands = append(e.st.commands, device.Command{ID: int64(i + 1), CreatedAt: at, ExpiresAt: at})
	}
	end := t0.Add(time.Hour)
	e.st.events = append(e.st.events, store.Event{ID: 9999, At: end, Kind: "k"})
	q := "?from=2026-11-20T12:00:00Z&to=2026-11-20T13:00:00Z"
	var ev struct {
		Events    []struct{ ID int64 }
		Truncated bool
	}
	decode(t, e.do("GET", "/aquarea/api/events"+q, "", withCookie(c)), &ev)
	if len(ev.Events) != 2000 || !ev.Truncated || e.st.lastLimit != 2001 || !e.st.rangeFrom.Equal(t0) || !e.st.rangeTo.Equal(end) {
		t.Fatalf("events: %d truncated=%v limit=%d %v..%v", len(ev.Events), ev.Truncated, e.st.lastLimit, e.st.rangeFrom, e.st.rangeTo)
	}
	var cm struct {
		Commands  []struct{ ID int64 }
		Truncated bool
	}
	decode(t, e.do("GET", "/aquarea/api/commands"+q, "", withCookie(c)), &cm)
	if len(cm.Commands) != 2000 || !cm.Truncated {
		t.Fatalf("commands: %d truncated=%v", len(cm.Commands), cm.Truncated)
	}
	// Exactly 2000 in range is not truncated (a +02:00 offset is accepted).
	e.st.events = e.st.events[1:]
	decode(t, e.do("GET", "/aquarea/api/events?from=2026-11-20T14:00:00%2B02:00&to=2026-11-20T13:00:00Z", "", withCookie(c)), &ev)
	if len(ev.Events) != 2000 || ev.Truncated {
		t.Fatalf("exactly 2000: %d truncated=%v", len(ev.Events), ev.Truncated)
	}
	for _, bad := range []string{
		"?from=2026-11-20T12:00:00Z",
		"?to=2026-11-20T12:00:00Z",
		"?from=yesterday&to=2026-11-20T12:00:00Z",
		"?from=2026-11-20T13:00:00Z&to=2026-11-20T12:00:00Z",
		"?from=2026-11-20T12:00:00Z&to=2026-11-20T12:00:00Z",
	} {
		for _, path := range []string{"/aquarea/api/events", "/aquarea/api/commands"} {
			if w := e.do("GET", path+bad, "", withCookie(c)); w.Code != 400 {
				t.Fatalf("%s%s: %d", path, bad, w.Code)
			}
		}
	}
	// Without from/to: the latest-N path, unchanged.
	decode(t, e.do("GET", "/aquarea/api/events?limit=5", "", withCookie(c)), &ev)
	if e.st.lastLimit != 5 || ev.Truncated {
		t.Fatalf("latest: limit=%d truncated=%v", e.st.lastLimit, ev.Truncated)
	}
}

func TestClearAlerts(t *testing.T) {
	e := newEnv(t, "/aquarea")
	c := e.login(t, "/aquarea")
	at := e.clk.Now()
	e.st.alerts = []store.Alert{{Key: "a", Message: "x", Since: at}, {Key: "b", Message: "y", Since: at}}
	w := e.do("POST", "/aquarea/api/alerts/clear", "{}", withCookie(c))
	var r struct{ Cleared int64 }
	decode(t, w, &r)
	if r.Cleared != 2 || len(e.st.alerts) != 0 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if len(e.rule.events) != 1 || e.rule.events[0].Kind != "alerts_cleared" {
		t.Fatalf("events: %+v", e.rule.events)
	}
	// Nothing to clear: no History event.
	w = e.do("POST", "/aquarea/api/alerts/clear", "{}", withCookie(c))
	decode(t, w, &r)
	if r.Cleared != 0 || len(e.rule.events) != 1 {
		t.Fatalf("%s %+v", w.Body, e.rule.events)
	}
	if w := e.do("POST", "/aquarea/api/alerts/clear", "{}"); w.Code != 401 {
		t.Fatalf("no session: %d", w.Code)
	}
}

func TestStateIncludesObsAndAlerts(t *testing.T) {
	e := newEnv(t, "/aquarea")
	c := e.login(t, "/aquarea")
	at := e.clk.Now()
	e.obs.obs = device.Obs{State: &device.State{At: at, Power: true, Mode: "heat", TankTemp: 47, Valid: true, TankAgeSeconds: 5}, Fresh: true, TankSet: intp(50)}
	e.st.alerts = []store.Alert{{Key: "stale", Message: "no data", Since: at}}
	w := e.do("GET", "/aquarea/api/state", "", withCookie(c))
	var r struct {
		State *struct {
			Power    bool
			Mode     string
			TankTemp float64
		}
		Fresh, Unreachable bool
		TankSet            *int
		Alerts             []struct{ Key, Message string }
	}
	decode(t, w, &r)
	if r.State == nil || !r.State.Power || r.State.Mode != "heat" || r.State.TankTemp != 47 || !r.Fresh || r.TankSet == nil || *r.TankSet != 50 ||
		len(r.Alerts) != 1 || r.Alerts[0].Key != "stale" {
		t.Fatalf("%s", w.Body)
	}
	// Before the first poll the last stored state is shown, never fresh.
	e.obs.obs = device.Obs{Unreachable: true}
	e.st.latest = &device.State{At: at, Mode: "tank", TankTemp: 30, Valid: true}
	w = e.do("GET", "/aquarea/api/state", "", withCookie(c))
	decode(t, w, &r)
	if r.State == nil || r.State.Mode != "tank" || r.Fresh || !r.Unreachable {
		t.Fatalf("fallback: %s", w.Body)
	}
}

func TestListLimitsClamped(t *testing.T) {
	e := newEnv(t, "/aquarea")
	c := e.login(t, "/aquarea")
	for q, want := range map[string]int{"": 100, "?limit=5": 5, "?limit=0": 1, "?limit=-3": 100, "?limit=abc": 100, "?limit=5000": 1000} {
		for _, p := range []string{"events", "commands"} {
			if w := e.do("GET", "/aquarea/api/"+p+q, "", withCookie(c)); w.Code != http.StatusOK {
				t.Fatalf("%s%s: %d", p, q, w.Code)
			}
			if e.st.lastLimit != want {
				t.Errorf("%s%s: limit %d, want %d", p, q, e.st.lastLimit, want)
			}
		}
	}
	for q, want := range map[string]time.Duration{"": 24 * time.Hour, "?hours=2": 2 * time.Hour, "?hours=0": time.Hour, "?hours=-1": 24 * time.Hour, "?hours=x": 24 * time.Hour, "?hours=999": 168 * time.Hour} {
		e.do("GET", "/aquarea/api/history"+q, "", withCookie(c))
		if got := e.clk.Now().Sub(e.st.since); got != want {
			t.Errorf("history%s: %v, want %v", q, got, want)
		}
	}
	w := e.do("GET", "/aquarea/api/events", "", withCookie(c))
	if strings.TrimSpace(w.Body.String()) != `{"events":[]}` {
		t.Fatalf("empty events: %s", w.Body)
	}
}

func TestSettingsSingleFlight(t *testing.T) {
	e := newEnv(t, "/aquarea")
	c := e.login(t, "/aquarea")
	e.cmd.block = make(chan struct{})
	var wg sync.WaitGroup
	codes := make([]int, 5)
	for i := range codes {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			codes[i] = e.do("GET", "/aquarea/api/settings", "", withCookie(c)).Code
		}(i)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		if n, _ := e.cmd.calls(); n >= 1 || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond) // let the other requests join the flight
	close(e.cmd.block)
	wg.Wait()
	if n, _ := e.cmd.calls(); n != 1 {
		t.Fatalf("%d ESP reads for concurrent requests, want 1", n)
	}
	for i, code := range codes {
		if code != http.StatusOK {
			t.Fatalf("request %d: %d", i, code)
		}
	}
}

func TestSettingsStaleOrUnavailableWhenESPFails(t *testing.T) {
	e := newEnv(t, "/aquarea")
	c := e.login(t, "/aquarea")
	e.cmd.settingsErr = errors.New("esp down")
	w := e.do("GET", "/aquarea/api/settings", "", withCookie(c))
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), `"error"`) {
		t.Fatalf("no cache: %d %s", w.Code, w.Body)
	}
	if w := e.do("POST", "/aquarea/api/settings/tank_set", `{"value":45}`, withCookie(c)); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("write without limits: %d", w.Code)
	}
	e.cmd.settingsErr = nil
	e.clk.Add(time.Minute)
	if w := e.do("GET", "/aquarea/api/settings", "", withCookie(c)); w.Code != http.StatusOK {
		t.Fatalf("recovered: %d", w.Code)
	}
	e.cmd.settingsErr = errors.New("esp down")
	e.clk.Add(61 * time.Second)
	w = e.do("GET", "/aquarea/api/settings", "", withCookie(c))
	var r struct {
		Stale    bool
		Settings []struct{ Key string }
	}
	decode(t, w, &r)
	if w.Code != http.StatusOK || !r.Stale || len(r.Settings) != 2 {
		t.Fatalf("stale cache: %d %s", w.Code, w.Body)
	}
}

func TestSettingsHideRegister138(t *testing.T) {
	e := newEnv(t, "/aquarea")
	e.cmd.settings = append(e.cmd.settings, device.Setting{Key: "heat_shift", Reg: 138, Min: -5, Max: 5})
	c := e.login(t, "/aquarea")
	w := e.do("GET", "/aquarea/api/settings", "", withCookie(c))
	if strings.Contains(w.Body.String(), "heat_shift") || strings.Contains(w.Body.String(), "138") {
		t.Fatalf("register 138 exposed: %s", w.Body)
	}
	if w := e.do("POST", "/aquarea/api/settings/heat_shift", `{"value":0}`, withCookie(c)); w.Code != http.StatusBadRequest {
		t.Fatalf("write 138: %d", w.Code)
	}
	if err := e.srv.CheckLimit("heat_shift", 0); err == nil {
		t.Fatal("CheckLimit allowed register 138")
	}
}

func TestCheckLimitUsesCachedSettings(t *testing.T) {
	e := newEnv(t, "/aquarea")
	// No cache yet: the value was validated at submission, allow it.
	if err := e.srv.CheckLimit("tank_set", 45); err != nil {
		t.Fatalf("no cache: %v", err)
	}
	c := e.login(t, "/aquarea")
	e.do("GET", "/aquarea/api/settings", "", withCookie(c))
	if err := e.srv.CheckLimit("tank_set", 45); err != nil {
		t.Fatalf("in range: %v", err)
	}
	if err := e.srv.CheckLimit("tank_set", 39); err == nil {
		t.Fatal("below min accepted")
	}
	if err := e.srv.CheckLimit("gone", 1); err == nil {
		t.Fatal("unknown key accepted")
	}
	if n, _ := e.cmd.calls(); n != 1 {
		t.Fatalf("CheckLimit read the ESP: %d reads", n)
	}
}

func TestLogoutWithoutValidSessionDoesNotRevoke(t *testing.T) {
	e := newEnv(t, "/aquarea")
	owner := e.login(t, "/aquarea")
	e.clk.Add(time.Second)

	other, _ := New(Options{BasePath: "/aquarea", PasswordHash: testHash, SessionSecret: strings.Repeat("z", 32),
		Commander: e.cmd, Observer: e.obs, Store: e.st, Now: e.clk.Now, Logger: quiet, Static: fstest.MapFS{"index.html": {}}})
	expired := e.srv.newSession(e.clk.Now().Add(-13 * time.Hour))
	attempts := map[string][]reqOpt{
		"no cookie":       nil,
		"tampered cookie": {withCookie(&http.Cookie{Name: SessionCookie, Value: owner.Value + "x"})},
		"foreign cookie":  {withCookie(&http.Cookie{Name: SessionCookie, Value: other.newSession(e.clk.Now())})},
		"expired cookie":  {withCookie(&http.Cookie{Name: SessionCookie, Value: expired})},
	}
	for name, opts := range attempts {
		w := e.do("POST", "/aquarea/api/logout", `{}`, opts...)
		if w.Code != http.StatusNoContent {
			t.Errorf("%s: logout %d", name, w.Code)
		}
		if c := sessionCookie(t, w); c == nil || c.MaxAge >= 0 {
			t.Errorf("%s: cookie not cleared: %+v", name, c)
		}
		e.clk.Add(time.Second)
		if w := e.do("GET", "/aquarea/api/state", "", withCookie(owner)); w.Code != http.StatusOK {
			t.Fatalf("%s: owner session revoked by an unauthenticated logout: %d", name, w.Code)
		}
	}
}

func TestCommandByID(t *testing.T) {
	e := newEnv(t, "/aquarea")
	c := e.login(t, "/aquarea")
	created := e.clk.Now()
	e.st.commands = []device.Command{
		{ID: 42, Class: device.ClassConfig, Kind: device.KindSetting, Key: "tank_set", Value: "52",
			Status: device.StatusPending, CreatedAt: created, ExpiresAt: created.Add(time.Hour)},
		{ID: 41, Class: device.ClassManual, Kind: device.KindMode, Value: "tank", Status: device.StatusFailed, Result: "timeout"},
	}
	w := e.do("GET", "/aquarea/api/commands/42", "", withCookie(c))
	if w.Code != http.StatusOK {
		t.Fatalf("known id: %d %s", w.Code, w.Body)
	}
	var got map[string]any
	decode(t, w, &got)
	want := map[string]any{"id": 42.0, "class": "config", "kind": "setting", "key": "tank_set", "value": "52",
		"status": "pending", "result": "", "createdAt": created.UTC().Format(time.RFC3339),
		"expiresAt": created.Add(time.Hour).UTC().Format(time.RFC3339)}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %v, want %v", k, got[k], v)
		}
	}
	if w := e.do("GET", "/aquarea/api/commands/41", "", withCookie(c)); w.Code != http.StatusOK ||
		!strings.Contains(w.Body.String(), `"result":"timeout"`) {
		t.Fatalf("failed command: %d %s", w.Code, w.Body)
	}
	if w := e.do("GET", "/aquarea/api/commands/7", "", withCookie(c)); w.Code != http.StatusNotFound {
		t.Fatalf("unknown id: %d", w.Code)
	}
	for _, bad := range []string{"abc", "-1", "0", "1.5", "99999999999999999999"} {
		if w := e.do("GET", "/aquarea/api/commands/"+bad, "", withCookie(c)); w.Code != http.StatusBadRequest {
			t.Errorf("id %q: %d, want 400", bad, w.Code)
		}
	}
	if w := e.do("GET", "/aquarea/api/commands/42", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("no session: %d", w.Code)
	}
	if w := e.do("GET", "/api/commands/42", "", withCookie(c)); w.Code != http.StatusNotFound {
		t.Fatalf("outside base path: %d", w.Code)
	}
}

func TestStateIncludesErrorCodes(t *testing.T) {
	e := newEnv(t, "/aquarea")
	c := e.login(t, "/aquarea")
	e.obs.obs = device.Obs{State: &device.State{At: e.clk.Now(), Power: true, Mode: "heat", Valid: false, ErrorCode: intp(38)}}
	w := e.do("GET", "/aquarea/api/state", "", withCookie(c))
	var r struct {
		State map[string]json.RawMessage
	}
	decode(t, w, &r)
	if got := string(r.State["errorCode"]); got != "38" {
		t.Errorf("errorCode = %s, want 38 (%s)", got, w.Body)
	}
	if got, ok := r.State["lastErrorCode"]; !ok || string(got) != "null" {
		t.Errorf("lastErrorCode = %s (present %v), want null", got, ok)
	}
}

func TestResetErrorSubmitsManualCommand(t *testing.T) {
	e := newEnv(t, "/aquarea")
	if w := e.do("POST", "/aquarea/api/reset_error", `{}`); w.Code != http.StatusUnauthorized {
		t.Fatalf("no session: %d", w.Code)
	}
	c := e.login(t, "/aquarea")
	w := e.do("POST", "/aquarea/api/reset_error", `{}`, withCookie(c))
	if w.Code != http.StatusAccepted {
		t.Fatalf("reset: %d %s", w.Code, w.Body)
	}
	_, subs := e.cmd.calls()
	if got := subs[len(subs)-1]; got.Class != device.ClassManual || got.Kind != device.KindResetError || got.Value != "" || got.Key != "" {
		t.Fatalf("submitted %+v", got)
	}
	for _, body := range []string{`{"x":1}`, ``, `{}{}`} {
		if w := e.do("POST", "/aquarea/api/reset_error", body, withCookie(c)); w.Code != http.StatusBadRequest {
			t.Errorf("%q: %d, want 400", body, w.Code)
		}
	}
}

func TestStateIncludesReadings(t *testing.T) {
	e := newEnv(t, "/aquarea")
	c := e.login(t, "/aquarea")
	yes := true
	e.obs.obs = device.Obs{State: &device.State{At: e.clk.Now(), Power: true, Mode: "heat", Valid: true,
		OutdoorTemp: intp(-4), FlowTemp: intp(38), ReturnTemp: intp(33), CompressorHz: intp(42),
		Defrost: &yes, HeatPowerW: intp(1236), TankPowerW: intp(0)}}
	w := e.do("GET", "/aquarea/api/state", "", withCookie(c))
	var r struct{ State map[string]json.RawMessage }
	decode(t, w, &r)
	for k, want := range map[string]string{"outdoorTemp": "-4", "flowTemp": "38", "returnTemp": "33", "compressorHz": "42",
		"defrost": "true", "heatPowerW": "1236", "tankPowerW": "0", "coolPowerW": "null"} {
		if got, ok := r.State[k]; !ok || string(got) != want {
			t.Errorf("%s = %s (present %v), want %s", k, got, ok, want)
		}
	}
}

func TestQuietAndHeaterSubmitManualCommands(t *testing.T) {
	e := newEnv(t, "/aquarea")
	c := e.login(t, "/aquarea")
	for _, kind := range []string{device.KindQuiet, device.KindHeater} {
		for body, want := range map[string]string{`{"on":true}`: "1", `{"on":false}`: "0"} {
			w := e.do("POST", "/aquarea/api/"+kind, body, withCookie(c))
			if w.Code != http.StatusAccepted {
				t.Fatalf("%s %s: %d", kind, body, w.Code)
			}
			_, subs := e.cmd.calls()
			if got := subs[len(subs)-1]; got.Class != device.ClassManual || got.Kind != kind || got.Value != want {
				t.Fatalf("%s %s: %+v", kind, body, got)
			}
		}
		if w := e.do("POST", "/aquarea/api/"+kind, `{"on":"yes"}`, withCookie(c)); w.Code != http.StatusBadRequest {
			t.Errorf("%s bad body: %d", kind, w.Code)
		}
		if w := e.do("POST", "/aquarea/api/"+kind, `{"on":true}`); w.Code != http.StatusUnauthorized {
			t.Errorf("%s without login: %d", kind, w.Code)
		}
	}
}

func TestStateIncludesQuietAndHeater(t *testing.T) {
	e := newEnv(t, "/aquarea")
	c := e.login(t, "/aquarea")
	yes, no := true, false
	e.obs.obs = device.Obs{State: &device.State{At: e.clk.Now(), Power: true, Mode: "heat", Valid: true, Quiet: &yes, Heater: &no}}
	var r struct{ State map[string]json.RawMessage }
	decode(t, e.do("GET", "/aquarea/api/state", "", withCookie(c)), &r)
	if string(r.State["quiet"]) != "true" || string(r.State["heater"]) != "false" {
		t.Fatalf("quiet %s heater %s", r.State["quiet"], r.State["heater"])
	}
	e.obs.obs = device.Obs{State: &device.State{At: e.clk.Now(), Power: true, Mode: "heat", Valid: true}}
	decode(t, e.do("GET", "/aquarea/api/state", "", withCookie(c)), &r)
	if string(r.State["quiet"]) != "null" || string(r.State["heater"]) != "null" {
		t.Fatalf("unknown: quiet %s heater %s, want null", r.State["quiet"], r.State["heater"])
	}
}
