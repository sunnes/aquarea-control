package device

import "testing"

func TestSupersedeKey(t *testing.T) {
	cases := []struct {
		c    Command
		want string
	}{
		{Command{Kind: KindSetting, Key: "tank_set"}, "setting:tank_set"},
		{Command{Kind: KindSetting, Key: "heat_curve"}, "setting:heat_curve"},
		{Command{Kind: KindPower, Value: "1"}, "power"},
		{Command{Kind: KindPower, Value: "0", Class: ClassConfig}, "power"},
		{Command{Kind: KindMode, Value: "tank"}, "mode"},
	}
	seen := map[string]string{}
	for _, tc := range cases {
		got := tc.c.SupersedeKey()
		if got != tc.want {
			t.Errorf("%+v: got %q want %q", tc.c, got, tc.want)
		}
		seen[got] = tc.want
	}
	if len(seen) != 4 {
		t.Fatalf("distinct keys = %d, want 4", len(seen))
	}
}
