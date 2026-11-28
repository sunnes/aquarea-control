package config

import (
	"strings"
	"testing"
	"time"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func base() map[string]string {
	return map[string]string{
		"DATABASE_URL":        "postgres://u:p@localhost:5432/db",
		"ESP_URL":             "http://fake:8080",
		"OWNER_PASSWORD_HASH": "hash",
		"SESSION_SECRET":      "secret",
	}
}

func TestLoadDefaults(t *testing.T) {
	c, err := Load(env(base()))
	if err != nil {
		t.Fatal(err)
	}
	if c.ListenAddr != ":8080" || c.BasePath != "/" || c.ESPUser != "aquarea" || c.PollInterval != time.Minute {
		t.Fatalf("unexpected defaults: %+v", c)
	}
}

func TestLoadRequiresVariables(t *testing.T) {
	for _, k := range []string{"OWNER_PASSWORD_HASH", "SESSION_SECRET", "DATABASE_URL", "ESP_URL"} {
		m := base()
		delete(m, k)
		_, err := Load(env(m))
		if err == nil || !strings.Contains(err.Error(), k) {
			t.Errorf("missing %s: error %v does not name it", k, err)
		}
	}
}

func TestBasePathNormalised(t *testing.T) {
	for in, want := range map[string]string{"aquarea": "/aquarea", "/aquarea/": "/aquarea", "/": "/", "": "/", "/a/b/": "/a/b"} {
		m := base()
		m["BASE_PATH"] = in
		c, err := Load(env(m))
		if err != nil || c.BasePath != want {
			t.Errorf("%q: got %q, %v; want %q", in, c.BasePath, err, want)
		}
	}
}

func TestPollInterval(t *testing.T) {
	m := base()
	m["POLL_INTERVAL"] = "30s"
	c, err := Load(env(m))
	if err != nil || c.PollInterval != 30*time.Second {
		t.Fatalf("got %v, %v", c.PollInterval, err)
	}
	m["POLL_INTERVAL"] = "soon"
	if _, err := Load(env(m)); err == nil || !strings.Contains(err.Error(), "POLL_INTERVAL") {
		t.Fatalf("invalid interval error: %v", err)
	}
}

func TestWhitespaceOnlyRequiredValuesAreErrors(t *testing.T) {
	for _, k := range []string{"OWNER_PASSWORD_HASH", "SESSION_SECRET", "DATABASE_URL", "ESP_URL"} {
		m := base()
		m[k] = "  \t "
		_, err := Load(env(m))
		if err == nil || !strings.Contains(err.Error(), k) {
			t.Errorf("whitespace %s: error %v does not name it", k, err)
		}
	}
}

func TestBasePathInnerDoubleSlash(t *testing.T) {
	for in, want := range map[string]string{"/a//b": "/a/b", "//aquarea//": "/aquarea", "a///b/": "/a/b"} {
		m := base()
		m["BASE_PATH"] = in
		c, err := Load(env(m))
		if err != nil || c.BasePath != want {
			t.Errorf("%q: got %q, %v; want %q", in, c.BasePath, err, want)
		}
	}
	for _, in := range []string{"/a/../b", "/./a", "/a b", "/a?x", "/a#b", `/a\b`} {
		m := base()
		m["BASE_PATH"] = in
		if _, err := Load(env(m)); err == nil || !strings.Contains(err.Error(), "BASE_PATH") {
			t.Errorf("%q: want BASE_PATH error, got %v", in, err)
		}
	}
}

func TestESPUserOverride(t *testing.T) {
	m := base()
	m["ESP_USER"] = "other"
	c, err := Load(env(m))
	if err != nil || c.ESPUser != "other" {
		t.Fatalf("got %q, %v", c.ESPUser, err)
	}
}

func TestPollIntervalNonPositiveRejected(t *testing.T) {
	for _, v := range []string{"0s", "-1m"} {
		m := base()
		m["POLL_INTERVAL"] = v
		if _, err := Load(env(m)); err == nil || !strings.Contains(err.Error(), "POLL_INTERVAL") {
			t.Errorf("%s: want POLL_INTERVAL error, got %v", v, err)
		}
	}
}

func TestPollIntervalBelowOneMinuteWarns(t *testing.T) {
	m := base()
	for _, tc := range []struct {
		v    string
		warn bool
	}{{"", false}, {"1m", false}, {"5m", false}, {"59s", true}, {"5s", true}} {
		m["POLL_INTERVAL"] = tc.v
		c, err := Load(env(m))
		if err != nil {
			t.Fatal(err)
		}
		w := strings.Join(c.Warnings(), "\n")
		if got := strings.Contains(w, "polling faster than once a minute is for development only"); got != tc.warn {
			t.Errorf("POLL_INTERVAL %q: warnings %q, want warning %v", tc.v, w, tc.warn)
		}
	}
}

func TestTimezone(t *testing.T) {
	c, err := Load(env(base()))
	if err != nil || c.Location != time.UTC {
		t.Fatalf("default location = %v, %v", c.Location, err)
	}
	m := base()
	m["TIMEZONE"] = "Europe/Tallinn"
	c, err = Load(env(m))
	if err != nil || c.Location.String() != "Europe/Tallinn" {
		t.Fatalf("location = %v, %v", c.Location, err)
	}
	m["TIMEZONE"] = "Mars/Base"
	if _, err := Load(env(m)); err == nil || !strings.Contains(err.Error(), "TIMEZONE") {
		t.Fatalf("invalid zone err = %v", err)
	}
}

func TestPricesURL(t *testing.T) {
	c, _ := Load(env(base()))
	if c.PricesURL != "https://dashboard.elering.ee/api/nps/price" {
		t.Fatalf("default PricesURL = %q", c.PricesURL)
	}
	m := base()
	m["PRICES_URL"] = "off"
	if c, _ := Load(env(m)); c.PricesURL != "" {
		t.Fatalf("off PricesURL = %q", c.PricesURL)
	}
	m["PRICES_URL"] = "http://127.0.0.1:9/p"
	if c, _ := Load(env(m)); c.PricesURL != "http://127.0.0.1:9/p" {
		t.Fatalf("custom PricesURL = %q", c.PricesURL)
	}
}
