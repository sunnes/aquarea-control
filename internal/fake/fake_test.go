package fake

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strings"
	"testing"

	"aquarea-control/internal/device"
)

func start(t *testing.T, cfg Config) (*Sim, *httptest.Server, *device.Client) {
	t.Helper()
	s := New(cfg)
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(func() { srv.Close(); s.Close() })
	return s, srv, device.NewClient(srv.URL, "aquarea", "x", nil)
}

func keys(m map[string]json.RawMessage) []string {
	var k []string
	for x := range m {
		k = append(k, x)
	}
	sort.Strings(k)
	return k
}

func TestFakeServesFixtureShape(t *testing.T) {
	_, srv, c := start(t, Config{Tank: 45, Power: true, Mode: "heat+tank", TankSet: 50})
	st, err := c.State(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !st.Power || st.Mode != "heat+tank" || st.TankTemp != 45 || !st.Valid {
		t.Fatalf("%+v", st)
	}
	req, _ := http.NewRequest("GET", srv.URL+"/api/state", nil)
	req.SetBasicAuth("aquarea", "x")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var got, want map[string]json.RawMessage
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile("../device/testdata/state.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &want); err != nil {
		t.Fatal(err)
	}
	if strings.Join(keys(got), ",") != strings.Join(keys(want), ",") {
		t.Fatalf("keys %v != %v", keys(got), keys(want))
	}
}

func TestTankRisesInTankMode(t *testing.T) {
	s, _, c := start(t, Config{Tank: 40, Power: true, Mode: "heat+tank", TankSet: 50})
	s.Step()
	s.Step()
	st, _ := c.State(context.Background())
	if st.TankTemp != 41 {
		t.Fatalf("rise: %v", st.TankTemp)
	}
	s2, _, c2 := start(t, Config{Tank: 40, Power: true, Mode: "heat", TankSet: 50})
	s2.Step()
	st, _ = c2.State(context.Background())
	if st.TankTemp >= 40 {
		t.Fatalf("fall: %v", st.TankTemp)
	}
	s3, _, _ := start(t, Config{Tank: 5, Power: false, Mode: "tank"})
	s3.Step()
	if s3.TankTemp() != 5 {
		t.Fatalf("floor: %v", s3.TankTemp())
	}
}

func TestInjectedTimeoutReturnsConfiguredFailureOnce(t *testing.T) {
	s, _, c := start(t, Config{Tank: 40, Power: false, Mode: "heat"})
	s.Inject(Fault{Kind: "timeout", Count: 1})
	res, err := c.SetPower(context.Background(), true)
	if err != nil || res.OK || res.Message != "timeout" {
		t.Fatalf("%+v %v", res, err)
	}
	if st, _ := c.State(context.Background()); st.Power {
		t.Fatal("state changed by failed write")
	}
	res, err = c.SetPower(context.Background(), true)
	if err != nil || !res.OK {
		t.Fatalf("%+v %v", res, err)
	}
	if st, _ := c.State(context.Background()); !st.Power {
		t.Fatal("power not on")
	}
}

func TestUnreachableFailsTransport(t *testing.T) {
	s, _, c := start(t, Config{Tank: 40})
	s.Inject(Fault{Kind: "unreachable", Count: 1})
	if _, err := c.State(context.Background()); err == nil {
		t.Fatal("want transport error")
	}
	if _, err := c.State(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestSettingsExcludeRegister138(t *testing.T) {
	_, srv, c := start(t, Config{Tank: 40, TankSet: 50})
	ss, err := c.Settings(context.Background())
	if err != nil || len(ss) != 8 {
		t.Fatalf("%v %v", ss, err)
	}
	for _, s := range ss {
		if s.Reg == 138 || s.Key == "heat_shift" {
			t.Fatalf("138 listed: %+v", s)
		}
		if s.Key == "tank_set" && (s.Value == nil || *s.Value != 50 || s.Min != 40 || s.Max != 75) {
			t.Fatalf("%+v", s)
		}
	}
	req, _ := http.NewRequest("POST", srv.URL+"/api/set?k=heat_shift&v=1", nil)
	req.SetBasicAuth("aquarea", "x")
	resp, _ := http.DefaultClient.Do(req)
	if resp.StatusCode != 400 {
		t.Fatalf("status %d", resp.StatusCode)
	}
}

func TestAuthAndMethods(t *testing.T) {
	_, srv, c := start(t, Config{Tank: 40})
	resp, _ := http.Get(srv.URL + "/api/state")
	if resp.StatusCode != 401 || resp.Header.Get("WWW-Authenticate") == "" {
		t.Fatalf("%d", resp.StatusCode)
	}
	req, _ := http.NewRequest("GET", srv.URL+"/api/power?on=1", nil)
	req.SetBasicAuth("aquarea", "x")
	resp, _ = http.DefaultClient.Do(req)
	if resp.StatusCode != 405 {
		t.Fatalf("%d", resp.StatusCode)
	}
	if res, _ := c.SetMode(context.Background(), "bogus"); res.OK {
		t.Fatal("bogus mode accepted")
	}
	if res, _ := c.SetSetting(context.Background(), "tank_set", 99); res.OK {
		t.Fatal("out of range accepted")
	}
	if res, _ := c.SetSetting(context.Background(), "tank_set", 55); !res.OK {
		t.Fatalf("%+v", res)
	}
}

func TestFakeControlEndpoints(t *testing.T) {
	s, srv, c := start(t, Config{Tank: 40, Power: true, Mode: "heat"})
	post := func(p string) int {
		r, err := http.Post(srv.URL+p, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		return r.StatusCode
	}
	if post("/fake/tank?t=30") != 200 || s.TankTemp() != 30 {
		t.Fatal("tank")
	}
	if post("/fake/fault?kind=no_slot&count=1") != 200 {
		t.Fatal("fault")
	}
	if res, _ := c.SetMode(context.Background(), "tank"); res.OK || res.Message != "no_slot" {
		t.Fatalf("%+v", res)
	}
	if post("/fake/fault?kind=nope&count=1") != 400 {
		t.Fatal("bad kind")
	}
}

func TestFakeErrorInjectAndReset(t *testing.T) {
	_, srv, c := start(t, Config{Tank: 45, Power: true, Mode: "heat", TankSet: 50})
	ctx := context.Background()
	postURL := func(path string, auth bool) *http.Response {
		req, _ := http.NewRequest("POST", srv.URL+path, nil)
		if auth {
			req.SetBasicAuth("aquarea", "x")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp
	}
	codes := func() (int, int) {
		st, err := c.State(ctx)
		if err != nil || st.ErrorCode == nil || st.LastErrorCode == nil {
			t.Fatalf("state %+v, %v", st, err)
		}
		return *st.ErrorCode, *st.LastErrorCode
	}
	if cur, last := codes(); cur != 0 || last != 0 {
		t.Fatalf("initial errors %d/%d, want 0/0", cur, last)
	}
	if r := postURL("/fake/error?code=38", false); r.StatusCode != 200 {
		t.Fatalf("inject: %d", r.StatusCode)
	}
	if cur, last := codes(); cur != 38 || last != 38 {
		t.Fatalf("after inject %d/%d, want 38/38", cur, last)
	}
	wr, err := c.ResetError(ctx)
	if err != nil || !wr.OK {
		t.Fatalf("reset: %+v %v", wr, err)
	}
	// As on the real heat pump (seen 2026-11-28): a reset clears the last error too.
	if cur, last := codes(); cur != 0 || last != 0 {
		t.Fatalf("after reset %d/%d, want 0/0", cur, last)
	}
	for _, q := range []string{"code=x", "code=300", "code=-1", ""} {
		if r := postURL("/fake/error?"+q, false); r.StatusCode != 400 {
			t.Errorf("%q: %d, want 400", q, r.StatusCode)
		}
	}
	req, _ := http.NewRequest("GET", srv.URL+"/api/reset_error", nil)
	req.SetBasicAuth("aquarea", "x")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 405 {
		t.Fatalf("GET reset_error: %d, want 405", resp.StatusCode)
	}
}

func TestFakeServesReadings(t *testing.T) {
	s, srv, c := start(t, Config{Tank: 45, Power: true, Mode: "heat+tank", TankSet: 50})
	ctx := context.Background()
	st, err := c.State(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st.CompressorHz == nil || *st.CompressorHz <= 0 || st.HeatPowerW == nil || *st.HeatPowerW <= 0 ||
		st.TankPowerW == nil || *st.TankPowerW <= 0 || st.CoolPowerW == nil || *st.CoolPowerW != 0 {
		t.Fatalf("on heat+tank: hz %v heat %v tank %v cool %v", deref(st.CompressorHz), deref(st.HeatPowerW), deref(st.TankPowerW), deref(st.CoolPowerW))
	}
	if st.FlowTemp == nil || st.ReturnTemp == nil || st.OutdoorTemp == nil || *st.FlowTemp <= *st.ReturnTemp {
		t.Fatalf("temps: flow %v return %v outdoor %v", deref(st.FlowTemp), deref(st.ReturnTemp), deref(st.OutdoorTemp))
	}
	if st.Defrost == nil || *st.Defrost {
		t.Fatalf("defrost = %v, want false", st.Defrost)
	}
	req, _ := http.NewRequest("POST", srv.URL+"/fake/defrost?on=1", nil)
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != 200 {
		t.Fatalf("defrost on: %v %v", resp, err)
	}
	if st, _ = c.State(ctx); st.Defrost == nil || !*st.Defrost {
		t.Fatalf("defrost after inject = %v, want true", st.Defrost)
	}
	s.setPower(false)
	st, _ = c.State(ctx)
	if *st.CompressorHz != 0 || *st.HeatPowerW != 0 || *st.TankPowerW != 0 {
		t.Fatalf("off: hz %d heat %d tank %d", *st.CompressorHz, *st.HeatPowerW, *st.TankPowerW)
	}
}

func deref(p *int) any {
	if p == nil {
		return nil
	}
	return *p
}

func TestFakeQuietAndHeaterSwitches(t *testing.T) {
	_, _, c := start(t, Config{Tank: 45, Power: true, Mode: "heat", TankSet: 50})
	ctx := context.Background()
	st, _ := c.State(ctx)
	if st.Quiet == nil || *st.Quiet || st.Heater == nil || *st.Heater {
		t.Fatalf("start: quiet %v heater %v, want off off", st.Quiet, st.Heater)
	}
	for _, k := range []string{device.KindQuiet, device.KindHeater} {
		if r, err := c.SetSwitch(ctx, k, true); err != nil || !r.OK {
			t.Fatalf("%s on: %+v %v", k, r, err)
		}
	}
	st, _ = c.State(ctx)
	if !*st.Quiet || !*st.Heater || !st.Power || st.Mode != "heat" {
		t.Fatalf("after on: %+v quiet %v heater %v", st, *st.Quiet, *st.Heater)
	}
}
