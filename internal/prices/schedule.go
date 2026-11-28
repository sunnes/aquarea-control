package prices

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"sort"
	"time"
)

// Schedule modes.
const (
	// ModeAuto: check every TickInterval, fetch only what is missing (today;
	// tomorrow after 14:00 Tallinn time).
	ModeAuto = "auto"
	// ModeInterval: fetch today and tomorrow every EveryMinutes.
	ModeInterval = "interval"
	// ModeTimes: fetch today and tomorrow daily at each of Times.
	ModeTimes = "times"
	// ModeOff: no automatic fetching (Fetch now still works).
	ModeOff = "off"
)

// IntervalMinutes are the periods ModeInterval offers.
var IntervalMinutes = []int{15, 30, 60, 120, 180, 360, 720, 1440}

// MaxTimes bounds the daily times of ModeTimes.
const MaxTimes = 8

// MaxURLLen bounds a source URL.
const MaxURLLen = 500

// Schedule is when prices are fetched automatically.
type Schedule struct {
	Mode string `json:"mode"`
	// EveryMinutes is the ModeInterval period.
	EveryMinutes int `json:"everyMinutes,omitempty"`
	// Times are the ModeTimes local times, "HH:MM", sorted.
	Times []string `json:"times,omitempty"`
}

// FetchSettings is what the owner sets for price fetching.
type FetchSettings struct {
	Schedule Schedule `json:"schedule"`
	// Provider is the price source's ID ("" is DefaultProvider).
	Provider string `json:"provider,omitempty"`
	// URL is that provider's API; "" uses its default.
	URL string `json:"url"`
}

// ProviderID is the provider in use: the chosen one, or the default.
func (f FetchSettings) ProviderID() string {
	if f.Provider == "" {
		return DefaultProvider
	}
	return f.Provider
}

// Normalize fills the default mode and sorts the times.
func (s Schedule) Normalize() Schedule {
	if s.Mode == "" {
		s.Mode = ModeAuto
	}
	if s.Mode != ModeInterval {
		s.EveryMinutes = 0
	}
	if s.Mode != ModeTimes {
		s.Times = nil
	} else {
		s.Times = slices.Clone(s.Times)
		sort.Strings(s.Times)
	}
	return s
}

// Validate checks a normalized schedule.
func (s Schedule) Validate() error {
	switch s.Mode {
	case ModeAuto, ModeOff:
		return nil
	case ModeInterval:
		if !slices.Contains(IntervalMinutes, s.EveryMinutes) {
			return errors.New("everyMinutes must be one of 15, 30, 60, 120, 180, 360, 720, 1440")
		}
		return nil
	case ModeTimes:
		if len(s.Times) == 0 || len(s.Times) > MaxTimes {
			return fmt.Errorf("times must list 1 to %d times", MaxTimes)
		}
		for i, t := range s.Times {
			if _, _, ok := parseHM(t); !ok {
				return fmt.Errorf("time %q must be HH:MM (00:00 to 23:59)", t)
			}
			if i > 0 && s.Times[i-1] == t {
				return fmt.Errorf("time %s is listed twice", t)
			}
		}
		return nil
	}
	return errors.New("mode must be auto, interval, times or off")
}

// ValidateURL checks a price API URL ("" is allowed: the default).
func ValidateURL(v string) error {
	if v == "" {
		return nil
	}
	if len(v) > MaxURLLen {
		return fmt.Errorf("url is longer than %d characters", MaxURLLen)
	}
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.Fragment != "" {
		return errors.New("url must be an http(s) URL without credentials")
	}
	return nil
}

func parseHM(s string) (h, m int, ok bool) {
	if len(s) != 5 || s[2] != ':' {
		return 0, 0, false
	}
	t, err := time.Parse("15:04", s)
	if err != nil {
		return 0, 0, false
	}
	return t.Hour(), t.Minute(), true
}

// nextTime is the first of times strictly after now, in loc.
func nextTime(times []string, now time.Time, loc *time.Location) time.Time {
	n := now.In(loc)
	var best time.Time
	for day := 0; day <= 1; day++ {
		y, mo, d := n.AddDate(0, 0, day).Date()
		for _, t := range times {
			h, m, ok := parseHM(t)
			if !ok {
				continue
			}
			at := time.Date(y, mo, d, h, m, 0, 0, loc)
			if at.After(now) && (best.IsZero() || at.Before(best)) {
				best = at
			}
		}
		if !best.IsZero() {
			return best
		}
	}
	return best
}

// SettingsStore gives the owner's fetch settings (*store.PG satisfies it).
type SettingsStore interface {
	PriceFetchSettings(ctx context.Context) (FetchSettings, error)
}

// Build makes the source of the provider with id for url.
func Build(id, url string) (Source, error) {
	p, ok := ProviderByID(id)
	if !ok {
		return nil, fmt.Errorf("unknown price source %q", id)
	}
	return p.New(url), nil
}
