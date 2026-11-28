package device

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
)

type rec struct {
	mu   sync.Mutex
	reqs []*http.Request
}

func (r *rec) add(q *http.Request) { r.mu.Lock(); r.reqs = append(r.reqs, q); r.mu.Unlock() }

func serve(t *testing.T, h http.HandlerFunc) (*Client, *rec) {
	t.Helper()
	r := &rec{}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) { r.add(q); h(w, q) }))
	t.Cleanup(s.Close)
	return NewClient(s.URL, "aquarea", "pw", nil), r
}

func fixture(t *testing.T) []byte {
	b, err := os.ReadFile("testdata/state.json")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestStateParsesFixture(t *testing.T) {
	c, _ := serve(t, func(w http.ResponseWriter, q *http.Request) { w.Write(fixture(t)) })
	st, err := c.State(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !st.Power || st.Mode != "heat" || st.TankTemp != 48 || !st.Valid || st.TankAgeSeconds != 7 || st.TankSet != nil {
		t.Fatalf("%+v", st)
	}
	if st.At.IsZero() {
		t.Fatal("At unset")
	}
}

func TestStateSignedTankTemp(t *testing.T) {
	c, _ := serve(t, func(w http.ResponseWriter, q *http.Request) {
		w.Write([]byte(`{"power":"off","mode":"tank","registers":{"22":{"raw":251,"text":"-5 C","age_s":1}}}`))
	})
	st, _ := c.State(context.Background())
	if st.TankTemp != -5 || st.Power || !st.Valid {
		t.Fatalf("%+v", st)
	}
}

func TestStateMarksInvalidWhenRegister22Missing(t *testing.T) {
	c, _ := serve(t, func(w http.ResponseWriter, q *http.Request) {
		w.Write([]byte(`{"power":"on","mode":"heat","registers":{"20":{"raw":0,"age_s":1}}}`))
	})
	st, err := c.State(context.Background())
	if err != nil || st.Valid || st.TankAgeSeconds != -1 {
		t.Fatalf("%+v %v", st, err)
	}
}

func TestStateInvalidOnlyOnCurrentH72(t *testing.T) {
	cases := []struct {
		regs      string
		valid     bool
		cur, last *int
	}{
		{`,"20":{"raw":38},"24":{"raw":0}`, false, intp(38), intp(0)},
		{`,"20":{"raw":0},"24":{"raw":38}`, true, intp(0), intp(38)},
		{`,"20":{"raw":156},"24":{"raw":156}`, true, intp(156), intp(156)},
		{``, true, nil, nil}, // registers absent: unknown, not "none"
	}
	eq := func(a, b *int) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }
	for _, tc := range cases {
		c, _ := serve(t, func(w http.ResponseWriter, q *http.Request) {
			w.Write([]byte(`{"power":"on","mode":"heat","registers":{"22":{"raw":48,"age_s":1}` + tc.regs + `}}`))
		})
		st, err := c.State(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if st.Valid != tc.valid {
			t.Errorf("%q: valid = %v, want %v", tc.regs, st.Valid, tc.valid)
		}
		if !eq(st.ErrorCode, tc.cur) || !eq(st.LastErrorCode, tc.last) {
			t.Errorf("%q: errors = %v/%v, want %v/%v", tc.regs, st.ErrorCode, st.LastErrorCode, tc.cur, tc.last)
		}
	}
}

func TestResetErrorPostsEndpoint(t *testing.T) {
	c, r := serve(t, func(w http.ResponseWriter, q *http.Request) { w.Write([]byte(`{"ok":true,"message":"ok"}`)) })
	wr, err := c.ResetError(context.Background())
	if err != nil || !wr.OK || wr.Message != "ok" {
		t.Fatalf("result = %+v, %v", wr, err)
	}
	q := r.reqs[0]
	if q.Method != http.MethodPost || q.URL.Path != "/api/reset_error" || q.URL.RawQuery != "" {
		t.Fatalf("request = %s %s?%s", q.Method, q.URL.Path, q.URL.RawQuery)
	}
}

func TestSetModeSendsPostWithQuery(t *testing.T) {
	c, r := serve(t, func(w http.ResponseWriter, q *http.Request) { w.Write([]byte(`{"ok":true,"message":"ok"}`)) })
	res, err := c.SetMode(context.Background(), "heat+tank")
	if err != nil || !res.OK || res.Message != "ok" {
		t.Fatalf("%+v %v", res, err)
	}
	q := r.reqs[0]
	if q.Method != "POST" || q.URL.Path != "/api/mode" || q.URL.RawQuery != "m=heat%2Btank" {
		t.Fatalf("%s %s?%s", q.Method, q.URL.Path, q.URL.RawQuery)
	}
	u, p, ok := q.BasicAuth()
	if !ok || u != "aquarea" || p != "pw" {
		t.Fatal("basic auth")
	}
}

func TestSetPowerAndSetting(t *testing.T) {
	c, r := serve(t, func(w http.ResponseWriter, q *http.Request) { w.Write([]byte(`{"ok":true,"message":"ok"}`)) })
	c.SetPower(context.Background(), true)
	c.SetPower(context.Background(), false)
	c.SetSetting(context.Background(), "tank_set", 45)
	got := []string{}
	for _, q := range r.reqs {
		got = append(got, q.Method+" "+q.URL.Path+"?"+q.URL.RawQuery)
	}
	want := "POST /api/power?on=1,POST /api/power?on=0,POST /api/set?k=tank_set&v=45"
	if strings.Join(got, ",") != want {
		t.Fatal(got)
	}
}

func TestWriteFailureMapsMessage(t *testing.T) {
	c, _ := serve(t, func(w http.ResponseWriter, q *http.Request) {
		w.WriteHeader(502)
		w.Write([]byte(`{"ok":false,"message":"timeout","reg":1,"sent":0,"reply":0}`))
	})
	res, err := c.SetPower(context.Background(), true)
	if err != nil || res.OK || res.Message != "timeout" {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestWriteMalformedJSONIsError(t *testing.T) {
	c, _ := serve(t, func(w http.ResponseWriter, q *http.Request) { w.Write([]byte(`<html>`)) })
	if _, err := c.SetPower(context.Background(), true); err == nil {
		t.Fatal("want error")
	}
}

func TestTransportErrorIsGoError(t *testing.T) {
	c := NewClient("http://127.0.0.1:1", "a", "b", nil)
	if _, err := c.State(context.Background()); err == nil {
		t.Fatal("want error")
	}
}

func TestSettingsNeverSendsRefresh(t *testing.T) {
	c, r := serve(t, func(w http.ResponseWriter, q *http.Request) {
		w.Write([]byte(`{"settings":{"tank_set":{"reg":137,"min":40,"max":55,"value":50,"raw":50,"text":"50 C","age_s":3},"other":{"reg":9,"min":-5,"max":5,"value":null,"text":"?"}}}`))
	})
	ss, err := c.Settings(context.Background())
	if err != nil || len(ss) != 2 {
		t.Fatalf("%v %v", ss, err)
	}
	if ss[0].Key != "other" || ss[0].Value != nil || ss[0].Min != -5 {
		t.Fatalf("%+v", ss[0])
	}
	if ss[1].Key != "tank_set" || ss[1].Reg != 137 || ss[1].Value == nil || *ss[1].Value != 50 {
		t.Fatalf("%+v", ss[1])
	}
	for _, q := range r.reqs {
		if q.URL.Query().Has("refresh") || q.URL.Path != "/api/settings" {
			t.Fatal(q.URL)
		}
	}
}

func TestStateNeverRequestsRegister138(t *testing.T) {
	c, r := serve(t, func(w http.ResponseWriter, q *http.Request) { w.Write(fixture(t)) })
	c.State(context.Background())
	c.Settings(context.Background())
	for _, q := range r.reqs {
		if strings.HasPrefix(q.URL.Path, "/api/read") {
			t.Fatal("read requested")
		}
	}
}

func TestStateInvalidWhenPowerOrModeMissing(t *testing.T) {
	cases := map[string]string{
		"power missing": `{"mode":"heat","registers":{"22":{"raw":48,"age_s":1}}}`,
		"mode missing":  `{"power":"on","registers":{"22":{"raw":48,"age_s":1}}}`,
		"mode empty":    `{"power":"on","mode":"","registers":{"22":{"raw":48,"age_s":1}}}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			c, _ := serve(t, func(w http.ResponseWriter, q *http.Request) { w.Write([]byte(body)) })
			st, err := c.State(context.Background())
			if err != nil || st.Valid {
				t.Fatalf("%+v %v", st, err)
			}
		})
	}
}

func TestWriteNonJSONErrorIncludesHTTPStatus(t *testing.T) {
	c, _ := serve(t, func(w http.ResponseWriter, q *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		w.Write([]byte(`<html>busy</html>`))
	})
	_, err := c.SetMode(context.Background(), "heat")
	if err == nil || !strings.Contains(err.Error(), "503") {
		t.Fatalf("want error naming http 503, got %v", err)
	}
}

func TestStateParsesReadings(t *testing.T) {
	c, _ := serve(t, func(w http.ResponseWriter, q *http.Request) {
		w.Write([]byte(`{"power":"on","mode":"heat","registers":{"22":{"raw":48,"age_s":1},` +
			`"17":{"raw":64},"18":{"raw":252},"19":{"raw":38},"21":{"raw":33},"23":{"raw":42},` +
			`"29":{"raw":212},"30":{"raw":4},"31":{"raw":10},"33":{"raw":0},"34":{"raw":0}}}`))
	})
	st, err := c.State(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]*int{"outdoor": intp(-4), "flow": intp(38), "return": intp(33), "hz": intp(42),
		"heat": intp(1236), "tank": intp(0), "cool": nil}
	got := map[string]*int{"outdoor": st.OutdoorTemp, "flow": st.FlowTemp, "return": st.ReturnTemp, "hz": st.CompressorHz,
		"heat": st.HeatPowerW, "tank": st.TankPowerW, "cool": st.CoolPowerW}
	for k, w := range want {
		g := got[k]
		if (g == nil) != (w == nil) || (g != nil && *g != *w) {
			t.Errorf("%s = %v, want %v", k, deref(g), deref(w))
		}
	}
	if st.Defrost == nil || !*st.Defrost {
		t.Errorf("defrost = %v, want true", st.Defrost)
	}

	c2, _ := serve(t, func(w http.ResponseWriter, q *http.Request) {
		w.Write([]byte(`{"power":"on","mode":"heat","registers":{"22":{"raw":48,"age_s":1},"17":{"raw":0}}}`))
	})
	st2, _ := c2.State(context.Background())
	if st2.OutdoorTemp != nil || st2.FlowTemp != nil || st2.ReturnTemp != nil || st2.CompressorHz != nil ||
		st2.HeatPowerW != nil || st2.CoolPowerW != nil || st2.TankPowerW != nil {
		t.Errorf("absent registers must be nil: %+v", st2)
	}
	if st2.Defrost == nil || *st2.Defrost {
		t.Errorf("defrost raw 0 = %v, want false", st2.Defrost)
	}
}

func deref(p *int) any {
	if p == nil {
		return nil
	}
	return *p
}

func TestStateKeepsReadingsWithoutTankRegister(t *testing.T) {
	c, _ := serve(t, func(w http.ResponseWriter, q *http.Request) {
		w.Write([]byte(`{"power":"on","mode":"heat","registers":{"18":{"raw":5},"20":{"raw":0}}}`))
	})
	st, _ := c.State(context.Background())
	if st.Valid {
		t.Fatal("no tank register: must be invalid")
	}
	if st.OutdoorTemp == nil || *st.OutdoorTemp != 5 || st.ErrorCode == nil {
		t.Fatalf("readings dropped: outdoor %v error %v", deref(st.OutdoorTemp), deref(st.ErrorCode))
	}
}
