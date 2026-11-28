package automation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sort"
	"sync"
	"time"

	"aquarea-control/internal/prices"
)

// PriceLookup returns the price in c/kWh of the slot containing t: the
// consumer total (exchange with VAT plus fees) or, with exchange, the bare
// exchange price without VAT. ok is false when no price covers t.
type PriceLookup func(t time.Time, exchange bool) (v float64, ok bool)

const (
	quarter = 15 * time.Minute
	hour    = time.Hour
)

// PriceTable is a sorted set of slot prices with the fees to add.
type PriceTable struct {
	ps   []prices.Price
	fees prices.Components
}

// NewPriceTable sorts the prices by start time.
func NewPriceTable(ps []prices.Price, fees prices.Components) PriceTable {
	cp := append([]prices.Price(nil), ps...)
	sort.Slice(cp, func(i, j int) bool { return cp[i].T.Before(cp[j].T) })
	return PriceTable{ps: cp, fees: fees}
}

// At is a PriceLookup. A slot lasts 15 minutes; older hourly data lasts an
// hour (a price an hour after the one before it, followed by one an hour
// later or by none). A missing row is a slot without a price (unknown).
func (p PriceTable) At(t time.Time, exchange bool) (float64, bool) {
	i := sort.Search(len(p.ps), func(i int) bool { return p.ps[i].T.After(t) }) - 1
	if i < 0 {
		return 0, false
	}
	if !t.Before(p.ps[i].T.Add(p.slotLen(i))) {
		return 0, false
	}
	eur := p.ps[i].EURMWh
	if exchange {
		return eur / 10, true
	}
	f := p.fees
	return eur*(1+f.VATPercent/100)/10 + f.Network + f.Renewable + f.SupplySecurity + f.Excise + f.Margin, true
}

// slotLen is how long price i is valid: an hour only for hourly data.
func (p PriceTable) slotLen(i int) time.Duration {
	gap := func(a, b int) time.Duration { return p.ps[b].T.Sub(p.ps[a].T) }
	prevHourly := i > 0 && gap(i-1, i) == hour
	nextHourly := i+1 < len(p.ps) && gap(i, i+1) == hour
	switch {
	case nextHourly && (i == 0 || prevHourly):
		return hour
	case i+1 == len(p.ps) && prevHourly:
		return hour
	}
	return quarter
}

// --- the price condition ---

type priceCond struct {
	atMost   bool
	value    float64
	exchange bool
}

func parsePrice(raw json.RawMessage) (Expr, error) {
	var v struct {
		Op    string   `json:"op"`
		Value *float64 `json:"value"`
		Basis string   `json:"basis"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, err
	}
	if v.Op != "at_most" && v.Op != "at_least" {
		return nil, errors.New("price: op must be at_most or at_least")
	}
	if v.Value == nil || *v.Value < -100 || *v.Value > 1000 {
		return nil, errors.New("price: value must be between -100 and 1000 c/kWh")
	}
	if v.Basis != "" && v.Basis != "total" && v.Basis != "exchange" {
		return nil, errors.New("price: basis must be total or exchange")
	}
	return priceCond{atMost: v.Op == "at_most", value: *v.Value, exchange: v.Basis == "exchange"}, nil
}

func (c priceCond) Eval(s Snapshot) Tri {
	if s.Price == nil {
		return Unknown
	}
	v, ok := s.Price(s.Now, c.exchange)
	if !ok {
		return Unknown
	}
	if c.atMost {
		return tri(v <= c.value)
	}
	return tri(v >= c.value)
}

func init() { RegisterCondition("price", parsePrice) }

// --- until WHEN no longer holds ---

// WhenEnds is the UNTIL that ends a task as soon as its WHEN is no longer true.
const WhenEnds = "when_ends"

// ParseUntil parses an UNTIL: nil for none, NOT(when) for {"kind":"when_ends"},
// otherwise a condition tree.
func ParseUntil(raw json.RawMessage, when Expr) (Expr, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var n node
	if err := json.Unmarshal(raw, &n); err == nil && n.Kind == WhenEnds && n.Op == "" {
		return notExpr{when}, nil
	}
	return ParseTree(raw)
}

// --- cache ---

// PriceCacheTTL is how long loaded prices and fees are reused.
const PriceCacheTTL = time.Minute

// PriceCache loads prices around now and the fees, at most once per TTL.
type PriceCache struct {
	load  func(ctx context.Context, from, to time.Time) ([]prices.Price, error)
	fees  func(ctx context.Context) (prices.Components, error)
	now   func() time.Time
	mu    sync.Mutex
	at    time.Time
	table PriceTable
}

func NewPriceCache(load func(ctx context.Context, from, to time.Time) ([]prices.Price, error),
	fees func(ctx context.Context) (prices.Components, error), now func() time.Time) *PriceCache {
	if now == nil {
		now = time.Now
	}
	return &PriceCache{load: load, fees: fees, now: now}
}

// Lookup returns a lookup over the cached prices, reloading them when stale.
// A failed load keeps the previous prices (none: every price is unknown).
func (c *PriceCache) Lookup(ctx context.Context) PriceLookup {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if c.at.IsZero() || now.Sub(c.at) >= PriceCacheTTL {
		if err := c.reload(ctx, now); err != nil {
			log.Printf("automation: prices: %v", err)
		}
		c.at = now
	}
	return c.table.At
}

func (c *PriceCache) reload(ctx context.Context, now time.Time) error {
	ps, err := c.load(ctx, now.Add(-2*time.Hour), now.Add(72*time.Hour))
	if err != nil {
		return fmt.Errorf("load: %w", err)
	}
	f, err := c.fees(ctx)
	if err != nil {
		return fmt.Errorf("fees: %w", err)
	}
	c.table = NewPriceTable(ps, f)
	return nil
}
