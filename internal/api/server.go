// Package api is the HTTP interface: owner login, state and history, manual
// control through the device queue, and the embedded web app, all served under
// the configured base path.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"mime"
	"net/http"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	"aquarea-control/internal/automation"
	"aquarea-control/internal/device"
	"aquarea-control/internal/prices"
	"aquarea-control/internal/store"
	"aquarea-control/web"
)

// Commander queues writes and reads the ESP settings list (device.Queue).
type Commander interface {
	Submit(ctx context.Context, c device.Command) (int64, error)
	Settings(ctx context.Context) ([]device.Setting, error)
}

// Observer gives the latest poll observation (device.Poller).
type Observer interface {
	Latest() device.Obs
}

// Store is the read side of persistence the API needs (store.PG).
type Store interface {
	LatestState(ctx context.Context) (*device.State, error)
	StateHistory(ctx context.Context, since time.Time) ([]device.State, error)
	Events(ctx context.Context, limit int) ([]store.Event, error)
	// EventsBetween and CommandsBetween return the rows in [from, to), newest first.
	EventsBetween(ctx context.Context, from, to time.Time, limit int) ([]store.Event, error)
	CommandsBetween(ctx context.Context, from, to time.Time, limit int) ([]device.Command, error)
	Alerts(ctx context.Context) ([]store.Alert, error)
	// ClearAlerts removes every alert and returns how many there were.
	ClearAlerts(ctx context.Context) (int64, error)
	Commands(ctx context.Context, limit int) ([]device.Command, error)
	// Command returns one command, or nil when the id is unknown.
	Command(ctx context.Context, id int64) (*device.Command, error)
}

// ConfigStore is the persistence the timeouts endpoints need (store.PG).
type ConfigStore interface {
	Timeouts(ctx context.Context) (device.Timeouts, error)
	SaveTimeouts(ctx context.Context, t device.Timeouts) error
	Protection(ctx context.Context) (time.Duration, error)
	SaveProtection(ctx context.Context, d time.Duration) error
	// PollInterval is how often the heat pump is read (ok false: not set).
	PollInterval(ctx context.Context) (time.Duration, bool, error)
	SavePollInterval(ctx context.Context, d time.Duration) error
	// Maintenance is maintenance mode (zero value: off).
	Maintenance(ctx context.Context) (automation.Maintenance, error)
	SaveMaintenance(ctx context.Context, m automation.Maintenance) error
	LogEvent(ctx context.Context, kind, message string, data map[string]any) error
}

// TaskReloader wakes the task engine after a task changed (automation.Runner).
type TaskReloader interface{ Reload() }

// TaskReporter builds and logs a task report (automation.Runner).
type TaskReporter interface {
	TaskReport(ctx context.Context) (automation.Report, error)
}

// TimeoutsReloader makes the command queue pick up new lifetimes.
type TimeoutsReloader interface{ Reload(ctx context.Context) }

// PollSetter changes how often the heat pump is read (device.Poller).
type PollSetter interface{ SetInterval(d time.Duration) }

// Options configures a Server.
type Options struct {
	// BasePath is "/" or "/seg[/seg]" without a trailing slash (config.Load
	// normalises it). Every route and static file is served only below it.
	BasePath string
	// PasswordHash is the owner's bcrypt hash; SessionSecret keys the session
	// HMAC and must be at least 32 bytes.
	PasswordHash  string
	SessionSecret string

	Commander Commander
	Observer  Observer
	Store     Store

	// Timeouts endpoints; when ConfigStore is nil they answer 503. The reloaders are
	// optional.
	ConfigStore  ConfigStore
	TaskReloader TaskReloader
	// TaskReporter answers POST /api/tasks/report; nil: 503.
	TaskReporter     TaskReporter
	TimeoutsReloader TimeoutsReloader
	// PollSetter applies a new refresh interval at once; PollDefault is the
	// interval when the owner has not set one (POLL_INTERVAL).
	PollSetter  PollSetter
	PollDefault time.Duration

	// Task endpoints; when TaskStore is nil they answer 503. Location is the
	// zone task times are read in (nil means UTC).
	TaskStore TaskStore
	// TaskPrices gives price conditions their prices (next start times); nil:
	// built from PriceStore, or prices unknown without one.
	TaskPrices func(ctx context.Context) automation.PriceLookup
	Location   *time.Location

	// Price and display endpoints; when PriceStore is nil they answer 503.
	PriceStore PriceStore
	// PriceRefresher serves the Refresh button; nil answers 503 (fetching off).
	PriceRefresher PriceRefresher
	// PriceDefaultURL gives a price provider's default URL (shown on
	// Settings); nil uses the providers' own defaults.
	PriceDefaultURL func(provider string) string

	// Static is the web app; nil means the embedded web/dist.
	Static fs.FS
	Now    func() time.Time
	Logger *log.Logger
}

