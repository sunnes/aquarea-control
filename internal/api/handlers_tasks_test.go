package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"aquarea-control/internal/automation"
	"aquarea-control/internal/device"
	"aquarea-control/internal/store"
)

type fakeTasks struct {
	mu    sync.Mutex
	tasks []store.StoredTask
	next  int64
}

func (f *fakeTasks) AutoTasks(context.Context) ([]store.StoredTask, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := slices.Clone(f.tasks)
	slices.SortStableFunc(out, func(a, b store.StoredTask) int { return a.Position - b.Position })
	return out, nil
}
func (f *fakeTasks) AutoTask(_ context.Context, id int64) (*store.StoredTask, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, t := range f.tasks {
		if t.ID == id {
			return &t, nil
		}
	}
	return nil, nil
}
func (f *fakeTasks) CreateAutoTask(_ context.Context, t store.StoredTask) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.next++
	t.ID, t.Position = f.next, len(f.tasks)+1
	f.tasks = append(f.tasks, t)
	return t.ID, nil
}

// UpdateAutoTask keeps the position and the engine state, like the store.
func (f *fakeTasks) UpdateAutoTask(_ context.Context, t store.StoredTask) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.tasks {
		if f.tasks[i].ID == t.ID {
			t.Position, t.State = f.tasks[i].Position, f.tasks[i].State
			f.tasks[i] = t
			return nil
		}
	}
	return store.ErrNotFound
}
func (f *fakeTasks) DeleteAutoTask(_ context.Context, id int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.tasks {
		if f.tasks[i].ID == id {
			f.tasks = slices.Delete(f.tasks, i, i+1)
			return nil
		}
	}
	return store.ErrNotFound
}
func (f *fakeTasks) SetTaskOrder(_ context.Context, ids []int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	seen := map[int64]bool{}
	for _, id := range ids {
		if seen[id] {
			return store.ErrBadOrder
		}
		seen[id] = true
	}
	if len(ids) != len(f.tasks) {
		return store.ErrBadOrder
	}
	for pos, id := range ids {
		found := false
		for i := range f.tasks {
			if f.tasks[i].ID == id {
				f.tasks[i].Position, found = pos+1, true
			}
		}
		if !found {
			return store.ErrBadOrder
		}
	}
	return nil
}

const startStopBody = `{"name":"Night boost","enabled":true,
 "when":{"op":"all","children":[{"kind":"tank_temp","op":"below","value":40},{"kind":"time_between","from":"22:00","to":"06:00"}]},
 "do":[{"kind":"mode","mode":"tank"},{"kind":"power","on":true},{"kind":"setting","key":"tank_set","value":50}],
 "stop":{"kind":"tank_temp","op":"above","value":50},"runMinutes":180,"stopDo":[{"kind":"mode","mode":"heat"},{"kind":"power","on":false}]}`

const triggerBody = `{"name":"Morning","enabled":true,
 "when":{"op":"all","children":[{"kind":"time_at","time":"06:00"},{"kind":"weekday","days":[1,2,3,4,5]}]},
 "do":[{"kind":"power","on":true}],"stop":null,"runMinutes":0,"stopDo":[]}`

type taskBody struct {
	ID         int64           `json:"id"`
	Name       string          `json:"name"`
	Position   int             `json:"position"`
	When       json.RawMessage `json:"when"`
	Stop       json.RawMessage `json:"stop"`
	RunMinutes int             `json:"runMinutes"`
	StopDo     json.RawMessage `json:"stopDo"`
	State      struct {
		ActiveSince *time.Time                      `json:"activeSince"`
		Pending     map[string]automation.StopValue `json:"pending"`
	} `json:"state"`
}

