package automation

import (
	"encoding/json"
	"strings"
	"testing"

	"aquarea-control/internal/device"
)

// No hidden default: an error condition says which register it checks.
func TestErrorConditionSaysLastOrCurrent(t *testing.T) {
	last := func(cur, l int) Snapshot {
		return Snapshot{Now: noon, Loc: tallinn, ErrorCode: &cur, LastErrorCode: &l}
	}
	if _, err := ParseTree(json.RawMessage(`{"kind":"error","code":"H76"}`)); err == nil || !strings.Contains(err.Error(), "last or current") {
		t.Fatalf("no which: %v, want an error asking for last or current", err)
	}
	e := mustTree(t, `{"kind":"error","code":"H76","which":"last"}`)
	if e.Eval(last(0, 156)) != True || e.Eval(last(156, 0)) != False {
		t.Fatal("which last: the last error (register 24) decides")
	}
	if e.Eval(Snapshot{Now: noon}) != Unknown {
		t.Fatal("last error unknown: want unknown")
	}
	if _, err := ParseTree(json.RawMessage(`{"kind":"error","code":"H76","which":"previous"}`)); err == nil {
		t.Fatal("which must be last or current")
	}
}

func TestErrorCondition(t *testing.T) {
	e := mustTree(t, `{"kind":"error","code":"H76","which":"current"}`)
	code := func(v int) Snapshot { return Snapshot{Now: noon, Loc: tallinn, ErrorCode: &v} }
	if e.Eval(code(156)) != True || e.Eval(code(38)) != False || e.Eval(code(0)) != False {
		t.Fatal("H76 matches the current error 156 only")
	}
	if e.Eval(Snapshot{Now: noon}) != Unknown {
		t.Fatal("no current error known (ESP unreachable): want unknown")
	}
	for _, bad := range []string{`{"kind":"error","code":"H62","which":"current"}`, `{"kind":"error","code":"X99","which":"current"}`, `{"kind":"error"}`} {
		if _, err := ParseTree(json.RawMessage(bad)); err == nil {
			t.Errorf("%s: want an error (unknown code, or its number on the bus is not known)", bad)
		}
	}
	if _, err := ParseTree(json.RawMessage(`{"kind":"error","code":"H62","which":"current"}`)); err == nil || !strings.Contains(err.Error(), "H62") {
		t.Fatalf("H62: %v, want an error naming it", err)
	}
}

func TestResetErrorAction(t *testing.T) {
	as, err := ParseActions(json.RawMessage(`[{"kind":"reset_error"}]`))
	if err != nil {
		t.Fatal(err)
	}
	c := as[0].Command("task:4", true)
	if c.Class != device.ClassManual || c.Kind != device.KindResetError || c.Value != "" || c.Key != "" || c.Source != "task:4" {
		t.Fatalf("command %+v", c)
	}
	if !HasResetError(as) {
		t.Fatal("HasResetError")
	}
	if _, err := ParseActions(json.RawMessage(`[{"kind":"reset_error"},{"kind":"reset_error"}]`)); err == nil {
		t.Fatal("reset_error twice: want an error")
	}
}
