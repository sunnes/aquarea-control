package device

import (
	"context"
	"testing"
	"time"
)

func TestErrorTableFromTheServiceManual(t *testing.T) {
	if len(ErrorCodes) != 35 {
		t.Fatalf("%d codes, want the manual's 35 (H12…H99, F12…F95; H00 means no error)", len(ErrorCodes))
	}
	if e, ok := ErrorByCode("H76"); !ok || e.Raw != 156 || e.Text != "Indoor - control panel communication abnormality" ||
		e.Check != "Indoor - control panel (defective or disconnected)" {
		t.Fatalf("H76 = %+v %v", e, ok)
	}
	if e, ok := ErrorByRaw(38); !ok || e.Code != "H72" {
		t.Fatalf("raw 38 = %+v %v, want H72", e, ok)
	}
	if e, ok := ErrorByCode("H62"); !ok || e.Raw != 0 || e.Text != "Water flow switch abnormality" {
		t.Fatalf("H62 = %+v %v (number on the bus not known yet: Raw 0)", e, ok)
	}
	if got := DescribeError(156); got != "H76 Indoor - control panel communication abnormality" {
		t.Fatalf("describe 156 = %q", got)
	}
	for _, e := range ErrorCodes {
		if e.Text == "" || e.Check == "" {
			t.Errorf("%s lacks its manual text or check location", e.Code)
		}
	}
	if got := DescribeError(77); got != "code 77" {
		t.Fatalf("describe 77 = %q", got)
	}
}

func TestErrorAppearedAndClearedLogged(t *testing.T) {
	c := &pclock{t: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	code := func(v int) *int { return &v }
	st := goodState(c.Now())
	st.ErrorCode = code(0)
	f := &fakeReader{st: st}
	s := &memSaver{}
	p := newTestPoller(f, s, c)
	p.poll(context.Background())
	st.ErrorCode = code(156)
	st.Valid = true
	f.set(st, nil)
	c.Add(time.Minute)
	p.poll(context.Background())
	p.poll(context.Background()) // still there: no new event
	st.ErrorCode = code(38)
	st.Valid = false // H72 makes the reading invalid; errors are still followed
	f.set(st, nil)
	c.Add(3 * time.Minute)
	p.poll(context.Background())
	st.ErrorCode = code(0)
	f.set(st, nil)
	c.Add(2 * time.Minute)
	p.poll(context.Background())
	var got []string
	for _, e := range s.events {
		if e.Kind == "error_appeared" || e.Kind == "error_cleared" {
			got = append(got, e.Kind+": "+e.Msg)
		}
	}
	want := []string{
		"error_appeared: H76 Indoor - control panel communication abnormality",
		"error_cleared: H76 Indoor - control panel communication abnormality (after 3 min)",
		"error_appeared: H72 Tank sensor abnormal",
		"error_cleared: H72 Tank sensor abnormal (after 2 min)",
	}
	if len(got) != len(want) {
		t.Fatalf("events %q", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("event %d = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestErrorPresentAtStartLoggedOnce(t *testing.T) {
	c := &pclock{t: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	v := 156
	st := goodState(c.Now())
	st.ErrorCode = &v
	s := &memSaver{}
	p := newTestPoller(&fakeReader{st: st}, s, c)
	p.poll(context.Background())
	p.poll(context.Background())
	if ev := s.kinds("error_appeared"); len(ev) != 1 || ev[0].Data["at_start"] != true {
		t.Fatalf("%+v", ev)
	}
}
