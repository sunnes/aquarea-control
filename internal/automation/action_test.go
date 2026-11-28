package automation

import (
	"encoding/json"
	"slices"
	"testing"

	"aquarea-control/internal/device"
)

func TestParseActions(t *testing.T) {
	as, err := ParseActions(json.RawMessage(`[{"kind":"setting","key":"tank_set","value":50},{"kind":"power","on":false},{"kind":"mode","mode":"tank"}]`))
	if err != nil {
		t.Fatal(err)
	}
	var params []string
	for _, a := range Ordered(as) {
		params = append(params, a.Param()+"="+a.Value())
	}
	// Power off goes last; settings by key after the mode.
	if want := []string{"mode=tank", "setting:tank_set=50", "power=0"}; !slices.Equal(params, want) {
		t.Fatalf("ordered = %v, want %v", params, want)
	}
	on, _ := ParseActions(json.RawMessage(`[{"kind":"mode","mode":"heat"},{"kind":"power","on":true}]`))
	if got := Ordered(on); got[0].Param() != "power" {
		t.Fatalf("power on first: %v", got[0].Param())
	}
	for name, js := range map[string]string{
		"empty":        `[]`,
		"unknown kind": `[{"kind":"boost"}]`,
		"bad mode":     `[{"kind":"mode","mode":"turbo"}]`,
		"no key":       `[{"kind":"setting","value":1}]`,
		"duplicate":    `[{"kind":"power","on":true},{"kind":"power","on":false}]`,
		"not a list":   `{"kind":"power","on":true}`,
	} {
		if _, err := ParseActions(json.RawMessage(js)); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestActionCommands(t *testing.T) {
	as, _ := ParseActions(json.RawMessage(`[{"kind":"power","on":true},{"kind":"mode","mode":"tank"},{"kind":"setting","key":"tank_set","value":48}]`))
	got := map[string]device.Command{}
	for _, a := range as {
		got[a.Param()] = a.Command("task:4", true)
	}
	if c := got["power"]; c.Class != device.ClassManual || c.Kind != device.KindPower || c.Value != "1" || c.Source != "task:4" {
		t.Fatalf("power = %+v", c)
	}
	if c := got["mode"]; c.Class != device.ClassManual || c.Value != "tank" {
		t.Fatalf("mode = %+v", c)
	}
	if c := got["setting:tank_set"]; c.Class != device.ClassConfig || c.Kind != device.KindSetting || c.Key != "tank_set" || c.Value != "48" {
		t.Fatalf("setting = %+v", c)
	}
	if c := as[0].Command("task:4", false); c.Class != device.ClassEngine {
		t.Fatalf("running write class = %v", c.Class)
	}
	// A put-back value for a parameter builds the same command shape.
	if c := CommandFor("setting:tank_set", "50", "task:4", false); c.Kind != device.KindSetting || c.Key != "tank_set" || c.Value != "50" || c.Class != device.ClassEngine {
		t.Fatalf("CommandFor = %+v", c)
	}
}
