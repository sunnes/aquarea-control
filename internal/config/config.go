// Package config loads and validates service configuration from the environment.
package config

import (
	"fmt"
	"strings"
	"time"
)

type Config struct {
	ListenAddr        string
	BasePath          string
	DatabaseURL       string
	ESPURL            string
	ESPUser           string
	ESPPassword       string
	OwnerPasswordHash string
	SessionSecret     string
	PollInterval      time.Duration
	// Location is the zone task times are read in (TIMEZONE, default UTC).
	Location *time.Location
	// PricesURL is the Elering price API (PRICES_URL; "off" disables
	// fetching, leaving it empty).
	PricesURL string
}

// DefaultPricesURL is Elering's price API (Nord Pool's day-ahead prices), the
// only price source.
const DefaultPricesURL = "https://dashboard.elering.ee/api/nps/price"

// Load reads configuration through getenv (e.g. os.Getenv).
func Load(getenv func(string) string) (Config, error) {
	def := func(k, d string) string {
		if v := getenv(k); v != "" {
			return v
		}
		return d
	}
	c := Config{
		ListenAddr:        def("LISTEN_ADDR", ":8080"),
		DatabaseURL:       strings.TrimSpace(getenv("DATABASE_URL")),
		ESPURL:            strings.TrimSpace(getenv("ESP_URL")),
		ESPUser:           def("ESP_USER", "aquarea"),
		ESPPassword:       getenv("ESP_PASSWORD"),
		OwnerPasswordHash: strings.TrimSpace(getenv("OWNER_PASSWORD_HASH")),
		SessionSecret:     strings.TrimSpace(getenv("SESSION_SECRET")),
	}
	bp, err := normaliseBasePath(getenv("BASE_PATH"))
	if err != nil {
		return Config{}, err
	}
	c.BasePath = bp
	for _, r := range []struct{ name, val string }{
		{"DATABASE_URL", c.DatabaseURL},
		{"ESP_URL", c.ESPURL},
		{"OWNER_PASSWORD_HASH", c.OwnerPasswordHash},
		{"SESSION_SECRET", c.SessionSecret},
	} {
		if r.val == "" {
			return Config{}, fmt.Errorf("config: %s is required", r.name)
		}
	}
	c.PollInterval = time.Minute
	if v := getenv("POLL_INTERVAL"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			return Config{}, fmt.Errorf("config: POLL_INTERVAL %q is not a positive duration (e.g. 1m)", v)
		}
		c.PollInterval = d
	}
	c.PricesURL = DefaultPricesURL
	if v := strings.TrimSpace(getenv("PRICES_URL")); v == "off" {
		c.PricesURL = ""
	} else if v != "" {
		c.PricesURL = v
	}
	c.Location = time.UTC
	if v := strings.TrimSpace(getenv("TIMEZONE")); v != "" {
		loc, err := time.LoadLocation(v)
		if err != nil {
			return Config{}, fmt.Errorf("config: TIMEZONE %q is not a known time zone (e.g. Europe/Tallinn)", v)
		}
		c.Location = loc
	}
	return c, nil
}

// normaliseBasePath returns "/" or "/seg[/seg...]" without a trailing slash.
// Empty segments (leading, trailing or inner "//") are dropped; "." and ".."
// segments and characters outside [A-Za-z0-9._~-] are rejected, so the value
// is safe to use as a URL path prefix and a cookie Path.
func normaliseBasePath(p string) (string, error) {
	var segs []string
	for _, s := range strings.Split(strings.TrimSpace(p), "/") {
		if s == "" {
			continue
		}
		if s == "." || s == ".." {
			return "", fmt.Errorf("config: BASE_PATH %q must not contain . or .. segments", p)
		}
		for _, r := range s {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("._~-", r)) {
				return "", fmt.Errorf("config: BASE_PATH %q contains invalid character %q", p, r)
			}
		}
		segs = append(segs, s)
	}
	return "/" + strings.Join(segs, "/"), nil
}

// Warnings lists accepted but unusual settings, for logging at startup.
func (c Config) Warnings() []string {
	var w []string
	if c.PollInterval < time.Minute {
		w = append(w, fmt.Sprintf("POLL_INTERVAL %v: polling faster than once a minute is for development only", c.PollInterval))
	}
	return w
}
