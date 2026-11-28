package store

import (
	"encoding/json"
	"testing"
)

func TestParseStartStopAndTrigger(t *testing.T) {
	st := StoredTask{ID: 1, Name: "x", Enabled: true, Position: 2,
		When: json.RawMessage(`{"kind":"tank_temp","op":"below","value":32}`),
		Do:   json.RawMessage(`[{"kind":"mode","mode":"heat"},{"kind":"power","on":true}]`),
		Stop: json.RawMessage(`{"kind":"when_ends"}`), RunMinutes: 60,
		StopDo: json.RawMessage(`[{"kind":"power","on":false}]`)}
	tk, err := st.Parse()
	if err != nil {
		t.Fatal(err)
	}
	if !tk.StopWhenEnds || tk.Stop == nil || tk.RunTime.Minutes() != 60 || len(tk.StopDo) != 1 || tk.Position != 2 || tk.Trigger() {
		t.Fatalf("start/stop = %+v", tk)
	}
	st.Stop, st.RunMinutes, st.StopDo = nil, 0, json.RawMessage(`[]`)
	if tk, err = st.Parse(); err != nil || !tk.Trigger() || tk.StopWhenEnds {
		t.Fatalf("trigger = %+v, %v", tk, err)
	}
	// Reset error is allowed in any task now.
	st.Do = json.RawMessage(`[{"kind":"reset_error"}]`)
	st.Stop = json.RawMessage(`{"kind":"when_ends"}`)
	if _, err := st.Parse(); err != nil {
		t.Fatalf("reset error in start/stop: %v", err)
	}
}
