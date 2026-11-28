package prices

import (
	"fmt"
	"sync"
)

// A Provider is one price source the service can use (a plugin). Exactly one
// is used at a time, chosen on Settings; the others stay registered so the
// owner can switch without a new build.
type Provider struct {
	// ID is stored in the settings ("elering", "nordpool").
	ID string
	// Name and Note are shown on Settings.
	Name, Note string
	// DefaultURL is used when the owner leaves the URL empty.
	DefaultURL string
	// New makes the source for url.
	New func(url string) Source
}

// DefaultProvider is used when none was chosen.
const DefaultProvider = "elering"

var (
	regMu     sync.Mutex
	providers []Provider
)

// Register adds a provider (from an init function). A duplicate ID panics.
func Register(p Provider) {
	regMu.Lock()
	defer regMu.Unlock()
	for _, q := range providers {
		if q.ID == p.ID {
			panic(fmt.Sprintf("prices: provider %q registered twice", p.ID))
		}
	}
	providers = append(providers, p)
}

// Providers lists the registered providers, the default first.
func Providers() []Provider {
	regMu.Lock()
	defer regMu.Unlock()
	out := make([]Provider, 0, len(providers))
	for _, p := range providers {
		if p.ID == DefaultProvider {
			out = append([]Provider{p}, out...)
		} else {
			out = append(out, p)
		}
	}
	return out
}

// ProviderByID returns the provider with id ("" is the default).
func ProviderByID(id string) (Provider, bool) {
	if id == "" {
		id = DefaultProvider
	}
	regMu.Lock()
	defer regMu.Unlock()
	for _, p := range providers {
		if p.ID == id {
			return p, true
		}
	}
	return Provider{}, false
}
