package device

import (
	"context"
	"errors"
	"time"
)

// Class is the priority and lifetime class of a queued ESP call.
type Class int

const (
	ClassRead   Class = iota // state/settings reads: one attempt, never persisted
	ClassEngine              // rule 1 writes: in memory, dropped after their TTL
	ClassManual              // manual power/mode from the UI: persisted, failed after TTL
	ClassConfig              // settings changes: persisted, expired after TTL, newest per key wins
)

func (c Class) String() string {
	switch c {
	case ClassRead:
		return "read"
	case ClassEngine:
		return "engine"
	case ClassManual:
		return "manual"
	case ClassConfig:
		return "config"
	}
	return "unknown"
}

// Status is the lifecycle state of a command.
type Status string

const (
	StatusPending    Status = "pending"
	StatusApplied    Status = "applied"
	StatusFailed     Status = "failed"
	StatusExpired    Status = "expired"
	StatusSuperseded Status = "superseded"
)

// Command kinds.
const (
	KindPower      = "power"       // Value "1" or "0"
	KindMode       = "mode"        // Value is the ESP mode name
	KindSetting    = "setting"     // Key is the setting key, Value its decimal value
	KindResetError = "reset_error" // no Key, no Value
	KindQuiet      = "quiet"       // Value "1" or "0": quiet mode (outdoor fan slower)
	KindHeater     = "heater"      // Value "1" or "0": heater switch (backup heater allowed)
)

// Switches are the on/off switches the ESP accepts besides power (POST /api/<name>?on=1|0).
var Switches = []string{KindQuiet, KindHeater}

// IsSwitch reports whether kind is one of Switches.
func IsSwitch(kind string) bool { return kind == KindQuiet || kind == KindHeater }

// ErrInvalidCommand marks a command refused before it is sent.
var ErrInvalidCommand = errors.New("invalid command")

// Modes are the seven mode names the ESP accepts (firmware control.cpp MODES).
// The ESP reports other values, such as "unknown" before it has seen register
// 144, but never accepts them in a write.
var Modes = []string{"heat", "cool", "auto", "tank", "heat+tank", "cool+tank", "auto+tank"}

// KnownMode reports whether m is one of the seven ESP mode names.
func KnownMode(m string) bool {
	for _, k := range Modes {
		if m == k {
			return true
		}
	}
	return false
}

// Command is a write to the heat pump with its lifetime.
type Command struct {
	ID                   int64
	Class                Class
	Kind                 string
	Key, Value           string
	CreatedAt, ExpiresAt time.Time
	Status               Status
	Result               string
	// Source names who asked for it: "" for the owner in the UI,
	// "task:<id>" for a scheduled task.
	Source string
}

// CommandStore persists Manual and Config commands so they survive restarts.
type CommandStore interface {
	// EnqueueCommand stores c as pending and returns its id. In the same
	// transaction it marks every older pending command with the same
	// SupersedeKey (any class) as superseded.
	EnqueueCommand(ctx context.Context, c Command) (int64, error)
	// PendingCommands returns all commands still pending, oldest first.
	PendingCommands(ctx context.Context) ([]Command, error)
	// CompleteCommand sets the final status. It must be a no-op for a command
	// that is no longer pending (e.g. superseded while it was being sent).
	CompleteCommand(ctx context.Context, id int64, s Status, result string) error
}

// Timeouts are the per-class command lifetimes (editable in the UI).
type Timeouts struct{ Engine, Manual, Config time.Duration }

// DefaultTimeouts: engine 5 min, manual 5 min, config 7 days.
func DefaultTimeouts() Timeouts {
	return Timeouts{Engine: 5 * time.Minute, Manual: 5 * time.Minute, Config: 7 * 24 * time.Hour}
}

// Map returns the lifetimes keyed by class, as QueueOptions.TTL expects.
func (t Timeouts) Map() map[Class]time.Duration {
	return map[Class]time.Duration{ClassEngine: t.Engine, ClassManual: t.Manual, ClassConfig: t.Config}
}

// SupersedeKey identifies the parameter a command writes: a newer command with
// the same key makes older pending ones obsolete.
func (c Command) SupersedeKey() string {
	switch c.Kind {
	case KindSetting:
		return "setting:" + c.Key
	case KindPower, KindQuiet, KindHeater:
		return c.Kind
	case KindMode:
		return "mode"
	case KindResetError:
		return "reset_error"
	}
	return c.Kind + ":" + c.Key
}
