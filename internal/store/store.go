// Package store is the Postgres persistence layer.
package store

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"aquarea-control/internal/device"
	"aquarea-control/internal/prices"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Event is a row of the audit log.
type Event struct {
	ID      int64
	At      time.Time
	Kind    string
	Message string
	Data    map[string]any
}

// Alert is a persistent alert shown in the UI until cleared.
type Alert struct {
	Key, Message string
	Since        time.Time
}

// Store is everything the service persists.
type Store interface {
	SaveState(ctx context.Context, s device.State) error
	LatestState(ctx context.Context) (*device.State, error)
	StateHistory(ctx context.Context, since time.Time) ([]device.State, error)
	LogEvent(ctx context.Context, kind, message string, data map[string]any) error
	Events(ctx context.Context, limit int) ([]Event, error)
	Timeouts(ctx context.Context) (device.Timeouts, error)
	SaveTimeouts(ctx context.Context, t device.Timeouts) error
	device.CommandStore
	Commands(ctx context.Context, limit int) ([]device.Command, error)
	Command(ctx context.Context, id int64) (*device.Command, error)
	SetAlert(ctx context.Context, key, message string) error
	ClearAlert(ctx context.Context, key string) error
	Alerts(ctx context.Context) ([]Alert, error)
}

// PG is the Postgres implementation of Store.
type PG struct{ pool *pgxpool.Pool }

var _ Store = (*PG)(nil)

type openOpts struct {
	deadline, interval time.Duration
	beforeAttempt      func() error // test hook; an error counts as a failed attempt
}

// Open connects (retrying for up to 30 s), runs the embedded migrations and
// returns the store.
func Open(ctx context.Context, url string) (*PG, error) {
	return open(ctx, url, openOpts{deadline: 30 * time.Second, interval: 500 * time.Millisecond})
}

func open(ctx context.Context, url string, o openOpts) (*PG, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("parse database url: %w", err)
	}
	end := time.Now().Add(o.deadline)
	var pool *pgxpool.Pool
	for {
		pool, err = connect(ctx, cfg, o)
		if err == nil {
			break
		}
		if time.Now().Add(o.interval).After(end) {
			return nil, fmt.Errorf("connect to database: %w", err)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(o.interval):
		}
	}
	if err := migrate(ctx, pool); err != nil {
		pool.Close()
		return nil, err
	}
	return &PG{pool: pool}, nil
}