func TestTasksCreateListAndValidate(t *testing.T) {
	e := newEnv(t, "/aquarea")
	c := e.login(t, "/aquarea")
	w := e.do("POST", "/aquarea/api/tasks", startStopBody, withCookie(c))
	if w.Code != http.StatusCreated {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	w = e.do("POST", "/aquarea/api/tasks", triggerBody, withCookie(c))
	if w.Code != http.StatusCreated {
		t.Fatalf("trigger %d %s", w.Code, w.Body)
	}
	if e.rl.rule != 2 {
		t.Fatalf("reloads %d", e.rl.rule)
	}
	if st := e.tsk.tasks[0]; st.RunMinutes != 180 || string(st.StopDo) != `[{"kind":"mode","mode":"heat"},{"kind":"power","on":false}]` || st.Stop == nil {
		t.Fatalf("stored %+v", st)
	}
	if st := e.tsk.tasks[1]; st.Stop != nil || st.RunMinutes != 0 || string(st.StopDo) != `[]` {
		t.Fatalf("trigger stored %+v", st)
	}
	var list struct {
		Timezone string     `json:"timezone"`
		Tasks    []taskBody `json:"tasks"`
	}
	decode(t, e.do("GET", "/aquarea/api/tasks", "", withCookie(c)), &list)
	if list.Timezone != "UTC" || len(list.Tasks) != 2 || list.Tasks[0].Position != 1 || list.Tasks[1].Position != 2 ||
		string(list.Tasks[1].Stop) != "null" || list.Tasks[0].State.ActiveSince != nil {
		t.Fatalf("list %+v", list)
	}

	bad := func(old, new string) string { return strings.Replace(startStopBody, old, new, 1) }
	badT := func(old, new string) string { return strings.Replace(triggerBody, old, new, 1) }
	deep := `{"op":"all","children":[{"op":"any","children":[{"op":"not","children":[{"op":"all","children":[{"kind":"tank_temp","op":"below","value":40}]}]}]}]}`
	for name, body := range map[string]string{
		"empty name":           bad(`"Night boost"`, `""`),
		"depth 4":              bad(`{"op":"all","children":[{"kind":"tank_temp","op":"below","value":40},{"kind":"time_between","from":"22:00","to":"06:00"}]}`, deep),
		"not arity":            bad(`{"kind":"tank_temp","op":"above","value":50}`, `{"op":"not","children":[]}`),
		"unknown kind":         bad(`{"kind":"tank_temp","op":"above","value":50}`, `{"kind":"moon"}`),
		"bad mode":             bad(`"mode":"tank"`, `"mode":"turbo"`),
		"no actions":           badT(`[{"kind":"power","on":true}]`, `[]`),
		"setting range":        bad(`"value":50}]`, `"value":99}]`),
		"setting key":          bad(`"key":"tank_set"`, `"key":"nope"`),
		"run short":            bad(`"runMinutes":180`, `"runMinutes":5`),
		"run long":             bad(`"runMinutes":180`, `"runMinutes":1441`),
		"stopRestore is gone":  bad(`"runMinutes":180,`, `"runMinutes":180,"stopRestore":true,`),
		"stop values trigger":  badT(`"stopDo":[]`, `"stopDo":[{"kind":"power","on":false}]`),
		"stop value bad":       bad(`{"kind":"mode","mode":"heat"},{"kind":"power","on":false}]`, `{"kind":"mode","mode":"turbo"}]`),
		"stop setting unknown": bad(`{"kind":"mode","mode":"heat"},{"kind":"power","on":false}]`, `{"kind":"setting","key":"nope","value":1}]`),
		"missing when":         bad(`"when":`, `"whenx":`),
		"reset in stop values": bad(`{"kind":"mode","mode":"heat"},{"kind":"power","on":false}]`, `{"kind":"reset_error"}]`),
		"priority is gone":     bad(`"enabled":true,`, `"enabled":true,"priority":3,`),
	} {
		if w := e.do("POST", "/aquarea/api/tasks", body, withCookie(c)); w.Code != 400 {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	if len(e.tsk.tasks) != 2 {
		t.Fatalf("stored %d", len(e.tsk.tasks))
	}
	// Run time alone (no stop conditions) makes a start/stop task.
	runOnly := bad(`"stop":{"kind":"tank_temp","op":"above","value":50}`, `"stop":null`)
	if w := e.do("POST", "/aquarea/api/tasks", runOnly, withCookie(c)); w.Code != http.StatusCreated {
		t.Fatalf("run time only: %d %s", w.Code, w.Body)
	}
}

func TestTasksUpdateKeepsStateAndDelete(t *testing.T) {
	e := newEnv(t, "/aquarea")
	c := e.login(t, "/aquarea")
	e.do("POST", "/aquarea/api/tasks", startStopBody, withCookie(c))
	since := time.Date(2026, 11, 16, 11, 30, 0, 0, time.UTC)
	e.tsk.tasks[0].State = automation.TaskState{ActiveSince: &since}
	w := e.do("PUT", "/aquarea/api/tasks/1", strings.Replace(startStopBody, `"Night boost"`, `"Early"`, 1), withCookie(c))
	var got taskBody
	decode(t, w, &got)
	if w.Code != 200 || got.Name != "Early" || got.State.ActiveSince == nil || !got.State.ActiveSince.Equal(since) || got.Position != 1 {
		t.Fatalf("%d %+v", w.Code, got)
	}
	if w := e.do("PUT", "/aquarea/api/tasks/7", startStopBody, withCookie(c)); w.Code != 404 {
		t.Fatalf("unknown: %d", w.Code)
	}
	if w := e.do("DELETE", "/aquarea/api/tasks/1", "", withCookie(c)); w.Code != 204 {
		t.Fatalf("delete %d", w.Code)
	}
	if w := e.do("GET", "/aquarea/api/tasks", ""); w.Code != 401 {
		t.Fatalf("unauth %d", w.Code)
	}
}

func TestTasksUnchangedSettingsNeedNoSettingsList(t *testing.T) {
	e := newEnv(t, "/aquarea")
	c := e.login(t, "/aquarea")
	if w := e.do("POST", "/aquarea/api/tasks", startStopBody, withCookie(c)); w.Code != 201 {
		t.Fatal(w.Body)
	}
	e.cmd.settingsErr = errors.New("esp down")
	e.srv.settings = newSettingsCache(e.cmd)
	if w := e.do("PUT", "/aquarea/api/tasks/1", strings.Replace(startStopBody, `"enabled":true`, `"enabled":false`, 1), withCookie(c)); w.Code != 200 {
		t.Fatalf("toggle: %d %s", w.Code, w.Body)
	}
}

func TestTasksOrder(t *testing.T) {
	e := newEnv(t, "/aquarea")
	c := e.login(t, "/aquarea")
	e.do("POST", "/aquarea/api/tasks", startStopBody, withCookie(c))
	e.do("POST", "/aquarea/api/tasks", triggerBody, withCookie(c))
	if w := e.do("PUT", "/aquarea/api/tasks/order", `{"ids":[2,1]}`, withCookie(c)); w.Code != 204 {
		t.Fatalf("order: %d %s", w.Code, w.Body)
	}
	var list struct {
		Tasks []taskBody `json:"tasks"`
	}
	decode(t, e.do("GET", "/aquarea/api/tasks", "", withCookie(c)), &list)
	if list.Tasks[0].ID != 2 || list.Tasks[0].Position != 1 || e.rl.rule != 3 {
		t.Fatalf("after order %+v reloads %d", list.Tasks, e.rl.rule)
	}
	for _, body := range []string{`{"ids":[1]}`, `{"ids":[1,1]}`, `{}`, `nope`} {
		if w := e.do("PUT", "/aquarea/api/tasks/order", body, withCookie(c)); w.Code != 400 {
			t.Errorf("%s: %d %s", body, w.Code, w.Body)
		}
	}
	if w := e.do("PUT", "/aquarea/api/tasks/order", `{"ids":[2,1]}`); w.Code != 401 {
		t.Fatalf("unauth %d", w.Code)
	}
}

func TestTasksStatus(t *testing.T) {
	e := newEnv(t, "/aquarea")
	c := e.login(t, "/aquarea")
	e.do("POST", "/aquarea/api/tasks", startStopBody, withCookie(c))
	e.do("POST", "/aquarea/api/tasks", triggerBody, withCookie(c))
	e.do("POST", "/aquarea/api/tasks", strings.Replace(triggerBody, `"Morning"`, `"Lunch"`, 1), withCookie(c))
	e.do("POST", "/aquarea/api/tasks", strings.Replace(strings.Replace(triggerBody, `"Morning"`, `"Off one"`, 1), `"enabled":true`, `"enabled":false`, 1), withCookie(c))
	since := time.Date(2026, 11, 16, 11, 30, 0, 0, time.UTC)
	e.tsk.tasks[0].State = automation.TaskState{ActiveSince: &since}
	e.tsk.tasks[2].State = automation.TaskState{Pending: map[string]automation.StopValue{"power": {Value: "0", At: since}}}
	var st struct {
		Tasks []struct {
			ID         int64             `json:"id"`
			Name       string            `json:"name"`
			Active     bool              `json:"active"`
			Since      *time.Time        `json:"since"`
			Pending    map[string]string `json:"pending"`
			When       json.RawMessage   `json:"when"`
			Do         json.RawMessage   `json:"do"`
			Stop       json.RawMessage   `json:"stop"`
			RunMinutes int               `json:"runMinutes"`
			StopDo     json.RawMessage   `json:"stopDo"`
		} `json:"tasks"`
	}
	decode(t, e.do("GET", "/aquarea/api/tasks/status", "", withCookie(c)), &st)
	// Every enabled task, in list order; the disabled one is left out.
	if len(st.Tasks) != 3 || st.Tasks[0].ID != 1 || st.Tasks[1].ID != 2 || st.Tasks[2].ID != 3 {
		t.Fatalf("tasks %+v", st.Tasks)
	}
	if a := st.Tasks[0]; !a.Active || a.Since == nil || !a.Since.Equal(since) || a.Name != "Night boost" {
		t.Fatalf("active %+v", a)
	}
	// The definition, for the dashboard's details.
	if a := st.Tasks[0]; a.RunMinutes != 180 || len(a.When) == 0 || len(a.Do) == 0 || string(a.Stop) == "null" || len(a.StopDo) < 3 {
		t.Fatalf("definition %+v", a)
	}
	if m := st.Tasks[1]; string(m.Stop) != "null" || string(m.StopDo) != "[]" {
		t.Fatalf("trigger definition stop %s stopDo %s", m.Stop, m.StopDo)
	}
	if m := st.Tasks[1]; m.Active || m.Since != nil || len(m.Pending) != 0 {
		t.Fatalf("inactive %+v", m)
	}
	if l := st.Tasks[2]; l.Active || l.Pending["power"] != "0" {
		t.Fatalf("pending %+v", l)
	}
}

func TestTasksWhenEndsStop(t *testing.T) {
	e := newEnv(t, "/aquarea")
	c := e.login(t, "/aquarea")
	body := `{"name":"Cheap heat","enabled":true,
		"when":{"op":"all","children":[{"kind":"price","op":"at_most","value":18},{"kind":"time_between","from":"12:00","to":"07:00"}]},
		"do":[{"kind":"mode","mode":"heat"},{"kind":"power","on":true}],
		"stop":{"kind":"when_ends"},"runMinutes":540,"stopDo":[{"kind":"power","on":false}]}`
	if w := e.do("POST", "/aquarea/api/tasks", body, withCookie(c)); w.Code != http.StatusCreated {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if got := string(e.tsk.tasks[0].Stop); got != `{"kind":"when_ends"}` {
		t.Fatalf("stored stop %s", got)
	}
	for name, b := range map[string]string{
		"when_ends as WHEN":   strings.Replace(body, `{"op":"all","children":[{"kind":"price","op":"at_most","value":18},{"kind":"time_between","from":"12:00","to":"07:00"}]}`, `{"kind":"when_ends"}`, 1),
		"when_ends in a tree": strings.Replace(body, `"stop":{"kind":"when_ends"}`, `"stop":{"op":"any","children":[{"kind":"when_ends"}]}`, 1),
		"price op":            strings.Replace(body, `"at_most"`, `"below"`, 1),
	} {
		if w := e.do("POST", "/aquarea/api/tasks", b, withCookie(c)); w.Code != 400 {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
}

func TestTasksResetErrorAnywhere(t *testing.T) {
	e := newEnv(t, "/aquarea")
	c := e.login(t, "/aquarea")
	trig := `{"name":"Reset H76","enabled":true,"when":{"kind":"error","code":"H76","which":"current"},
		"do":[{"kind":"reset_error"}],"stop":null,"runMinutes":0,"stopDo":[]}`
	if w := e.do("POST", "/aquarea/api/tasks", trig, withCookie(c)); w.Code != http.StatusCreated {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	startStop := strings.Replace(trig, `"stop":null,"runMinutes":0`, `"stop":{"kind":"tank_temp","op":"above","value":50},"runMinutes":60`, 1)
	if w := e.do("POST", "/aquarea/api/tasks", startStop, withCookie(c)); w.Code != http.StatusCreated {
		t.Fatalf("reset error in start/stop: %d %s", w.Code, w.Body)
	}
	if w := e.do("POST", "/aquarea/api/tasks", strings.Replace(trig, `,"which":"current"`, ``, 1), withCookie(c)); w.Code != 400 || !strings.Contains(w.Body.String(), "last or current") {
		t.Fatalf("error condition without which: %d %s, want 400 asking for last or current", w.Code, w.Body)
	}
	if w := e.do("POST", "/aquarea/api/tasks", strings.Replace(trig, `"H76"`, `"H62"`, 1), withCookie(c)); w.Code != 400 {
		t.Fatalf("H62 (number not known): %d, want 400", w.Code)
	}
}

func TestErrorCodesEndpointAndStateTexts(t *testing.T) {
	e := newEnv(t, "/aquarea")
	c := e.login(t, "/aquarea")
	var r struct {
		Errors []struct {
			Code, Text string
			Raw        int
		} `json:"errors"`
	}
	decode(t, e.do("GET", "/aquarea/api/errors", "", withCookie(c)), &r)
	if len(r.Errors) != 35 || r.Errors[8].Code != "H76" || r.Errors[8].Raw != 156 {
		t.Fatalf("errors %+v", r.Errors)
	}
	if w := e.do("GET", "/aquarea/api/errors", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("without login: %d", w.Code)
	}
	cur, last := 156, 77
	e.obs.obs = device.Obs{State: &device.State{At: e.clk.Now(), Power: true, Mode: "heat", Valid: true, ErrorCode: &cur, LastErrorCode: &last}}
	var st struct{ State map[string]json.RawMessage }
	decode(t, e.do("GET", "/aquarea/api/state", "", withCookie(c)), &st)
	if string(st.State["errorText"]) != `"H76 Indoor - control panel communication abnormality"` || string(st.State["lastErrorText"]) != `"code 77"` {
		t.Fatalf("errorText %s lastErrorText %s", st.State["errorText"], st.State["lastErrorText"])
	}
}

func TestCommandJSONCarriesTaskSource(t *testing.T) {
	j := toCommandJSON(device.Command{Class: device.ClassManual, Kind: device.KindResetError, Source: "task:5"})
	if j.Source != "task:5" {
		t.Fatalf("source %q, want task:5", j.Source)
	}
	if j := toCommandJSON(device.Command{Class: device.ClassManual, Kind: device.KindPower, Value: "1"}); j.Source != "" {
		t.Fatalf("owner command source %q, want empty", j.Source)
	}
}

func TestTasksMonthDayCondition(t *testing.T) {
	e := newEnv(t, "/aquarea")
	c := e.login(t, "/aquarea")
	body := strings.Replace(triggerBody, `{"kind":"weekday","days":[1,2,3,4,5]}`, `{"kind":"month_day","days":[4,5,6,15]}`, 1)
	if w := e.do("POST", "/aquarea/api/tasks", body, withCookie(c)); w.Code != http.StatusCreated {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w := e.do("POST", "/aquarea/api/tasks", strings.Replace(body, `15]`, `32]`, 1), withCookie(c)); w.Code != 400 {
		t.Fatalf("day 32: %d", w.Code)
	}
}
