package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"
	_ "time/tzdata" // zone database for TIMEZONE in the distroless image

	"aquarea-control/internal/api"
	"aquarea-control/internal/automation"
	"aquarea-control/internal/config"
	"aquarea-control/internal/device"
	"aquarea-control/internal/prices"
	"aquarea-control/internal/store"
)

// readAfterApply is how long after an applied Manual/Config command the poller
// reads the heat pump again (the ESP needs a moment to report the new state).
const readAfterApply = 5 * time.Second

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	logger := log.Default()
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return err
	}
	for _, w := range cfg.Warnings() {
		logger.Printf("aquarea-control: warning: %s", w)
	}
	sigCtx, stopSignals := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stopSignals()

	st, err := store.Open(sigCtx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer st.Close()

	ttl := newTimeoutsCache(st, logger)
	ttl.Reload(sigCtx)

	client := device.NewClient(cfg.ESPURL, cfg.ESPUser, cfg.ESPPassword, nil)
	var srv *api.Server       // set before the queue starts; Limits runs only in the worker
	var poller *device.Poller // set before the queue starts; OnApplied runs only in the worker
	queue := device.NewQueue(client, loggingCommandStore{CommandStore: st, log: logger}, device.QueueOptions{
		MinGap: 2 * time.Second,
		TTL:    ttl.Map,
		Limits: func(key string, v int) error { return srv.CheckLimit(key, v) },
		// An applied dashboard / Parameters change: read the heat pump again soon,
		// so its effect shows without waiting for the next poll (a setting also
		// refreshes the settings cache the task engine compares against).
		OnApplied: func(c device.Command) {
			poller.PollSoon(readAfterApply, c.Kind == device.KindSetting)
		},
	})
	poller = device.NewPoller(queue, st, cfg.PollInterval, time.Now)
	// The refresh interval set on the Settings page wins over POLL_INTERVAL.
	if d, ok, err := st.PollInterval(sigCtx); err != nil {
		logger.Printf("refresh interval: %v; using POLL_INTERVAL %v", err, cfg.PollInterval)
	} else if ok {
		poller.SetInterval(d)
	}
	// The old tank rule and scheduled tasks become tasks once.
	if err := st.ConvertLegacy(sigCtx); err != nil {
		return fmt.Errorf("convert tasks: %w", err)
	}
	// Tasks: the poller hands every observation to the runner (non-blocking);
	// the runner also wakes every 15 s for time conditions.
	runner := automation.NewRunner(st, queue, cfg.Location, time.Now)
	runner.SetWriteTTL(ttl.EngineTTL) // waits as long as the queue keeps the write, at most 10 min
	// After a batch: one early poll, so the next comparison sees its effect.
	runner.SetAfterBatch(func(settings bool) { poller.PollSoon(readAfterApply, settings) })
	// Price conditions: stored prices and fees, reloaded at most once a minute; shared with the API.
	taskPrices := automation.NewPriceCache(func(ctx context.Context, from, to time.Time) ([]prices.Price, error) {
		return st.Prices(ctx, prices.Area, from, to)
	}, st.PriceComponents, time.Now)
	runner.SetPrices(taskPrices.Lookup)
	poller.OnTick(runner.Handle)

	var fetcher *prices.Fetcher
	var refresher api.PriceRefresher // stays a nil interface when fetching is off
	// PRICES_URL is Elering's default URL; the other providers use their own.
	// Settings chooses the provider, can override the URL and sets the schedule.
	priceDefault := cfg.PricesURL
	priceDefaultURL := func(provider string) string {
		if provider == prices.DefaultProvider {
			return priceDefault
		}
		p, _ := prices.ProviderByID(provider)
		return p.DefaultURL
	}
	if cfg.PricesURL != "" {
		src, _ := prices.Build(prices.DefaultProvider, priceDefault)
		fetcher = prices.NewFetcher(st, src, time.Now)
		fetcher.UseSettings(st, priceDefaultURL, prices.Build, cfg.Location)
		refresher = fetcher
	}

	srv, err = api.New(api.Options{
		BasePath:         cfg.BasePath,
		PasswordHash:     cfg.OwnerPasswordHash,
		SessionSecret:    cfg.SessionSecret,
		Commander:        queue,
		Observer:         poller,
		Store:            st,
		ConfigStore:      st,
		TaskReloader:     runner,
		TaskReporter:     runner,
		TimeoutsReloader: ttl,
		PollSetter:       poller,
		PollDefault:      cfg.PollInterval,
		TaskStore:        st,
		PriceStore:       st,
		TaskPrices:       taskPrices.Lookup,
		PriceRefresher:   refresher,
		PriceDefaultURL:  priceDefaultURL,
		Location:         cfg.Location,
		Logger:           logger,
	})
	if err != nil {
		return err
	}

	// The worker, runner and poller outlive the signal context: they stop only
	// after the HTTP server has drained, and before the store is closed.
	workCtx, stopWork := context.WithCancel(context.Background())
	defer stopWork()
	var wg sync.WaitGroup
	wg.Add(3)
	go func() { defer wg.Done(); queue.Run(workCtx) }()
	go func() { defer wg.Done(); runner.Run(workCtx) }()
	go func() { defer wg.Done(); poller.Run(workCtx) }()
	if fetcher != nil {
		wg.Add(1)
		go func() { defer wg.Done(); fetcher.Run(workCtx) }()
	} else {
		logger.Printf("aquarea-control: electricity price fetching is off (PRICES_URL=off)")
	}

	hs := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    32 << 10,
	}
	serveErr := make(chan error, 1)
	go func() { serveErr <- hs.ListenAndServe() }()
	logger.Printf("aquarea-control: listening on %s, base path %s", cfg.ListenAddr, cfg.BasePath)

	var runErr error
	select {
	case <-sigCtx.Done():
		logger.Print("aquarea-control: shutting down")
	case err := <-serveErr:
		if !errors.Is(err, http.ErrServerClosed) {
			runErr = err
		}
	}
	shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := hs.Shutdown(shutCtx); err != nil {
		logger.Printf("aquarea-control: http shutdown: %v", err)
	}
	stopWork()
	wg.Wait()
	return runErr // st.Close runs via defer, after the runner has stopped
}