func connect(ctx context.Context, cfg *pgxpool.Config, o openOpts) (*pgxpool.Pool, error) {
	if o.beforeAttempt != nil {
		if err := o.beforeAttempt(); err != nil {
			return nil, err
		}
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return pool, nil
}

func migrate(ctx context.Context, pool *pgxpool.Pool) error { return migrateTo(ctx, pool, 0) }

// migrateTo runs the embedded migrations up to version v (0: all).
func migrateTo(ctx context.Context, pool *pgxpool.Pool, v int64) error {
	sub, err := fs.Sub(migrationsFS, "migrations")
	if err != nil {
		return err
	}
	db := stdlib.OpenDBFromPool(pool)
	defer db.Close()
	p, err := goose.NewProvider(goose.DialectPostgres, db, sub)
	if err != nil {
		return fmt.Errorf("migrations: %w", err)
	}
	if v == 0 {
		_, err = p.Up(ctx)
	} else {
		_, err = p.UpTo(ctx, v)
	}
	if err != nil {
		return fmt.Errorf("migrations: %w", err)
	}
	return nil
}

// Close releases the connection pool.
func (s *PG) Close() { s.pool.Close() }

// --- states ---

func (s *PG) SaveState(ctx context.Context, st device.State) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO states (at, power, mode, tank_temp, tank_set, valid, tank_age_s)
		 VALUES ($1,$2,$3,$4,$5,$6,$7)`,
		st.At, st.Power, st.Mode, st.TankTemp, st.TankSet, st.Valid, st.TankAgeSeconds)
	return err
}

const stateCols = `at, power, mode, tank_temp, tank_set, valid, tank_age_s`

func scanState(r pgx.Row) (device.State, error) {
	var st device.State
	err := r.Scan(&st.At, &st.Power, &st.Mode, &st.TankTemp, &st.TankSet, &st.Valid, &st.TankAgeSeconds)
	return st, err
}

// LatestState returns nil when no state has been stored.
func (s *PG) LatestState(ctx context.Context) (*device.State, error) {
	st, err := scanState(s.pool.QueryRow(ctx, `SELECT `+stateCols+` FROM states ORDER BY at DESC, id DESC LIMIT 1`))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &st, nil
}

// StateHistory returns states at or after since, oldest first.
func (s *PG) StateHistory(ctx context.Context, since time.Time) ([]device.State, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+stateCols+` FROM states WHERE at >= $1 ORDER BY at, id`, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []device.State
	for rows.Next() {
		st, err := scanState(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, rows.Err()
}

// --- kv ---

func (s *PG) getKV(ctx context.Context, key string, v any) (bool, error) {
	var raw []byte
	err := s.pool.QueryRow(ctx, `SELECT value FROM kv WHERE key=$1`, key).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal(raw, v)
}

func (s *PG) setKV(ctx context.Context, key string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx,
		`INSERT INTO kv (key, value) VALUES ($1,$2) ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value`, key, raw)
	return err
}

type timeoutsJSON struct {
	Engine int64 `json:"engine_ns"`
	Manual int64 `json:"manual_ns"`
	Config int64 `json:"config_ns"`
}

// Timeouts returns the stored command lifetimes, or the defaults when unset.
func (s *PG) Timeouts(ctx context.Context) (device.Timeouts, error) {
	var j timeoutsJSON
	ok, err := s.getKV(ctx, "timeouts", &j)
	if err != nil {
		return device.Timeouts{}, err
	}
	if !ok {
		return device.DefaultTimeouts(), nil
	}
	return device.Timeouts{Engine: time.Duration(j.Engine), Manual: time.Duration(j.Manual), Config: time.Duration(j.Config)}, nil
}

func (s *PG) SaveTimeouts(ctx context.Context, t device.Timeouts) error {
	return s.setKV(ctx, "timeouts", timeoutsJSON{int64(t.Engine), int64(t.Manual), int64(t.Config)})
}

// --- cycle ---

// --- events ---

func (s *PG) LogEvent(ctx context.Context, kind, message string, data map[string]any) error {
	var raw []byte
	if data != nil {
		var err error
		if raw, err = json.Marshal(data); err != nil {
			return err
		}
	}
	_, err := s.pool.Exec(ctx, `INSERT INTO events (kind, message, data) VALUES ($1,$2,$3)`, kind, message, raw)
	return err
}

// Events returns the newest events first.
func (s *PG) Events(ctx context.Context, limit int) ([]Event, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, at, kind, message, data FROM events ORDER BY id DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	return scanEvents(rows)
}

// EventsBetween returns the events with from <= at < to, newest first, at
// most limit of them.
func (s *PG) EventsBetween(ctx context.Context, from, to time.Time, limit int) ([]Event, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, at, kind, message, data FROM events
		WHERE at >= $1 AND at < $2 ORDER BY at DESC, id DESC LIMIT $3`, from, to, limit)
	if err != nil {
		return nil, err
	}
	return scanEvents(rows)
}

func scanEvents(rows pgx.Rows) ([]Event, error) {
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var e Event
		var raw []byte
		if err := rows.Scan(&e.ID, &e.At, &e.Kind, &e.Message, &raw); err != nil {
			return nil, err
		}
		if raw != nil {
			if err := json.Unmarshal(raw, &e.Data); err != nil {
				return nil, err
			}
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// --- alerts ---

// SetAlert raises or updates an alert; Since is kept from the first raise.
func (s *PG) SetAlert(ctx context.Context, key, message string) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO alerts (key, message) VALUES ($1,$2)
		 ON CONFLICT (key) DO UPDATE SET message=EXCLUDED.message`, key, message)
	return err
}

func (s *PG) ClearAlert(ctx context.Context, key string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM alerts WHERE key=$1`, key)
	return err
}

