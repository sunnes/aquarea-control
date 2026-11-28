package automation

import "time"

// Maintenance is maintenance mode: while it is active the runner starts and
// sends nothing. The zero value is off.
type Maintenance struct {
	// Until is when a timed pause ends (zero with Indefinite or when off).
	Until time.Time
	// Indefinite: on until the owner ends it.
	Indefinite bool
}

// Active reports whether maintenance mode is on at now.
func (m Maintenance) Active(now time.Time) bool {
	return m.Indefinite || now.Before(m.Until)
}

// Expired reports a timed pause whose end has passed (not one the owner ended).
func (m Maintenance) Expired(now time.Time) bool {
	return !m.Indefinite && !m.Until.IsZero() && !now.Before(m.Until)
}
