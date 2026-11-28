package api

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"aquarea-control/internal/prices"
)

type priceStatusJSON struct {
	LastAt    *time.Time `json:"lastAt"`
	LastOK    bool       `json:"lastOk"`
	LastError string     `json:"lastError,omitempty"`
	LastSlots int        `json:"lastSlots"`
	LastKind  string     `json:"lastKind,omitempty"`
	// LastSource is the provider ID the last fetch used.
	LastSource string     `json:"lastSource,omitempty"`
	NextAt     *time.Time `json:"nextAt"`
}

// priceProviderJSON is one price source the owner can choose.
type priceProviderJSON struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Note       string `json:"note"`
	DefaultURL string `json:"defaultUrl"`
}

type priceFetchJSON struct {
	// Enabled is false when the server has fetching off (PRICES_URL=off).
	Enabled  bool            `json:"enabled"`
	Schedule prices.Schedule `json:"schedule"`
	// Provider is the chosen source; Providers are all registered ones.
	Provider  string              `json:"provider"`
	Providers []priceProviderJSON `json:"providers"`
	// URL is the owner's price API URL ("" uses DefaultURL).
	URL        string          `json:"url"`
	DefaultURL string          `json:"defaultUrl"`
	Timezone   string          `json:"timezone"`
	Status     priceStatusJSON `json:"status"`
}

func utcPtr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	u := t.UTC()
	return &u
}

// priceDefaultURL is the URL used for provider when the owner sets none.
func (s *Server) priceDefaultURL(provider string) string {
	if s.priceDefURL != nil {
		return s.priceDefURL(provider)
	}
	p, _ := prices.ProviderByID(provider)
	return p.DefaultURL
}

func (s *Server) priceFetchView(f prices.FetchSettings) priceFetchJSON {
	sch := f.Schedule.Normalize()
	if sch.Times == nil {
		sch.Times = []string{}
	}
	out := priceFetchJSON{Enabled: s.priceRefresh != nil, Schedule: sch, Provider: f.ProviderID(), URL: f.URL,
		DefaultURL: s.priceDefaultURL(f.ProviderID()), Timezone: s.loc.String(), Providers: []priceProviderJSON{}}
	for _, p := range prices.Providers() {
		out.Providers = append(out.Providers, priceProviderJSON{ID: p.ID, Name: p.Name, Note: p.Note, DefaultURL: s.priceDefaultURL(p.ID)})
	}
	if s.priceRefresh != nil {
		st := s.priceRefresh.Status()
		out.Status = priceStatusJSON{LastAt: utcPtr(st.LastAt), LastOK: st.LastOK, LastError: st.LastError,
			LastSlots: st.LastSlots, LastKind: st.LastKind, LastSource: st.LastSource, NextAt: utcPtr(st.NextAt)}
	}
	return out
}

func (s *Server) handleGetPriceFetch(w http.ResponseWriter, r *http.Request) {
	if s.pricesUnavailable(w) {
		return
	}
	f, err := s.prices.PriceFetchSettings(r.Context())
	if err != nil {
		s.log.Printf("api: price fetch settings: %v", err)
		writeError(w, http.StatusInternalServerError, "price fetch settings unavailable")
		return
	}
	writeJSON(w, http.StatusOK, s.priceFetchView(f))
}

// handlePutPriceFetch saves the price schedule and source URL; the fetcher
// picks them up at once.
func (s *Server) handlePutPriceFetch(w http.ResponseWriter, r *http.Request) {
	if s.pricesUnavailable(w) {
		return
	}
	var in struct {
		Schedule *prices.Schedule `json:"schedule"`
		Provider string           `json:"provider"`
		URL      *string          `json:"url"`
	}
	if err := readJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if in.Schedule == nil || in.URL == nil {
		writeError(w, http.StatusBadRequest, "schedule and url are required")
		return
	}
	f := prices.FetchSettings{Schedule: in.Schedule.Normalize(), Provider: in.Provider, URL: strings.TrimSpace(*in.URL)}
	if _, ok := prices.ProviderByID(f.Provider); !ok {
		writeError(w, http.StatusBadRequest, "unknown price source "+strconv.Quote(f.Provider))
		return
	}
	if err := f.Schedule.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := prices.ValidateURL(f.URL); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	old, err := s.prices.PriceFetchSettings(r.Context())
	if err != nil {
		s.log.Printf("api: price fetch settings: %v", err)
		writeError(w, http.StatusInternalServerError, "price fetch settings unavailable")
		return
	}
	if err := s.prices.SavePriceFetchSettings(r.Context(), f); err != nil {
		s.log.Printf("api: save price fetch settings: %v", err)
		writeError(w, http.StatusInternalServerError, "could not save price fetch settings")
		return
	}
	if s.priceRefresh != nil {
		s.priceRefresh.Reload()
	}
	if s.cfgStore != nil {
		after, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), reloadTimeout)
		defer cancel()
		if err := s.cfgStore.LogEvent(after, "price_fetch_changed", "price fetch schedule or source changed",
			map[string]any{"old": old, "new": f}); err != nil {
			s.log.Printf("api: log price_fetch_changed: %v", err)
		}
	}
	// The fetcher plans its next run in the background; the status may lag.
	writeJSON(w, http.StatusOK, s.priceFetchView(f))
}
