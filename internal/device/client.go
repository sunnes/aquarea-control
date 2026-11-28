package device

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Client talks to the proxy ESP. It implements Device.
type Client struct {
	base, user, pass string
	hc               *http.Client
}

var _ Device = (*Client)(nil)

func NewClient(baseURL, user, pass string, hc *http.Client) *Client {
	if hc == nil {
		hc = &http.Client{Timeout: 15 * time.Second}
	}
	return &Client{base: strings.TrimRight(baseURL, "/"), user: user, pass: pass, hc: hc}
}

func (c *Client) do(ctx context.Context, method, path string, q url.Values) (int, []byte, error) {
	u := c.base + path
	if len(q) > 0 {
		u += "?" + q.Encode() // encodes '+' as %2B
	}
	req, err := http.NewRequestWithContext(ctx, method, u, nil)
	if err != nil {
		return 0, nil, err
	}
	req.SetBasicAuth(c.user, c.pass)
	resp, err := c.hc.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, b, err
}

type stateReg struct {
	Raw int  `json:"raw"`
	Age *int `json:"age_s"`
}

type stateJSON struct {
	Power     string              `json:"power"`
	Mode      string              `json:"mode"`
	Quiet     *bool               `json:"quiet"`  // firmware with switches only
	Heater    *bool               `json:"heater"` // firmware with switches only
	Registers map[string]stateReg `json:"registers"`
}

// State reads GET /api/state.
//
// Register 22 is the tank temperature. Its text is "N C" where N is the SIGNED int8 of raw
// (finding from the proxy firmware, protocol.cpp describe), so TankTemp = float64(int8(raw)).
// Registers 20 (current error) and 24 (last error) fill ErrorCode and LastErrorCode.
// A current error H72 (register 20 raw == 38, tank sensor) makes the reading invalid;
// the last error does not, as it stays after the fault is gone.
func (c *Client) State(ctx context.Context) (State, error) {
	code, b, err := c.do(ctx, http.MethodGet, "/api/state", nil)
	if err != nil {
		return State{}, err
	}
	if code != http.StatusOK {
		return State{}, fmt.Errorf("state: http %d", code)
	}
	var j stateJSON
	if err := json.Unmarshal(b, &j); err != nil {
		return State{}, fmt.Errorf("state: %w", err)
	}
	st := State{At: time.Now(), Power: j.Power == "on", Mode: j.Mode, TankAgeSeconds: -1, Quiet: j.Quiet, Heater: j.Heater}
	if r, ok := j.Registers["20"]; ok {
		v := r.Raw
		st.ErrorCode = &v
	}
	if r, ok := j.Registers["24"]; ok {
		v := r.Raw
		st.LastErrorCode = &v
	}
	st.readings(j.Registers) // independent of the tank register
	r22, ok := j.Registers["22"]
	if !ok {
		return st, nil
	}
	st.TankTemp = float64(int8(r22.Raw))
	if r22.Age != nil {
		st.TankAgeSeconds = *r22.Age
	}
	st.Valid = j.Power != "" && j.Mode != "" // unknown power must never read as "off"
	if st.ErrorCode != nil && *st.ErrorCode == 38 {
		st.Valid = false
	}
	return st, nil
}

type resultJSON struct {
	OK      bool   `json:"ok"`
	Message string `json:"message"`
}

func (c *Client) write(ctx context.Context, path string, q url.Values) (WriteResult, error) {
	code, b, err := c.do(ctx, http.MethodPost, path, q)
	if err != nil {
		return WriteResult{}, err
	}
	var r resultJSON
	if err := json.Unmarshal(b, &r); err != nil {
		return WriteResult{}, fmt.Errorf("%s: http %d: %w", path, code, err)
	}
	return WriteResult{OK: r.OK, Message: r.Message}, nil
}

func (c *Client) SetPower(ctx context.Context, on bool) (WriteResult, error) {
	v := "0"
	if on {
		v = "1"
	}
	return c.write(ctx, "/api/power", url.Values{"on": {v}})
}

// SetSwitch turns quiet or heater on or off (POST /api/quiet|heater?on=1|0);
// any other name is refused without a request.
func (c *Client) SetSwitch(ctx context.Context, name string, on bool) (WriteResult, error) {
	if !IsSwitch(name) {
		return WriteResult{}, fmt.Errorf("%w: switch %q: want one of %s", ErrInvalidCommand, name, strings.Join(Switches, " "))
	}
	v := "0"
	if on {
		v = "1"
	}
	return c.write(ctx, "/api/"+name, url.Values{"on": {v}})
}

// ResetError clears the heat pump error (POST /api/reset_error, register 129 = 2).
func (c *Client) ResetError(ctx context.Context) (WriteResult, error) {
	return c.write(ctx, "/api/reset_error", nil)
}

// SetMode writes one of the seven ESP mode names; any other value (such as the
// "unknown" the ESP itself reports) is refused without a request.
func (c *Client) SetMode(ctx context.Context, mode string) (WriteResult, error) {
	if !KnownMode(mode) {
		return WriteResult{}, fmt.Errorf("%w: mode %q: want one of %s", ErrInvalidCommand, mode, strings.Join(Modes, " "))
	}
	return c.write(ctx, "/api/mode", url.Values{"m": {mode}})
}

func (c *Client) SetSetting(ctx context.Context, key string, v int) (WriteResult, error) {
	return c.write(ctx, "/api/set", url.Values{"k": {key}, "v": {strconv.Itoa(v)}})
}

type settingJSON struct {
	Reg   int  `json:"reg"`
	Min   int  `json:"min"`
	Max   int  `json:"max"`
	Value *int `json:"value"`
}

// Settings reads GET /api/settings (never refresh=1), sorted by key.
func (c *Client) Settings(ctx context.Context) ([]Setting, error) {
	code, b, err := c.do(ctx, http.MethodGet, "/api/settings", nil)
	if err != nil {
		return nil, err
	}
	if code != http.StatusOK {
		return nil, fmt.Errorf("settings: http %d", code)
	}
	var j struct {
		Settings map[string]settingJSON `json:"settings"`
	}
	if err := json.Unmarshal(b, &j); err != nil {
		return nil, fmt.Errorf("settings: %w", err)
	}
	out := make([]Setting, 0, len(j.Settings))
	for k, s := range j.Settings {
		out = append(out, Setting{Key: k, Reg: s.Reg, Min: s.Min, Max: s.Max, Value: s.Value})
	}
	sort.Slice(out, func(i, k int) bool { return out[i].Key < out[k].Key })
	return out, nil
}

// readings fills the dashboard values from the registers the ESP reports.
func (st *State) readings(regs map[string]stateReg) {
	temp := func(k string) *int {
		if r, ok := regs[k]; ok {
			v := int(int8(r.Raw))
			return &v
		}
		return nil
	}
	watts := func(lo, hi string) *int {
		l, okL := regs[lo]
		h, okH := regs[hi]
		if !okL || !okH {
			return nil
		}
		v := h.Raw*256 + l.Raw
		return &v
	}
	st.OutdoorTemp, st.FlowTemp, st.ReturnTemp = temp("18"), temp("19"), temp("21")
	if r, ok := regs["23"]; ok {
		v := r.Raw
		st.CompressorHz = &v
	}
	if r, ok := regs["17"]; ok {
		v := r.Raw == 64
		st.Defrost = &v
	}
	st.HeatPowerW, st.CoolPowerW, st.TankPowerW = watts("29", "30"), watts("31", "32"), watts("33", "34")
}
