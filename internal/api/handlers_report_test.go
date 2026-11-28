package api

import (
	"context"
	"errors"
	"testing"

	"aquarea-control/internal/automation"
)

type fakeReporter struct {
	calls int
	err   error
}

func (f *fakeReporter) TaskReport(context.Context) (automation.Report, error) {
	f.calls++
	if f.err != nil {
		return automation.Report{}, f.err
	}
	return automation.Report{Summary: "1 active, 0 inactive, 0 off", Tasks: []automation.TaskReport{{ID: 1, Name: "Heat", Type: "start_stop"}}}, nil
}

func TestTaskReportEndpoint(t *testing.T) {
	e := newEnv(t, "/aquarea")
	c := e.login(t, "/aquarea")
	if w := e.do("POST", "/aquarea/api/tasks/report", ""); w.Code != 401 {
		t.Fatalf("unauthenticated: %d", w.Code)
	}
	w := e.do("POST", "/aquarea/api/tasks/report", "", withCookie(c))
	var got automation.Report
	decode(t, w, &got)
	if w.Code != 200 || got.Summary != "1 active, 0 inactive, 0 off" || len(got.Tasks) != 1 || e.rep.calls != 1 {
		t.Fatalf("%d %+v calls %d", w.Code, got, e.rep.calls)
	}
	e.rep.err = errors.New("db down")
	if w := e.do("POST", "/aquarea/api/tasks/report", "", withCookie(c)); w.Code != 500 {
		t.Fatalf("store error: %d %s", w.Code, w.Body)
	}
	e.srv.reporter = nil
	if w := e.do("POST", "/aquarea/api/tasks/report", "", withCookie(c)); w.Code != 503 {
		t.Fatalf("no reporter: %d", w.Code)
	}
}
