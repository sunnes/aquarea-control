package device

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestStateParsesQuietAndHeater(t *testing.T) {
	c, _ := serve(t, func(w http.ResponseWriter, q *http.Request) {
		w.Write([]byte(`{"power":"on","mode":"heat","quiet":true,"heater":false,"registers":{"22":{"raw":45}}}`))
	})
	st, err := c.State(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.Quiet == nil || !*st.Quiet || st.Heater == nil || *st.Heater {
		t.Fatalf("quiet %v heater %v, want true false", st.Quiet, st.Heater)
	}
	c2, _ := serve(t, func(w http.ResponseWriter, q *http.Request) {
		w.Write([]byte(`{"power":"on","mode":"heat","registers":{"22":{"raw":45}}}`))
	})
	st, _ = c2.State(context.Background())
	if st.Quiet != nil || st.Heater != nil {
		t.Fatalf("old firmware: quiet %v heater %v, want unknown (nil)", st.Quiet, st.Heater)
	}
}

func TestSetSwitchPostsToItsEndpoint(t *testing.T) {
	c, r := serve(t, func(w http.ResponseWriter, q *http.Request) { w.Write([]byte(`{"ok":true,"message":"ok"}`)) })
	c.SetSwitch(context.Background(), KindQuiet, true)
	c.SetSwitch(context.Background(), KindHeater, false)
	if _, err := c.SetSwitch(context.Background(), "power", true); !errors.Is(err, ErrInvalidCommand) {
		t.Fatalf("unknown switch: %v, want ErrInvalidCommand", err)
	}
	got := []string{}
	for _, q := range r.reqs {
		got = append(got, q.Method+" "+q.URL.Path+"?"+q.URL.RawQuery)
	}
	if strings.Join(got, ",") != "POST /api/quiet?on=1,POST /api/heater?on=0" {
		t.Fatal(got)
	}
}

func TestSwitchCommandsValidateAndSupersedePerSwitch(t *testing.T) {
	for _, k := range []string{KindQuiet, KindHeater} {
		if err := validCommand(Command{Class: ClassManual, Kind: k, Value: "1"}); err != nil {
			t.Errorf("%s 1: %v", k, err)
		}
		if err := validCommand(Command{Class: ClassManual, Kind: k, Value: "on"}); !errors.Is(err, ErrInvalidCommand) {
			t.Errorf("%s on: %v, want ErrInvalidCommand", k, err)
		}
	}
	q, h := Command{Kind: KindQuiet}.SupersedeKey(), Command{Kind: KindHeater}.SupersedeKey()
	if q == h || q == (Command{Kind: KindPower}).SupersedeKey() {
		t.Fatalf("supersede keys quiet %q heater %q must differ from each other and power", q, h)
	}
}

func TestQueueSendsSwitchCommands(t *testing.T) {
	h := newHarness(t, nil)
	h.start()
	id, err := h.q.Submit(context.Background(), manual(KindQuiet, "1"))
	if err != nil {
		t.Fatal(err)
	}
	waitStatus(t, h, id, StatusApplied)
	id, _ = h.q.Submit(context.Background(), manual(KindHeater, "0"))
	waitStatus(t, h, id, StatusApplied)
	if c := h.dev.CallsNamed("quiet"); len(c) != 1 || c[0].Arg != "1" {
		t.Fatalf("quiet calls %+v", c)
	}
	if c := h.dev.CallsNamed("heater"); len(c) != 1 || c[0].Arg != "0" {
		t.Fatalf("heater calls %+v", c)
	}
}

func TestQuietAndHeaterChangesLoggedAsEvents(t *testing.T) {
	c := &pclock{t: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	no, yes := false, true
	st := goodState(c.Now())
	st.Quiet, st.Heater = &no, &no
	f := &fakeReader{st: st}
	s := &memSaver{}
	p := newTestPoller(f, s, c)
	p.poll(context.Background())
	st.Quiet, st.Heater = &yes, &yes
	f.set(st, nil)
	p.poll(context.Background())
	st.Quiet, st.Heater = nil, nil // not reported: no event
	f.set(st, nil)
	p.poll(context.Background())
	ev := s.kinds("state_change")
	if len(ev) != 2 || ev[0].Msg != "quiet off->on" || ev[1].Msg != "heater off->on" || ev[1].Data["field"] != "heater" {
		t.Fatalf("%+v", ev)
	}
}