// ClearAlerts removes every alert (the owner acknowledged them) and returns
// how many there were. An alert whose cause is still there is raised again.
func (s *PG) ClearAlerts(ctx context.Context) (int64, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM alerts`)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

func (s *PG) Alerts(ctx context.Context) ([]Alert, error) {
	rows, err := s.pool.Query(ctx, `SELECT key, message, since FROM alerts ORDER BY since, key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Alert
	for rows.Next() {
		var a Alert
		if err := rows.Scan(&a.Key, &a.Message, &a.Since); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// --- commands ---

// EnqueueCommand inserts c as pending and, in the same transaction, marks every
// older pending command with the same SupersedeKey as superseded.
func (s *PG) EnqueueCommand(ctx context.Context, c device.Command) (int64, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	key := c.SupersedeKey()
	// Serialise enqueues for the same key: under READ COMMITTED two concurrent
	// transactions could each miss the other's uncommitted insert and both stay
	// pending. The lock is released at commit/rollback.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, key); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx,
		`UPDATE commands SET status='superseded' WHERE supersede_key=$1 AND status='pending'`, key); err != nil {
		return 0, err
	}
	var id int64
	err = tx.QueryRow(ctx,
		`INSERT INTO commands (class, kind, key, supersede_key, value, created_at, expires_at, status, result, source)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,'pending','',$8) RETURNING id`,
		int(c.Class), c.Kind, c.Key, key, c.Value, c.CreatedAt, c.ExpiresAt, c.Source).Scan(&id)
	if err != nil {
		return 0, err
	}
	return id, tx.Commit(ctx)
}

const commandCols = `id, class, kind, key, value, created_at, expires_at, status, result, source`

func scanCommands(rows pgx.Rows) ([]device.Command, error) {
	defer rows.Close()
	var out []device.Command
	for rows.Next() {
		var c device.Command
		var class int
		var status string
		if err := rows.Scan(&c.ID, &class, &c.Kind, &c.Key, &c.Value, &c.CreatedAt, &c.ExpiresAt, &status, &c.Result, &c.Source); err != nil {
			return nil, err
		}
		c.Class, c.Status = device.Class(class), device.Status(status)
		out = append(out, c)
	}
	return out, rows.Err()
}

// PendingCommands returns pending commands ordered by id.
func (s *PG) PendingCommands(ctx context.Context) ([]device.Command, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+commandCols+` FROM commands WHERE status='pending' ORDER BY id`)
	if err != nil {
		return nil, err
	}
	return scanCommands(rows)
}

// CompleteCommand sets the final status only while the row is still pending.
func (s *PG) CompleteCommand(ctx context.Context, id int64, st device.Status, result string) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE commands SET status=$2, result=$3 WHERE id=$1 AND status='pending'`, id, string(st), result)
	return err
}

// Command returns one command by id, or nil when there is none.
func (s *PG) Command(ctx context.Context, id int64) (*device.Command, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+commandCols+` FROM commands WHERE id=$1`, id)
	if err != nil {
		return nil, err
	}
	cs, err := scanCommands(rows)
	if err != nil || len(cs) == 0 {
		return nil, err
	}
	return &cs[0], nil
}

// Commands returns the newest commands first, for the UI.
func (s *PG) Commands(ctx context.Context, limit int) ([]device.Command, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+commandCols+` FROM commands ORDER BY id DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	return scanCommands(rows)
}

// CommandsBetween returns the commands created in [from, to), newest first, at
// most limit of them.
func (s *PG) CommandsBetween(ctx context.Context, from, to time.Time, limit int) ([]device.Command, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+commandCols+` FROM commands
		WHERE created_at >= $1 AND created_at < $2 ORDER BY created_at DESC, id DESC LIMIT $3`, from, to, limit)
	if err != nil {
		return nil, err
	}
	return scanCommands(rows)
}

// --- tasks ---

// DefaultRulePriority is the tank rule's priority when none was saved.
const DefaultRulePriority = 2

// ErrNotFound is returned when a task does not exist.
var ErrNotFound = errors.New("not found")