const (
	minSecretLen = 32
	maxBodyBytes = 4 << 10
	sessionTTL   = 12 * time.Hour
)

// Server is the HTTP API. Create it with New.
type Server struct {
	base       string // "" for root, else "/seg..."
	hash       []byte
	secret     []byte
	cmd        Commander
	obs        Observer
	st         Store
	cfgStore   ConfigStore
	tasks      TaskStore
	prices     PriceStore
	taskPrices func(ctx context.Context) automation.PriceLookup

	priceRefresh PriceRefresher
	priceDefURL  func(provider string) string
	refreshMu    sync.Mutex
	lastRefresh  time.Time
	loc          *time.Location
	taskRL       TaskReloader
	reporter     TaskReporter
	ttlRL        TimeoutsReloader
	poller       PollSetter
	pollDefault  time.Duration
	static       fs.FS
	now          func() time.Time
	log          *log.Logger

	sessions sessionState
	limiter  *loginLimiter
	settings *settingsCache
	handler  http.Handler
}

// New validates the options and builds the server. It refuses an empty or
// invalid password hash and an empty or short session secret.
func New(o Options) (*Server, error) {
	hash := strings.TrimSpace(o.PasswordHash)
	if hash == "" {
		return nil, errors.New("api: owner password hash is empty")
	}
	if _, err := bcrypt.Cost([]byte(hash)); err != nil {
		return nil, fmt.Errorf("api: owner password hash is not a bcrypt hash: %w", err)
	}
	if len(o.SessionSecret) < minSecretLen {
		return nil, fmt.Errorf("api: session secret must be at least %d bytes", minSecretLen)
	}
	base := o.BasePath
	if base == "" || base[0] != '/' || (base != "/" && strings.HasSuffix(base, "/")) ||
		strings.Contains(base, "//") || strings.ContainsAny(base, "{}? #\\") {
		return nil, fmt.Errorf("api: invalid base path %q", o.BasePath)
	}
	if o.Commander == nil || o.Observer == nil || o.Store == nil {
		return nil, errors.New("api: commander, observer and store are required")
	}
	if base == "/" {
		base = ""
	}
	s := &Server{
		base: base, hash: []byte(hash), secret: []byte(o.SessionSecret),
		cmd: o.Commander, obs: o.Observer, st: o.Store,
		cfgStore: o.ConfigStore, taskRL: o.TaskReloader, reporter: o.TaskReporter, ttlRL: o.TimeoutsReloader, poller: o.PollSetter, pollDefault: o.PollDefault,
		tasks: o.TaskStore, loc: o.Location, prices: o.PriceStore, priceRefresh: o.PriceRefresher, priceDefURL: o.PriceDefaultURL,
		static: o.Static, now: o.Now, log: o.Logger, taskPrices: o.TaskPrices,
	}
	if s.static == nil {
		s.static = web.Dist()
	}
	if s.now == nil {
		s.now = time.Now
	}
	if s.loc == nil {
		s.loc = time.UTC
	}
	if s.taskPrices == nil && s.prices != nil {
		ps := s.prices
		s.taskPrices = automation.NewPriceCache(func(ctx context.Context, from, to time.Time) ([]prices.Price, error) {
			return ps.Prices(ctx, prices.Area, from, to)
		}, ps.PriceComponents, s.now).Lookup
	}
	if s.log == nil {
		s.log = log.Default()
	}
	s.limiter = newLoginLimiter()
	s.settings = newSettingsCache(s.cmd)
	s.handler = s.routes()
	return s, nil
}

// Handler returns the root handler; mount it at "/" (paths outside the base
// path are 404).
func (s *Server) Handler() http.Handler { return s.handler }

func (s *Server) cookiePath() string {
	if s.base == "" {
		return "/"
	}
	return s.base
}

