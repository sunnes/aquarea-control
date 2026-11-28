package main

import (
	"context"
	"log"
	"sync"
	"time"

	"aquarea-control/internal/device"
)

type timeoutsSource interface {
	Timeouts(ctx context.Context) (device.Timeouts, error)
}

// timeoutsCache holds the per-class command lifetimes in memory for the
// queue's TTL hook (read on every enqueue). Reload re-reads the store; the
// configuration API calls it after saving new timeouts. Until a read has
// succeeded the defaults apply, and a lookup retries the read at most once
// every retryEvery, so a failed startup read does not stick until the next PUT.
type timeoutsCache struct {
	src timeoutsSource
	log *log.Logger
	now func() time.Time

	mu       sync.RWMutex
	t        device.Timeouts
	loaded   bool
	lastTry  time.Time
	retrying bool
}

const (
	timeoutsRetryEvery   = 30 * time.Second
	timeoutsRetryTimeout = 5 * time.Second
)

func newTimeoutsCache(src timeoutsSource, l *log.Logger) *timeoutsCache {
	return &timeoutsCache{src: src, log: l, now: time.Now, t: device.DefaultTimeouts()}
}

// Reload reads the timeouts from the store; on error the last value is kept.
func (c *timeoutsCache) Reload(ctx context.Context) {
	c.mu.Lock()
	c.lastTry = c.now()
	c.mu.Unlock()
	t, err := c.src.Timeouts(ctx)
	if err != nil {
		c.log.Printf("timeouts: reload failed, keeping current values: %v", err)
		return
	}
	c.mu.Lock()
	c.t, c.loaded = t, true
	c.mu.Unlock()
}

// retryIfUnloaded re-reads the store when no read has succeeded yet and the
// last attempt is at least timeoutsRetryEvery old. One retry runs at a time.
func (c *timeoutsCache) retryIfUnloaded() {
	c.mu.Lock()
	if c.loaded || c.retrying || c.now().Sub(c.lastTry) < timeoutsRetryEvery {
		c.mu.Unlock()
		return
	}
	c.retrying = true
	c.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), timeoutsRetryTimeout)
	c.Reload(ctx)
	cancel()
	c.mu.Lock()
	c.retrying = false
	c.mu.Unlock()
}

func (c *timeoutsCache) Map() map[device.Class]time.Duration {
	c.retryIfUnloaded()
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.t.Map()
}

// EngineTTL is the current lifetime of rule 1 writes (the runner's write timeout).
func (c *timeoutsCache) EngineTTL() time.Duration {
	return c.Map()[device.ClassEngine]
}

// loggingCommandStore logs command-store errors that the queue ignores
// (completions and declines), so a lost status update is visible.
type loggingCommandStore struct {
	device.CommandStore
	log *log.Logger
}

func (s loggingCommandStore) EnqueueCommand(ctx context.Context, c device.Command) (int64, error) {
	id, err := s.CommandStore.EnqueueCommand(ctx, c)
	if err != nil {
		s.log.Printf("queue: store command %s: %v", c.SupersedeKey(), err)
	}
	return id, err
}

func (s loggingCommandStore) PendingCommands(ctx context.Context) ([]device.Command, error) {
	cs, err := s.CommandStore.PendingCommands(ctx)
	if err != nil {
		s.log.Printf("queue: load pending commands: %v", err)
	}
	return cs, err
}

func (s loggingCommandStore) CompleteCommand(ctx context.Context, id int64, st device.Status, result string) error {
	err := s.CommandStore.CompleteCommand(ctx, id, st, result)
	if err != nil {
		s.log.Printf("queue: complete command %d as %s: %v", id, st, err)
	}
	return err
}
