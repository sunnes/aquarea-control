package api

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"aquarea-control/internal/prices"
	"aquarea-control/internal/store"
)

// PriceStore is the persistence the price and display endpoints need (store.PG).
type PriceStore interface {
	Prices(ctx context.Context, area string, from, to time.Time) ([]prices.Price, error)
	PriceDayNeighbours(ctx context.Context, area string, from, to time.Time) (prev, next *time.Time, err error)
	Display(ctx context.Context) (store.DisplaySettings, error)
	SaveDisplay(ctx context.Context, d store.DisplaySettings) error
	PriceComponents(ctx context.Context) (prices.Components, error)
	SavePriceComponents(ctx context.Context, c prices.Components) error
	PriceFetchSettings(ctx context.Context) (prices.FetchSettings, error)
	SavePriceFetchSettings(ctx context.Context, f prices.FetchSettings) error
}

type priceJSON struct {
	T      time.Time `json:"t"`
	EURMWh float64   `json:"eurMwh"`
}

func (s *Server) pricesUnavailable(w http.ResponseWriter) bool {
	if s.prices == nil {
		writeError(w, http.StatusServiceUnavailable, "prices unavailable")
		return true
	}
	return false
}

// handlePrices returns one day of prices, cut at midnights in the configured
// zone, with the nearest days before and after that have prices.
func (s *Server) handlePrices(w http.ResponseWriter, r *http.Request) {
	if s.pricesUnavailable(w) {
		return
	}
	now := s.now().In(s.loc)
	today := now.Format(time.DateOnly)
	day := today
	if v := r.URL.Query().Get("day"); v != "" {
		day = v
	}
	d, err := time.ParseInLocation(time.DateOnly, day, s.loc)
	if err != nil {
		writeError(w, http.StatusBadRequest, "day must be YYYY-MM-DD")
		return
	}
	from := time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, s.loc)
	to := from.AddDate(0, 0, 1)
	ps, err := s.prices.Prices(r.Context(), prices.Area, from, to)
	if err != nil {
		s.log.Printf("api: prices: %v", err)
		writeError(w, http.StatusInternalServerError, "prices unavailable")
		return
	}
	prev, next, err := s.prices.PriceDayNeighbours(r.Context(), prices.Area, from, to)
	if err != nil {
		s.log.Printf("api: price neighbours: %v", err)
		writeError(w, http.StatusInternalServerError, "prices unavailable")
		return
	}
	comps, err := s.prices.PriceComponents(r.Context())
	if err != nil {
		s.log.Printf("api: price components: %v", err)
		writeError(w, http.StatusInternalServerError, "prices unavailable")
		return
	}
	dayOf := func(t *time.Time) *string {
		if t == nil {
			return nil
		}
		v := t.In(s.loc).Format(time.DateOnly)
		return &v
	}
	out := make([]priceJSON, 0, len(ps))
	for _, p := range ps {
		out = append(out, priceJSON{T: p.T.UTC(), EURMWh: p.EURMWh})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"day": from.Format(time.DateOnly), "today": today, "timezone": s.loc.String(),
		"from": from.UTC(), "to": to.UTC(), "components": comps,
		"prevDay": dayOf(prev), "nextDay": dayOf(next), "prices": out,
	})
}

type displayJSON struct {
	ShowPrices bool `json:"showPrices"`
}

func (s *Server) handleGetDisplay(w http.ResponseWriter, r *http.Request) {
	if s.pricesUnavailable(w) {
		return
	}
	d, err := s.prices.Display(r.Context())
	if err != nil {
		s.log.Printf("api: display: %v", err)
		writeError(w, http.StatusInternalServerError, "display settings unavailable")
		return
	}
	writeJSON(w, http.StatusOK, displayJSON{ShowPrices: d.ShowPrices})
}

func (s *Server) handlePutDisplay(w http.ResponseWriter, r *http.Request) {
	if s.pricesUnavailable(w) {
		return
	}
	var in struct {
		ShowPrices *bool `json:"showPrices"`
	}
	if err := readJSON(w, r, &in); err != nil || in.ShowPrices == nil {
		writeError(w, http.StatusBadRequest, `body must be {"showPrices": true|false}`)
		return
	}
	if err := s.prices.SaveDisplay(r.Context(), store.DisplaySettings{ShowPrices: *in.ShowPrices}); err != nil {
		s.log.Printf("api: save display: %v", err)
		writeError(w, http.StatusInternalServerError, "could not save display settings")
		return
	}
	writeJSON(w, http.StatusOK, displayJSON{ShowPrices: *in.ShowPrices})
}

func (s *Server) handleGetPriceComponents(w http.ResponseWriter, r *http.Request) {
	if s.pricesUnavailable(w) {
		return
	}
	c, err := s.prices.PriceComponents(r.Context())
	if err != nil {
		s.log.Printf("api: price components: %v", err)
		writeError(w, http.StatusInternalServerError, "price settings unavailable")
		return
	}
	writeJSON(w, http.StatusOK, c)
}

func (s *Server) handlePutPriceComponents(w http.ResponseWriter, r *http.Request) {
	if s.pricesUnavailable(w) {
		return
	}
	var raw struct {
		VATPercent     *float64 `json:"vatPercent"`
		Network        *float64 `json:"network"`
		Renewable      *float64 `json:"renewable"`
		SupplySecurity *float64 `json:"supplySecurity"`
		Excise         *float64 `json:"excise"`
		Margin         *float64 `json:"margin"`
	}
	if err := readJSON(w, r, &raw); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	for _, p := range []*float64{raw.VATPercent, raw.Network, raw.Renewable, raw.SupplySecurity, raw.Excise, raw.Margin} {
		if p == nil {
			writeError(w, http.StatusBadRequest, "vatPercent, network, renewable, supplySecurity, excise and margin are required")
			return
		}
	}
	c := prices.Components{VATPercent: *raw.VATPercent, Network: *raw.Network, Renewable: *raw.Renewable,
		SupplySecurity: *raw.SupplySecurity, Excise: *raw.Excise, Margin: *raw.Margin}
	if err := c.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.prices.SavePriceComponents(r.Context(), c); err != nil {
		s.log.Printf("api: save price components: %v", err)
		writeError(w, http.StatusInternalServerError, "could not save price settings")
		return
	}
	writeJSON(w, http.StatusOK, c)
}

// PriceRefresher fetches today's and tomorrow's prices on demand, reports
// its schedule, and picks up changed settings (prices.Fetcher).
type PriceRefresher interface {
	Refresh(ctx context.Context) (int, error)
	Status() prices.Status
	Reload()
}

// refreshGap is the least time between two owner refreshes.
const refreshGap = 30 * time.Second

func (s *Server) handleRefreshPrices(w http.ResponseWriter, r *http.Request) {
	if s.priceRefresh == nil {
		writeError(w, http.StatusServiceUnavailable, "price fetching is off")
		return
	}
	now := s.now()
	s.refreshMu.Lock()
	if wait := s.lastRefresh.Add(refreshGap).Sub(now); !s.lastRefresh.IsZero() && wait > 0 {
		s.refreshMu.Unlock()
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		writeError(w, http.StatusTooManyRequests, "prices were just refreshed; try again in a moment")
		return
	}
	s.lastRefresh = now
	s.refreshMu.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), 50*time.Second) // below the server's WriteTimeout
	defer cancel()
	n, err := s.priceRefresh.Refresh(ctx)
	if err != nil {
		s.log.Printf("api: refresh prices: %v", err)
		writeError(w, http.StatusBadGateway, "could not refresh prices: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"slots": n})
}
