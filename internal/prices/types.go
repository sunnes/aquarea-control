// Package prices fetches the Estonian exchange electricity price from
// Elering and keeps it in the store, for the Tasks page chart and, later,
// price-aware tasks.
package prices

import (
	"errors"
	"fmt"
	"time"
)

// Area is the price area stored and shown.
const Area = "ee"

// Price is the exchange price of one slot (15 minutes, older data hourly)
// starting at T, in EUR/MWh.
type Price struct {
	T      time.Time
	EURMWh float64
}

// Components are the parts of the consumer price besides the exchange price,
// in cents per kWh including VAT, and the VAT added to the exchange price.
// Defaults are börsihind.ee's (Elektrilevi Võrk 1 and state fees).
type Components struct {
	VATPercent     float64 `json:"vatPercent"`
	Network        float64 `json:"network"`
	Renewable      float64 `json:"renewable"`
	SupplySecurity float64 `json:"supplySecurity"`
	Excise         float64 `json:"excise"`
	Margin         float64 `json:"margin"`
}

// DefaultComponents returns the rates used until the owner changes them.
func DefaultComponents() Components {
	return Components{VATPercent: 24, Network: 9.57, Renewable: 1.04, SupplySecurity: 0.94, Excise: 0.26}
}

// Validate checks the ranges: VAT 0–50 %, each fee 0–100 c/kWh.
func (c Components) Validate() error {
	if c.VATPercent < 0 || c.VATPercent > 50 {
		return errors.New("VAT must be between 0 and 50 %")
	}
	for _, f := range []struct {
		name string
		v    float64
	}{{"network fee", c.Network}, {"renewable energy fee", c.Renewable}, {"supply security fee", c.SupplySecurity}, {"excise", c.Excise}, {"seller margin", c.Margin}} {
		if f.v < 0 || f.v > 100 {
			return fmt.Errorf("%s must be between 0 and 100 c/kWh", f.name)
		}
	}
	return nil
}
