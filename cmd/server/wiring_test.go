package main

import (
	"bytes"
	"context"
	"errors"
	"log"
	"strings"
	"testing"
	"time"

	"aquarea-control/internal/device"
)

type tsrc struct {
	t     device.Timeouts
	err   error
	calls int
}

func (s *tsrc) Timeouts(context.Context) (device.Timeouts, error) { s.calls++; return s.t, s.err }

func TestTimeoutsCacheLoadsAndReloads(t *testing.T) {
	src := &tsrc{t: device.Timeouts{Engine: time.Minute, Manual: 2 * time.Minute, Config: time.Hour}}
	var buf bytes.Buffer
	c := newTimeoutsCache(src, log.New(&buf, "", 0))
	c.Reload(context.Background())
	if got := c.Map()[device.ClassManual]; got != 2*time.Minute {
		t.Fatalf("manual ttl %v", got)
	}
	src.t.Manual = 3 * time.Minute
	c.Reload(context.Background())
	if got := c.Map()[device.ClassManual]; got != 3*time.Minute {
		t.Fatalf("after reload %v", got)
	}
	src.err = errors.New("db down")
	c.Reload(context.Background())
	if got := c.Map()[device.ClassManual]; got != 3*time.Minute || !strings.Contains(buf.String(), "db down") {
		t.Fatalf("failed reload must keep the last value and log: %v %q", got, buf.String())
	}
}

func TestTimeoutsCacheDefaultsBeforeLoad(t *testing.T) {
	c := newTimeoutsCache(&tsrc{err: errors.New("x")}, log.New(&bytes.Buffer{}, "", 0))
	if got := c.Map()[device.ClassConfig]; got != device.DefaultTimeouts().Config {
		t.Fatalf("default config ttl %v", got)
	}
}

func TestTimeoutsCacheRetriesFailedStartupReadOnLookup(t *testing.T) {
	src := &tsrc{err: errors.New("db down")}
	now := time.Date(2026, 11, 17, 10, 0, 0, 0, time.UTC)
	c := newTimeoutsCache(src, log.New(&bytes.Buffer{}, "", 0))
	c.now = func() time.Time { return now }
	c.Reload(context.Background()) // startup read fails
	want := device.Timeouts{Engine: 7 * time.Minute, Manual: 8 * time.Minute, Config: time.Hour}
	src.t, src.err = want, nil

	now = now.Add(10 * time.Second)
	if got := c.Map()[device.ClassEngine]; got != device.DefaultTimeouts().Engine || src.calls != 1 {
		t.Fatalf("retry within 30 s: engine %v calls %d", got, src.calls)
	}
	now = now.Add(21 * time.Second)
	if got := c.Map()[device.ClassEngine]; got != want.Engine || src.calls != 2 {
		t.Fatalf("after 30 s the lookup must retry: engine %v calls %d", got, src.calls)
	}
	now = now.Add(time.Hour)
	c.Map()
	if src.calls != 2 {
		t.Fatalf("a loaded cache must not re-read on lookup: calls %d", src.calls)
	}
}

func TestTimeoutsCacheRetryFailureWaitsAnother30s(t *testing.T) {
	src := &tsrc{err: errors.New("db down")}
	now := time.Date(2026, 11, 17, 10, 0, 0, 0, time.UTC)
	c := newTimeoutsCache(src, log.New(&bytes.Buffer{}, "", 0))
	c.now = func() time.Time { return now }
	c.Reload(context.Background())
	now = now.Add(31 * time.Second)
	c.Map() // retry, fails
	c.Map() // too soon
	if src.calls != 2 {
		t.Fatalf("calls %d, want 2", src.calls)
	}
	now = now.Add(31 * time.Second)
	c.Map()
	if src.calls != 3 {
		t.Fatalf("calls %d, want 3", src.calls)
	}
}

type failingCS struct{}

func (failingCS) EnqueueCommand(context.Context, device.Command) (int64, error) {
	return 0, errors.New("enqueue boom")
}
func (failingCS) PendingCommands(context.Context) ([]device.Command, error) {
	return nil, errors.New("pending boom")
}
func (failingCS) CompleteCommand(context.Context, int64, device.Status, string) error {
	return errors.New("complete boom")
}

func TestLoggingCommandStoreLogsErrors(t *testing.T) {
	var buf bytes.Buffer
	cs := loggingCommandStore{CommandStore: failingCS{}, log: log.New(&buf, "", 0)}
	ctx := context.Background()
	if _, err := cs.EnqueueCommand(ctx, device.Command{Kind: "power"}); err == nil {
		t.Fatal("error swallowed")
	}
	if _, err := cs.PendingCommands(ctx); err == nil {
		t.Fatal("error swallowed")
	}
	if err := cs.CompleteCommand(ctx, 7, device.StatusApplied, "ok"); err == nil {
		t.Fatal("error swallowed")
	}
	for _, want := range []string{"enqueue boom", "pending boom", "complete boom", "7"} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("log %q lacks %q", buf.String(), want)
		}
	}
}
