package prices

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

// Client reads the Estonian day-ahead prices (Nord Pool's exchange prices)
// from Elering's price API: the "elering" provider, the default.
type Client struct {
	base string
	hc   *http.Client
}

// NewClient returns a client for baseURL (e.g. config.DefaultPricesURL).
func NewClient(baseURL string, hc *http.Client) *Client {
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	return &Client{base: baseURL, hc: hc}
}

const isoMillis = "2006-01-02T15:04:05.000Z"

// Fetch returns the Area prices of slots starting in [from, to).
func (c *Client) Fetch(ctx context.Context, from, to time.Time) ([]Price, error) {
	u, err := url.Parse(c.base)
	if err != nil {
		return nil, err
	}
	q := u.Query()
	q.Set("start", from.UTC().Format(isoMillis))
	q.Set("end", to.Add(-time.Millisecond).UTC().Format(isoMillis))
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("prices: HTTP %d", resp.StatusCode)
	}
	var body struct {
		Success bool `json:"success"`
		Data    map[string][]struct {
			Timestamp int64   `json:"timestamp"`
			Price     float64 `json:"price"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&body); err != nil {
		return nil, fmt.Errorf("prices: decode: %w", err)
	}
	if !body.Success {
		return nil, errors.New("prices: the API answered success=false")
	}
	var out []Price
	for _, p := range body.Data[Area] {
		t := time.Unix(p.Timestamp, 0).UTC()
		if t.Before(from) || !t.Before(to) {
			continue
		}
		out = append(out, Price{T: t, EURMWh: p.Price})
	}
	return out, nil
}

func init() {
	Register(Provider{
		ID:         "elering",
		Name:       "Elering",
		Note:       "Elering, Estonia's grid operator, republishes the Nord Pool day-ahead price for Estonia. One request per fetch.",
		DefaultURL: "https://dashboard.elering.ee/api/nps/price",
		New:        func(url string) Source { return NewClient(url, nil) },
	})
}
