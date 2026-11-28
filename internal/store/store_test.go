package store

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"aquarea-control/internal/device"
	"aquarea-control/internal/prices"
)

var _ device.CommandStore = (*PG)(nil)

var schemaSeq atomic.Int64

// testURL returns a DSN bound to a fresh schema that is dropped on cleanup.
func testURL(t *testing.T) string {
	t.Helper()
	base := os.Getenv("TEST_DATABASE_URL")
	if base == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping Postgres store tests")
	}
	ctx := context.Background()
	schema := fmt.Sprintf("t_%d_%d_%d", os.Getpid(), time.Now().UnixNano(), schemaSeq.Add(1))
	conn, err := pgx.Connect(ctx, base)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if _, err := conn.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatalf("create schema: %v", err)
	}
	conn.Close(ctx)
	t.Cleanup(func() {
		c, err := pgx.Connect(ctx, base)
		if err != nil {
			return
		}
		defer c.Close(ctx)
		_, _ = c.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE")
	})
	u, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	return u.String()
}

func newStore(t *testing.T) *PG {
	t.Helper()
	s, err := Open(context.Background(), testURL(t))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(s.Close)
	return s
}

func TestStateRoundTrip(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := context.Background()
	if got, err := s.LatestState(ctx); err != nil || got != nil {
		t.Fatalf("empty LatestState = %v, %v", got, err)
	}
	set := 40
	t0 := time.Date(2026, 11, 16, 10, 0, 0, 0, time.UTC)
	a := device.State{At: t0, Power: true, Mode: "heat", TankTemp: 18.5, TankSet: &set, Valid: true, TankAgeSeconds: 12}
	b := device.State{At: t0.Add(time.Minute), Power: false, Mode: "tank", TankTemp: 19, Valid: false, TankAgeSeconds: -1}
	for _, st := range []device.State{a, b} {
		if err := s.SaveState(ctx, st); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.LatestState(ctx)
	if err != nil || got == nil {
		t.Fatalf("LatestState = %v, %v", got, err)
	}
	if !got.At.Equal(b.At) || got.Power || got.Mode != "tank" || got.TankSet != nil || got.Valid || got.TankAgeSeconds != -1 {
		t.Fatalf("latest = %+v", got)
	}
	hist, err := s.StateHistory(ctx, t0.Add(-time.Second))
	if err != nil || len(hist) != 2 {
		t.Fatalf("history = %v, %v", hist, err)
	}
	if !hist[0].At.Equal(a.At) || hist[0].TankSet == nil || *hist[0].TankSet != 40 || hist[0].TankTemp != 18.5 || !hist[0].Power || !hist[0].Valid {
		t.Fatalf("hist[0] = %+v", hist[0])
	}
	hist, _ = s.StateHistory(ctx, t0.Add(30*time.Second))
	if len(hist) != 1 || !hist[0].At.Equal(b.At) {
		t.Fatalf("filtered history = %v", hist)
	}
}

func TestTimeoutsDefaultsAndRoundTrip(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := context.Background()
	got, err := s.Timeouts(ctx)
	if err != nil || got != device.DefaultTimeouts() {
		t.Fatalf("defaults = %+v, %v", got, err)
	}
	want := device.Timeouts{Engine: time.Minute, Manual: 2 * time.Minute, Config: time.Hour}
	if err := s.SaveTimeouts(ctx, want); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Timeouts(ctx); err != nil || got != want {
		t.Fatalf("round trip = %+v, %v", got, err)
	}
}

func cmd(class device.Class, kind, key, val string) device.Command {
	now := time.Now()
	return device.Command{Class: class, Kind: kind, Key: key, Value: val, CreatedAt: now, ExpiresAt: now.Add(time.Hour)}
}

func TestCommandEnqueueSupersedesSameKeyConfig(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := context.Background()
	id1, err := s.EnqueueCommand(ctx, cmd(device.ClassConfig, device.KindSetting, "tank_set", "40"))
	if err != nil {
		t.Fatal(err)
	}
	other, _ := s.EnqueueCommand(ctx, cmd(device.ClassConfig, device.KindSetting, "heat_curve", "5"))
	manual, _ := s.EnqueueCommand(ctx, cmd(device.ClassManual, device.KindPower, "", "1"))
	id2, err := s.EnqueueCommand(ctx, cmd(device.ClassConfig, device.KindSetting, "tank_set", "45"))
	if err != nil {
		t.Fatal(err)
	}
	pend, err := s.PendingCommands(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for _, c := range pend {
		ids = append(ids, c.ID)
	}
	if fmt.Sprint(ids) != fmt.Sprint([]int64{other, manual, id2}) {
		t.Fatalf("pending ids = %v", ids)
	}
	all, err := s.Commands(ctx, 10)
	if err != nil || len(all) != 4 {
		t.Fatalf("Commands = %v, %v", all, err)
	}
	if all[0].ID != id2 || all[3].ID != id1 || all[3].Status != device.StatusSuperseded {
		t.Fatalf("Commands order/status = %+v", all)
	}
	if all[0].Class != device.ClassConfig || all[0].Value != "45" || all[0].Status != device.StatusPending {
		t.Fatalf("newest = %+v", all[0])
	}
	if lim, _ := s.Commands(ctx, 2); len(lim) != 2 {
		t.Fatalf("limit = %d", len(lim))
	}
}

func TestCommandEnqueueSupersedesOlderPowerAndModeCommands(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := context.Background()
	p1, _ := s.EnqueueCommand(ctx, cmd(device.ClassManual, device.KindPower, "", "1"))
	m1, _ := s.EnqueueCommand(ctx, cmd(device.ClassManual, device.KindMode, "", "tank"))
	a, _ := s.EnqueueCommand(ctx, cmd(device.ClassConfig, device.KindSetting, "a", "1"))
	b, _ := s.EnqueueCommand(ctx, cmd(device.ClassConfig, device.KindSetting, "b", "1"))
	// power and mode do not supersede each other; settings with different keys neither.
	pend, _ := s.PendingCommands(ctx)
	if len(pend) != 4 {
		t.Fatalf("pending = %d, want 4", len(pend))
	}
	// newer Config-class power supersedes older Manual power.
	p2, _ := s.EnqueueCommand(ctx, cmd(device.ClassConfig, device.KindPower, "", "0"))
	// newer Manual power supersedes it again (across classes both ways).
	p3, _ := s.EnqueueCommand(ctx, cmd(device.ClassManual, device.KindPower, "", "1"))
	m2, _ := s.EnqueueCommand(ctx, cmd(device.ClassManual, device.KindMode, "", "heat"))
	pend, _ = s.PendingCommands(ctx)
	var ids []int64
	for _, c := range pend {
		ids = append(ids, c.ID)
	}
	if fmt.Sprint(ids) != fmt.Sprint([]int64{a, b, p3, m2}) {
		t.Fatalf("pending = %v (p1=%d m1=%d p2=%d)", ids, p1, m1, p2)
	}
	all, _ := s.Commands(ctx, 20)
	st := map[int64]device.Status{}
	for _, c := range all {
		st[c.ID] = c.Status
	}
	for _, id := range []int64{p1, m1, p2} {
		if st[id] != device.StatusSuperseded {
			t.Fatalf("id %d status %s", id, st[id])
		}
	}
}

func TestCompleteCommandNoOpWhenNotPending(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := context.Background()
	id1, _ := s.EnqueueCommand(ctx, cmd(device.ClassConfig, device.KindSetting, "k", "1"))
	_, _ = s.EnqueueCommand(ctx, cmd(device.ClassConfig, device.KindSetting, "k", "2"))
	if err := s.CompleteCommand(ctx, id1, device.StatusApplied, "ok"); err != nil {
		t.Fatal(err)
	}
	all, _ := s.Commands(ctx, 10)
	for _, c := range all {
		if c.ID == id1 && (c.Status != device.StatusSuperseded || c.Result != "") {
			t.Fatalf("superseded row changed: %+v", c)
		}
	}
	id3, _ := s.EnqueueCommand(ctx, cmd(device.ClassManual, device.KindPower, "", "1"))
	if err := s.CompleteCommand(ctx, id3, device.StatusApplied, "ok"); err != nil {
		t.Fatal(err)
	}
	if err := s.CompleteCommand(ctx, id3, device.StatusFailed, "late"); err != nil {
		t.Fatal(err)
	}
	all, _ = s.Commands(ctx, 10)
	if all[0].ID != id3 || all[0].Status != device.StatusApplied || all[0].Result != "ok" {
		t.Fatalf("completed row = %+v", all[0])
	}
}

func TestPendingCommandsSurviveReopen(t *testing.T) {
	t.Parallel()
	dsn := testURL(t)
	ctx := context.Background()
	s, err := Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	c := cmd(device.ClassManual, device.KindMode, "", "tank")
	id, err := s.EnqueueCommand(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	pend, err := s.PendingCommands(ctx)
	if err != nil || len(pend) != 1 {
		t.Fatalf("pending = %v, %v", pend, err)
	}
	p := pend[0]
	if p.ID != id || p.Class != device.ClassManual || p.Kind != device.KindMode || p.Value != "tank" ||
		p.Status != device.StatusPending || !p.ExpiresAt.Equal(c.ExpiresAt.Truncate(time.Microsecond)) {
		t.Fatalf("pending = %+v", p)
	}
}

func TestAlertSetClearIdempotent(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := context.Background()
	if err := s.ClearAlert(ctx, "none"); err != nil {
		t.Fatal(err)
	}
	for _, m := range []string{"first", "second"} {
		if err := s.SetAlert(ctx, "stale", m); err != nil {
			t.Fatal(err)
		}
	}
	al, err := s.Alerts(ctx)
	if err != nil || len(al) != 1 || al[0].Key != "stale" || al[0].Message != "second" || al[0].Since.IsZero() {
		t.Fatalf("alerts = %+v, %v", al, err)
	}
	for i := 0; i < 2; i++ {
		if err := s.ClearAlert(ctx, "stale"); err != nil {
			t.Fatal(err)
		}
	}
	if al, _ := s.Alerts(ctx); len(al) != 0 {
		t.Fatalf("alerts = %+v", al)
	}
}

func TestEventsCommandsBetween(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	// Before, at from (included), inside, at to (excluded).
	for i, at := range []time.Time{t0.Add(-time.Second), t0, t0.Add(30 * time.Minute), t0.Add(time.Hour)} {
		if _, err := s.pool.Exec(ctx, `INSERT INTO events (at, kind, message) VALUES ($1,'k',$2)`, at, fmt.Sprint(i)); err != nil {
			t.Fatal(err)
		}
		if _, err := s.EnqueueCommand(ctx, device.Command{Class: device.ClassManual, Kind: device.KindPower, Value: fmt.Sprint(i), CreatedAt: at, ExpiresAt: at.Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	evs, err := s.EventsBetween(ctx, t0, t0.Add(time.Hour), 10)
	if err != nil || len(evs) != 2 || evs[0].Message != "2" || evs[1].Message != "1" {
		t.Fatalf("events = %+v, %v", evs, err)
	}
	cmds, err := s.CommandsBetween(ctx, t0, t0.Add(time.Hour), 10)
	if err != nil || len(cmds) != 2 || !cmds[0].CreatedAt.Equal(t0.Add(30*time.Minute)) || !cmds[1].CreatedAt.Equal(t0) {
		t.Fatalf("commands = %+v, %v", cmds, err)
	}
	if evs, _ := s.EventsBetween(ctx, t0, t0.Add(time.Hour), 1); len(evs) != 1 || evs[0].Message != "2" {
		t.Fatalf("limit 1 = %+v", evs)
	}
}

func TestClearAlerts(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := context.Background()
	for _, k := range []string{"a", "b"} {
		if err := s.SetAlert(ctx, k, "m"); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := s.ClearAlerts(ctx); err != nil || n != 2 {
		t.Fatalf("cleared = %d, %v", n, err)
	}
	if al, _ := s.Alerts(ctx); len(al) != 0 {
		t.Fatalf("alerts = %+v", al)
	}
	if n, err := s.ClearAlerts(ctx); err != nil || n != 0 {
		t.Fatalf("cleared again = %d, %v", n, err)
	}
}

func TestEventsNewestFirst(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if err := s.LogEvent(ctx, "k", fmt.Sprintf("m%d", i), map[string]any{"i": i}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.LogEvent(ctx, "nodata", "x", nil); err != nil {
		t.Fatal(err)
	}
	ev, err := s.Events(ctx, 3)
	if err != nil || len(ev) != 3 {
		t.Fatalf("events = %v, %v", ev, err)
	}
	if ev[0].Message != "x" || ev[1].Message != "m2" || ev[2].Message != "m1" {
		t.Fatalf("order = %+v", ev)
	}
	if ev[1].Data["i"] != float64(2) || ev[1].Kind != "k" || ev[1].At.IsZero() {
		t.Fatalf("data = %+v", ev[1])
	}
}

func TestOpenRetriesUntilDBUp(t *testing.T) {
	t.Parallel()
	// Unreachable DB: error is returned after the deadline, with several attempts made.
	var attempts atomic.Int32
	_, err := open(context.Background(), "postgres://u:p@127.0.0.1:1/db?sslmode=disable&connect_timeout=1", openOpts{
		deadline: time.Second, interval: 100 * time.Millisecond,
		beforeAttempt: func() error { attempts.Add(1); return nil },
	})
	if err == nil {
		t.Fatal("expected error for unreachable DB")
	}
	if attempts.Load() < 3 {
		t.Fatalf("attempts = %d, want retries", attempts.Load())
	}

	// Reachable DB that "comes up" after a few failed attempts.
	dsn := testURL(t)
	var n atomic.Int32
	s, err := open(context.Background(), dsn, openOpts{
		deadline: 5 * time.Second, interval: 20 * time.Millisecond,
		beforeAttempt: func() error {
			if n.Add(1) < 4 {
				return errors.New("db not up yet")
			}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer s.Close()
	if n.Load() != 4 {
		t.Fatalf("attempts = %d, want 4", n.Load())
	}
	if !strings.Contains(dsn, "search_path") {
		t.Fatal("dsn lost search_path")
	}
}

func TestEnqueueConcurrentSameKeyLeavesOneStandingPending(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := context.Background()
	const n, rounds = 16, 10
	for r := 0; r < rounds; r++ {
		key := fmt.Sprintf("k%d", r)
		var wg sync.WaitGroup
		errs := make(chan error, n)
		start := make(chan struct{})
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				<-start
				_, err := s.EnqueueCommand(ctx, cmd(device.ClassConfig, device.KindSetting, key, fmt.Sprint(40+i)))
				errs <- err
			}(i)
		}
		close(start)
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	all, err := s.Commands(ctx, n*rounds+10)
	if err != nil {
		t.Fatal(err)
	}
	pending := map[string]int{}
	superseded := map[string]int{}
	for _, c := range all {
		switch c.Status {
		case device.StatusPending:
			pending[c.Key]++
		case device.StatusSuperseded:
			superseded[c.Key]++
		default:
			t.Fatalf("unexpected status %+v", c)
		}
	}
	for r := 0; r < rounds; r++ {
		key := fmt.Sprintf("k%d", r)
		if pending[key] != 1 || superseded[key] != n-1 {
			t.Fatalf("key %s: pending=%d superseded=%d, want 1 and %d", key, pending[key], superseded[key], n-1)
		}
	}
}

func TestCommandByID(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := context.Background()
	id, err := s.EnqueueCommand(ctx, cmd(device.ClassConfig, device.KindSetting, "tank_set", "52"))
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.Command(ctx, id)
	if err != nil || c == nil {
		t.Fatalf("Command(%d) = %v, %v", id, c, err)
	}
	if c.ID != id || c.Class != device.ClassConfig || c.Key != "tank_set" || c.Value != "52" || c.Status != device.StatusPending {
		t.Fatalf("got %+v", c)
	}
	if err := s.CompleteCommand(ctx, id, device.StatusApplied, "ok"); err != nil {
		t.Fatal(err)
	}
	if c, _ = s.Command(ctx, id); c == nil || c.Status != device.StatusApplied || c.Result != "ok" {
		t.Fatalf("after complete: %+v", c)
	}
	if c, err := s.Command(ctx, id+1000); err != nil || c != nil {
		t.Fatalf("unknown id = %+v, %v; want nil, nil", c, err)
	}
}

func TestCommandSourceRoundTrip(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)
	id, err := s.EnqueueCommand(ctx, device.Command{Class: device.ClassManual, Kind: device.KindPower, Value: "1",
		CreatedAt: now, ExpiresAt: now.Add(time.Minute), Source: "task:7"})
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.Command(ctx, id)
	if err != nil || c == nil || c.Source != "task:7" {
		t.Fatalf("Command = %+v, %v", c, err)
	}
	cs, err := s.Commands(ctx, 5)
	if err != nil || len(cs) != 1 || cs[0].Source != "task:7" {
		t.Fatalf("Commands = %+v, %v", cs, err)
	}
}

func TestPricesStore(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := context.Background()
	if l, err := s.PriceLatest(ctx, "ee"); l != nil || err != nil {
		t.Fatalf("empty latest = %v, %v", l, err)
	}
	t0 := time.Date(2026, 11, 17, 0, 0, 0, 0, time.UTC)
	var ps []prices.Price
	for i := 0; i < 8; i++ {
		ps = append(ps, prices.Price{T: t0.Add(time.Duration(i) * 15 * time.Minute), EURMWh: float64(100 + i)})
	}
	if err := s.SavePrices(ctx, "ee", ps); err != nil {
		t.Fatal(err)
	}
	// Upsert: the same slot again overwrites.
	if err := s.SavePrices(ctx, "ee", []prices.Price{{T: t0, EURMWh: -5.5}}); err != nil {
		t.Fatal(err)
	}
	got, err := s.Prices(ctx, "ee", t0, t0.Add(time.Hour))
	if err != nil || len(got) != 4 || got[0].EURMWh != -5.5 || !got[3].T.Equal(t0.Add(45*time.Minute)) {
		t.Fatalf("Prices = %+v, %v", got, err)
	}
	if other, _ := s.Prices(ctx, "fi", t0, t0.Add(time.Hour)); len(other) != 0 {
		t.Fatalf("other area = %+v", other)
	}
	prev, next, err := s.PriceDayNeighbours(ctx, "ee", t0.Add(30*time.Minute), t0.Add(time.Hour))
	if err != nil || prev == nil || !prev.Equal(t0.Add(15*time.Minute)) || next == nil || !next.Equal(t0.Add(time.Hour)) {
		t.Fatalf("neighbours = %v %v %v", prev, next, err)
	}
	prev, next, _ = s.PriceDayNeighbours(ctx, "ee", t0, t0.Add(2*time.Hour))
	if prev != nil || next != nil {
		t.Fatalf("edge neighbours = %v %v", prev, next)
	}
	if l, _ := s.PriceLatest(ctx, "ee"); l == nil || !l.Equal(t0.Add(105*time.Minute)) {
		t.Fatalf("latest = %v", l)
	}
}

func TestDisplaySettings(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := context.Background()
	d, err := s.Display(ctx)
	if err != nil || !d.ShowPrices {
		t.Fatalf("default display = %+v, %v", d, err)
	}
	if err := s.SaveDisplay(ctx, DisplaySettings{ShowPrices: false}); err != nil {
		t.Fatal(err)
	}
	if d, _ := s.Display(ctx); d.ShowPrices {
		t.Fatalf("saved display = %+v", d)
	}
}

func TestPriceComponents(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := context.Background()
	c, err := s.PriceComponents(ctx)
	want := prices.DefaultComponents()
	if err != nil || c != want {
		t.Fatalf("default = %+v, %v", c, err)
	}
	c.Margin = 1.5
	if err := s.SavePriceComponents(ctx, c); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.PriceComponents(ctx); got != c {
		t.Fatalf("round trip = %+v", got)
	}
}

func TestPriceFetchSettings(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := context.Background()
	f, err := s.PriceFetchSettings(ctx)
	if err != nil || f.Schedule.Mode != "" || f.URL != "" {
		t.Fatalf("default = %+v, %v", f, err)
	}
	want := prices.FetchSettings{Schedule: prices.Schedule{Mode: prices.ModeTimes, Times: []string{"06:00", "14:15"}},
		Provider: "nordpool", URL: "https://mirror.example/price"}
	if err := s.SavePriceFetchSettings(ctx, want); err != nil {
		t.Fatal(err)
	}
	got, err := s.PriceFetchSettings(ctx)
	if err != nil || got.Schedule.Mode != want.Schedule.Mode || len(got.Schedule.Times) != 2 || got.URL != want.URL || got.Provider != "nordpool" {
		t.Fatalf("round trip = %+v, %v", got, err)
	}
	// Saved by the two-source version: its Elering URL is kept.
	if err := s.setKV(ctx, "price_fetch", map[string]any{"schedule": map[string]any{"mode": "off"},
		"sources": map[string]any{"nordpoolUrl": "https://np.example", "eleringUrl": "https://old.example/price"}}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.PriceFetchSettings(ctx); err != nil || got.URL != "https://old.example/price" || got.Schedule.Mode != prices.ModeOff {
		t.Fatalf("legacy = %+v, %v", got, err)
	}
}
