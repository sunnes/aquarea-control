package device

import (
	"context"
	"time"
)

// State is the heat pump state as seen by the proxy ESP. Callers must check
// Valid before using Power, Mode or TankTemp.
type State struct {
	At       time.Time
	Power    bool
	Mode     string
	TankTemp float64
	// TankSet is not part of /api/state; the poller fills it from the tank_set setting.
	TankSet *int
	// Valid is false when register 22 is missing, a tank sensor reports error H72,
	// or power or mode is absent or empty.
	Valid bool
	// TankAgeSeconds is age_s of register 22, -1 when unknown.
	TankAgeSeconds int
	// ErrorCode (register 20, current error) and LastErrorCode (register 24,
	// last error) are the heat pump's error codes: 0 none, 38 H72, 156 H76.
	// Nil when the ESP does not report the register.
	ErrorCode, LastErrorCode *int
	// Readings for the dashboard, nil when the ESP does not report them:
	// outdoor (18), flow (19) and return (21) temperature in °C, compressor
	// frequency in Hz (23), defrost (17 == 64) and the electric power drawn
	// per circuit in watts (29/30 heating, 31/32 cooling, 33/34 tank; nil
	// unless both bytes are known).
	OutdoorTemp, FlowTemp, ReturnTemp, CompressorHz *int
	Defrost                                         *bool
	HeatPowerW, CoolPowerW, TankPowerW              *int
	// Quiet (outdoor fan slower, manual 12.14; status flags bit 64) and Heater
	// (heater switch: the backup heater is allowed, manual 12.9.1; from the last
	// command, register 144 bit 128). Nil when the firmware does not report them.
	Quiet, Heater *bool
}

type Setting struct {
	Key           string
	Reg, Min, Max int
	Value         *int
}

// WriteResult is the ESP-level outcome of a write. Message: ok|mismatch|timeout|no_slot|...
type WriteResult struct {
	OK      bool
	Message string
}

type Device interface {
	State(ctx context.Context) (State, error)
	SetPower(ctx context.Context, on bool) (WriteResult, error)
	SetMode(ctx context.Context, mode string) (WriteResult, error)
	Settings(ctx context.Context) ([]Setting, error)
	SetSetting(ctx context.Context, key string, v int) (WriteResult, error)
	// ResetError clears the heat pump error, as the panel does.
	ResetError(ctx context.Context) (WriteResult, error)
	// SetSwitch turns one of Switches (quiet, heater) on or off; power and mode are kept.
	SetSwitch(ctx context.Context, name string, on bool) (WriteResult, error)
}