// --- prices ---

// SavePrices inserts or overwrites the prices of area by slot start.
func (s *PG) SavePrices(ctx context.Context, area string, ps []prices.Price) error {
	if len(ps) == 0 {
		return nil
	}
	batch := &pgx.Batch{}
	for _, p := range ps {
		batch.Queue(`INSERT INTO prices (area, ts, eur_mwh) VALUES ($1,$2,$3)
			ON CONFLICT (area, ts) DO UPDATE SET eur_mwh=EXCLUDED.eur_mwh`, area, p.T, p.EURMWh)
	}
	return s.pool.SendBatch(ctx, batch).Close()
}

// Prices returns the prices of area with from <= ts < to, oldest first.
func (s *PG) Prices(ctx context.Context, area string, from, to time.Time) ([]prices.Price, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT ts, eur_mwh FROM prices WHERE area=$1 AND ts >= $2 AND ts < $3 ORDER BY ts`, area, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []prices.Price
	for rows.Next() {
		var p prices.Price
		if err := rows.Scan(&p.T, &p.EURMWh); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *PG) priceTime(ctx context.Context, q string, args ...any) (*time.Time, error) {
	var t *time.Time
	if err := s.pool.QueryRow(ctx, q, args...).Scan(&t); err != nil {
		return nil, err
	}
	return t, nil
}

// PriceDayNeighbours returns the latest slot before from and the earliest
// slot at or after to (nil when there is none).
func (s *PG) PriceDayNeighbours(ctx context.Context, area string, from, to time.Time) (prev, next *time.Time, err error) {
	if prev, err = s.priceTime(ctx, `SELECT max(ts) FROM prices WHERE area=$1 AND ts < $2`, area, from); err != nil {
		return nil, nil, err
	}
	next, err = s.priceTime(ctx, `SELECT min(ts) FROM prices WHERE area=$1 AND ts >= $2`, area, to)
	return prev, next, err
}

// PriceLatest returns the newest stored slot of area, or nil.
func (s *PG) PriceLatest(ctx context.Context, area string) (*time.Time, error) {
	return s.priceTime(ctx, `SELECT max(ts) FROM prices WHERE area=$1`, area)
}

// DisplaySettings are UI preferences stored on the server.
type DisplaySettings struct {
	ShowPrices bool `json:"show_prices"`
}

// Display returns the display settings, or the defaults when unset.
func (s *PG) Display(ctx context.Context) (DisplaySettings, error) {
	d := DisplaySettings{ShowPrices: true}
	_, err := s.getKV(ctx, "display", &d)
	return d, err
}

// SaveDisplay stores the display settings.
func (s *PG) SaveDisplay(ctx context.Context, d DisplaySettings) error {
	return s.setKV(ctx, "display", d)
}

// PriceComponents returns the consumer price rates, or the defaults.
func (s *PG) PriceComponents(ctx context.Context) (prices.Components, error) {
	c := prices.DefaultComponents()
	_, err := s.getKV(ctx, "price_components", &c)
	return c, err
}

// PriceFetchSettings returns the owner's price schedule and source URL (the
// zero value, automatic with the default URL, when unset). An Elering URL
// saved when there were two sources is kept.
func (s *PG) PriceFetchSettings(ctx context.Context) (prices.FetchSettings, error) {
	var v struct {
		prices.FetchSettings
		Sources *struct {
			EleringURL string `json:"eleringUrl"`
		} `json:"sources,omitempty"`
	}
	_, err := s.getKV(ctx, "price_fetch", &v)
	f := v.FetchSettings
	if f.URL == "" && v.Sources != nil {
		f.URL = v.Sources.EleringURL
	}
	return f, err
}

// SavePriceFetchSettings stores the price schedule and source URL.
func (s *PG) SavePriceFetchSettings(ctx context.Context, f prices.FetchSettings) error {
	return s.setKV(ctx, "price_fetch", f)
}

// SavePriceComponents stores the consumer price rates.
func (s *PG) SavePriceComponents(ctx context.Context, c prices.Components) error {
	return s.setKV(ctx, "price_components", c)
}
