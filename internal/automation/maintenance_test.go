package automation

import (
	"testing"
	"time"
)

func TestMaintenanceActiveExpired(t *testing.T) {
	now := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name            string
		m               Maintenance
		active, expired bool
	}{
		{"off", Maintenance{}, false, false},
		{"timed, running", Maintenance{Until: now.Add(time.Minute)}, true, false},
		{"timed, up", Maintenance{Until: now}, false, true},
		{"indefinite", Maintenance{Indefinite: true}, true, false},
	} {
		if a, e := c.m.Active(now), c.m.Expired(now); a != c.active || e != c.expired {
			t.Errorf("%s: active %v expired %v", c.name, a, e)
		}
	}
}