func (s *Server) routes() http.Handler {
	b := s.base
	mux := http.NewServeMux()
	api := func(pattern string, h http.HandlerFunc) {
		method, path, _ := strings.Cut(pattern, " ")
		mux.Handle(method+" "+b+"/api"+path, h)
	}
	authed := func(h http.HandlerFunc) http.HandlerFunc { return s.requireSession(h) }

	api("POST /login", s.handleLogin)
	api("POST /logout", s.handleLogout)
	api("GET /state", authed(s.handleState))
	api("GET /history", authed(s.handleHistory))
	api("GET /events", authed(s.handleEvents))
	api("GET /commands", authed(s.handleCommands))
	api("GET /commands/{id}", authed(s.handleCommand))
	api("GET /settings", authed(s.handleSettings))
	api("POST /settings/{key}", authed(s.handleSetSetting))
	api("GET /config/timeouts", authed(s.handleGetTimeouts))
	api("PUT /config/timeouts", authed(s.handlePutTimeouts))
	api("POST /tasks/report", authed(s.handleTaskReport))
	api("GET /config/tasks", authed(s.handleGetTaskSettings))
	api("PUT /config/tasks", authed(s.handlePutTaskSettings))
	api("GET /config/poll", authed(s.handleGetPollSettings))
	api("PUT /config/poll", authed(s.handlePutPollSettings))
	api("GET /config/maintenance", authed(s.handleGetMaintenance))
	api("PUT /config/maintenance", authed(s.handlePutMaintenance))
	api("DELETE /config/maintenance", authed(s.handleDeleteMaintenance))
	api("GET /prices", authed(s.handlePrices))
	api("POST /prices/refresh", authed(s.handleRefreshPrices))
	api("GET /config/display", authed(s.handleGetDisplay))
	api("PUT /config/display", authed(s.handlePutDisplay))
	api("GET /config/prices", authed(s.handleGetPriceComponents))
	api("PUT /config/prices", authed(s.handlePutPriceComponents))
	api("GET /config/price-fetch", authed(s.handleGetPriceFetch))
	api("PUT /config/price-fetch", authed(s.handlePutPriceFetch))
	api("GET /errors", authed(s.handleErrors))
	api("GET /tasks", authed(s.handleGetTasks))
	api("GET /tasks/status", authed(s.handleTasksStatus))
	api("PUT /tasks/order", authed(s.handleTaskOrder))
	api("POST /tasks", authed(s.handleCreateTask))
	api("PUT /tasks/{id}", authed(s.handleUpdateTask))
	api("DELETE /tasks/{id}", authed(s.handleDeleteTask))
	api("POST /power", authed(s.handlePower))
	api("POST /quiet", authed(s.handleSwitch(device.KindQuiet)))
	api("POST /heater", authed(s.handleSwitch(device.KindHeater)))
	api("POST /mode", authed(s.handleMode))
	api("POST /reset_error", authed(s.handleResetError))
	api("POST /alerts/clear", authed(s.handleClearAlerts))
	// Any other /api path (any method) is a JSON 404, never the SPA.
	mux.HandleFunc(b+"/api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "not found")
	})
	// Static files and the SPA fallback (any method so it never conflicts with
	// the /api/ catch-all; handleStatic answers GET and HEAD only).
	mux.HandleFunc(b+"/", s.handleStatic)
	if b != "" {
		mux.HandleFunc("GET "+b, func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, b+"/", http.StatusMovedPermanently)
		})
	}

	return s.securityHeaders(s.requireJSONForWrites(mux))
}

const contentSecurityPolicy = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; " +
	"font-src 'self'; connect-src 'self'; object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'"

func (s *Server) isAPI(p string) bool {
	return p == s.base+"/api" || strings.HasPrefix(p, s.base+"/api/")
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Content-Security-Policy", contentSecurityPolicy)
		if s.isAPI(r.URL.Path) {
			h.Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

// requireJSONForWrites is the CSRF guard on top of SameSite=Strict: a
// state-changing request must declare a JSON body, which a cross-site HTML
// form cannot do and a cross-site fetch cannot do without a CORS preflight
// (which this server never grants).
func (s *Server) requireJSONForWrites(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
		default:
			mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if err != nil || mt != "application/json" {
				writeError(w, http.StatusUnsupportedMediaType, "content type must be application/json")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

// readJSON decodes exactly one JSON object of at most maxBodyBytes with no
// unknown fields into v.
func readJSON(w http.ResponseWriter, r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("trailing data after JSON body")
	}
	return nil
}
