package automation

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"aquarea-control/internal/device"
)

// Action is one thing a task sets on the heat pump.
type Action interface {
	// Param names the parameter it sets: "power", "mode" or "setting:<key>".
	Param() string
	// Value is the parameter's value as the device writes it.
	Value() string
	// Command builds the write; persisted selects the owner-path classes
	// (one-shot tasks) instead of the in-memory Engine class (running tasks).
	Command(source string, persisted bool) device.Command
}

var actions = map[string]func(json.RawMessage) (Action, error){}

// RegisterAction adds an action kind.
func RegisterAction(kind string, parse func(json.RawMessage) (Action, error)) {
	actions[kind] = parse
}

func init() {
	RegisterAction("power", func(raw json.RawMessage) (Action, error) {
		var v struct {
			On *bool `json:"on"`
		}
		if err := json.Unmarshal(raw, &v); err != nil || v.On == nil {
			return nil, errors.New("power: on must be true or false")
		}
		val := "0"
		if *v.On {
			val = "1"
		}
		return paramAction{"power", val}, nil
	})
	RegisterAction("mode", func(raw json.RawMessage) (Action, error) {
		var v struct {
			Mode string `json:"mode"`
		}
		if err := json.Unmarshal(raw, &v); err != nil || !device.KnownMode(v.Mode) {
			return nil, fmt.Errorf("mode %q: want one of %s", v.Mode, strings.Join(device.Modes, ", "))
		}
		return paramAction{"mode", v.Mode}, nil
	})
	RegisterAction("setting", func(raw json.RawMessage) (Action, error) {
		var v struct {
			Key   string `json:"key"`
			Value *int   `json:"value"`
		}
		if err := json.Unmarshal(raw, &v); err != nil || strings.TrimSpace(v.Key) == "" || v.Value == nil {
			return nil, errors.New("setting: key and an integer value are required")
		}
		return paramAction{"setting:" + v.Key, strconv.Itoa(*v.Value)}, nil
	})
}

// ParseActions parses a non-empty list of actions, one per parameter.
func ParseActions(raw json.RawMessage) ([]Action, error) {
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, errors.New("actions must be a list")
	}
	if len(items) == 0 {
		return nil, errors.New("choose at least one thing to change")
	}
	seen := map[string]bool{}
	var out []Action
	for _, it := range items {
		var k struct {
			Kind string `json:"kind"`
		}
		if err := json.Unmarshal(it, &k); err != nil {
			return nil, err
		}
		parse, ok := actions[k.Kind]
		if !ok {
			return nil, fmt.Errorf("unknown action %q", k.Kind)
		}
		a, err := parse(it)
		if err != nil {
			return nil, err
		}
		if seen[a.Param()] {
			return nil, fmt.Errorf("%s is set twice", a.Param())
		}
		seen[a.Param()] = true
		out = append(out, a)
	}
	return out, nil
}

// paramAction sets one parameter to one value.
type paramAction struct{ param, value string }

func (p paramAction) Param() string { return p.param }
func (p paramAction) Value() string { return p.value }
func (p paramAction) Command(source string, persisted bool) device.Command {
	return CommandFor(p.param, p.value, source, persisted)
}

// CommandFor builds the write of value to param (also used for put-backs).
func CommandFor(param, value, source string, persisted bool) device.Command {
	c := device.Command{Class: device.ClassEngine, Value: value, Source: source}
	switch {
	case param == "power":
		c.Kind = device.KindPower
		if persisted {
			c.Class = device.ClassManual
		}
	case param == "mode":
		c.Kind = device.KindMode
		if persisted {
			c.Class = device.ClassManual
		}
	case param == resetErrorParam:
		c.Kind, c.Value = device.KindResetError, ""
		if persisted {
			c.Class = device.ClassManual
		}
	default:
		c.Kind, c.Key = device.KindSetting, strings.TrimPrefix(param, "setting:")
		if persisted {
			c.Class = device.ClassConfig
		}
	}
	return c
}

// Ordered returns the actions in send order: power on first, then mode,
// then settings by key, power off last (a half-applied change fails toward
// the intended power state).
func Ordered(as []Action) []Action {
	rank := func(a Action) int {
		switch {
		case a.Param() == "power" && a.Value() == "1":
			return 0
		case a.Param() == "mode":
			return 1
		case a.Param() == "power":
			return 3
		}
		return 2
	}
	out := append([]Action(nil), as...)
	sort.SliceStable(out, func(i, j int) bool {
		ri, rj := rank(out[i]), rank(out[j])
		if ri != rj {
			return ri < rj
		}
		return out[i].Param() < out[j].Param()
	})
	return out
}

func knownMode(m string) bool { return device.KnownMode(m) }
