package prices

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

// NordPool reads day-ahead prices from Nord Pool's data portal, the source
// börsihind.ee uses: the "nordpool" provider, kept for switching back.
type NordPool struct {
	base string
	hc   *http.Client
	cet  *time.Location
}

// NewNordPool returns a client for baseURL (config.DefaultNordPoolURL).
func NewNordPool(baseURL string, hc *http.Client) *NordPool {
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	cet, err := time.LoadLocation("Europe/Berlin") // delivery dates are CET/CEST
	if err != nil {
		cet = time.UTC
	}
	return &NordPool{base: baseURL, hc: hc, cet: cet}
}

// Fetch returns the EE prices of slots starting in [from, to), one request
// per CET delivery date the range touches.
func (n *NordPool) Fetch(ctx context.Context, from, to time.Time) ([]Price, error) {
	first := from.In(n.cet)
	last := to.Add(-time.Millisecond).In(n.cet)
	day := time.Date(first.Year(), first.Month(), first.Day(), 12, 0, 0, 0, n.cet)
	end := time.Date(last.Year(), last.Month(), last.Day(), 12, 0, 0, 0, n.cet)
	var out []Price
	for ; !day.After(end); day = day.AddDate(0, 0, 1) {
		ps, err := n.fetchDate(ctx, day.Format(time.DateOnly))
		if err != nil {
			return nil, err
		}
		for _, p := range ps {
			if !p.T.Before(from) && p.T.Before(to) {
				out = append(out, p)
			}
		}
	}
	return out, nil
}

func (n *NordPool) fetchDate(ctx context.Context, date string) ([]Price, error) {
	u, err := url.Parse(n.base)
	if err != nil {
		return nil, err
	}
	q := u.Query()
	q.Set("currency", "EUR")
	q.Set("market", "DayAhead")
	q.Set("deliveryArea", "EE")
	q.Set("date", date)
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := n.hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNoContent {
		return nil, nil // not published yet
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("nordpool %s: HTTP %d", date, resp.StatusCode)
	}
	var body struct {
		Entries []struct {
			DeliveryStart time.Time           `json:"deliveryStart"`
			EntryPerArea  map[string]*float64 `json:"entryPerArea"`
		} `json:"multiAreaEntries"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&body); err != nil {
		return nil, fmt.Errorf("nordpool %s: decode: %w", date, err)
	}
	var out []Price
	for _, e := range body.Entries {
		if v := e.EntryPerArea["EE"]; v != nil {
			out = append(out, Price{T: e.DeliveryStart.UTC(), EURMWh: *v})
		}
	}
	return out, nil
}

func init() {
	Register(Provider{
		ID:         "nordpool",
		Name:       "Nord Pool",
		Note:       "Nord Pool's data portal, the exchange itself (what börsihind.ee uses). One request per delivery day; a free endpoint Nord Pool may limit.",
		DefaultURL: "https://dataportal-api.nordpoolgroup.com/api/DayAheadPrices",
		New:        func(url string) Source { return NewNordPool(url, nil) },
	})
}
