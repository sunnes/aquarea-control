package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"aquarea-control/internal/device"
)

const (
	settingsTTL      = 60 * time.Second // a cached ESP settings list is served this long
	settingsRetryGap = 10 * time.Second // after a failed read, the ESP is not asked again this soon
	settingsTimeout  = 30 * time.Second // one shared ESP read (queue wait included)
	register138      = 138              // heat curve shift: never read, never listed, never written
	commandsScan     = 1000             // recent commands searched for the latest per setting key
)

// heat_shift is register 138 in the firmware's settings whitelist.
var forbiddenKeys = map[string]bool{"heat_shift": true}

var errSettingsUnavailable = errors.New("heat pump settings are unavailable")

// settingsCache holds the ESP settings list. Concurrent misses share one ESP
// read (single flight); the list is never refreshed on the ESP side.
type settingsCache struct {
	cmd Commander
	sf  singleflight.Group

	mu        sync.Mutex
	list      []device.Setting
	fetchedAt time.Time
	failedAt  time.Time
}

func newSettingsCache(cmd Commander) *settingsCache { return &settingsCache{cmd: cmd} }

type settingsView struct {
	list      []device.Setting
	fetchedAt time.Time
	stale     bool
}

func (c *settingsCache) snapshot(stale bool) (settingsView, error) {
	if c.list == nil {
		return settingsView{}, errSettingsUnavailable
	}
	return settingsView{list: c.list, fetchedAt: c.fetchedAt, stale: stale}, nil
}

// get returns the cached list while it is younger than settingsTTL, otherwise
// reads the ESP once for all concurrent callers. When the read fails, the old
// list is returned marked stale, or errSettingsUnavailable if there is none.
func (c *settingsCache) get(ctx context.Context, now func() time.Time) (settingsView, error) {
	t := now()
	c.mu.Lock()
	if c.list != nil && t.Sub(c.fetchedAt) < settingsTTL {
		defer c.mu.Unlock()
		return c.snapshot(false)
	}
	if !c.failedAt.IsZero() && t.Sub(c.failedAt) < settingsRetryGap {
		defer c.mu.Unlock()
		return c.snapshot(true)
	}
	c.mu.Unlock()

	ch := c.sf.DoChan("settings", func() (any, error) {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), settingsTimeout)
		defer cancel()
		list, err := c.cmd.Settings(rctx)
		c.mu.Lock()
		defer c.mu.Unlock()
		if err != nil {
			c.failedAt = now()
			return nil, err
		}
		kept := make([]device.Setting, 0, len(list))
		for _, s := range list {
			if s.Reg != register138 && !forbiddenKeys[s.Key] {
				kept = append(kept, s)
			}
		}
		c.list, c.fetchedAt, c.failedAt = kept, now(), time.Time{}
		return nil, nil
	})
	var readErr error
	select {
	case res := <-ch:
		readErr = res.Err
	case <-ctx.Done():
		return settingsView{}, ctx.Err()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.snapshot(readErr != nil)
}

func findSetting(list []device.Setting, key string) (device.Setting, bool) {
	for _, s := range list {
		if s.Key == key {
			return s, true
		}
	}
	return device.Setting{}, false
}

func checkRange(s device.Setting, v int) error {
	if v < s.Min || v > s.Max {
		return fmt.Errorf("setting %s: value %d outside %d..%d", s.Key, v, s.Min, s.Max)
	}
	return nil
}

// CheckLimit is the queue's send-time limit check for settings commands
// (device.QueueOptions.Limits). It uses only the cached list, never the ESP
// (it runs inside the queue worker). Without a cached list the value is
// allowed: it was checked against the ESP limits when it was submitted.
func (s *Server) CheckLimit(key string, v int) error {
	if forbiddenKeys[key] {
		return fmt.Errorf("setting %s is not writable", key)
	}
	c := s.settings
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.list == nil {
		return nil
	}
	st, ok := findSetting(c.list, key)
	if !ok {
		return fmt.Errorf("setting %s is not reported by the heat pump", key)
	}
	return checkRange(st, v)
}

type settingJSON struct {
	Key     string       `json:"key"`
	Reg     int          `json:"reg"`
	Min     int          `json:"min"`
	Max     int          `json:"max"`
	Value   *int         `json:"value"`
	Command *commandJSON `json:"command"`
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	view, err := s.settings.get(r.Context(), s.now)
	if err != nil {
		s.log.Printf("api: settings: %v", err)
		writeError(w, http.StatusServiceUnavailable, errSettingsUnavailable.Error())
		return
	}
	latest := map[string]device.Command{}
	cmds, err := s.st.Commands(r.Context(), commandsScan)
	if err != nil {
		s.log.Printf("api: settings commands: %v", err)
	}
	for _, c := range cmds { // newest first
		if c.Kind == device.KindSetting {
			if _, seen := latest[c.Key]; !seen {
				latest[c.Key] = c
			}
		}
	}
	out := make([]settingJSON, 0, len(view.list))
	for _, st := range view.list {
		j := settingJSON{Key: st.Key, Reg: st.Reg, Min: st.Min, Max: st.Max, Value: st.Value}
		if c, ok := latest[st.Key]; ok {
			cj := toCommandJSON(c)
			j.Command = &cj
		}
		out = append(out, j)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"settings":          out,
		"stale":             view.stale,
		"fetchedAt":         view.fetchedAt.UTC(),
		"commandsAvailable": err == nil,
	})
}

func (s *Server) submit(w http.ResponseWriter, r *http.Request, c device.Command) {
	id, err := s.cmd.Submit(r.Context(), c)
	if err != nil {
		s.log.Printf("api: submit %s: %v", c.Kind, err)
		writeError(w, http.StatusServiceUnavailable, "command could not be queued")
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]int64{"commandId": id})
}

func (s *Server) handlePower(w http.ResponseWriter, r *http.Request) {
	var body struct {
		On *bool `json:"on"`
	}
	if err := readJSON(w, r, &body); err != nil || body.On == nil {
		writeError(w, http.StatusBadRequest, `body must be {"on": true|false}`)
		return
	}
	v := "0"
	if *body.On {
		v = "1"
	}
	s.submit(w, r, device.Command{Class: device.ClassManual, Kind: device.KindPower, Value: v})
}

// handleSwitch returns the handler for POST /api/quiet and /api/heater: {"on": true|false}.
func (s *Server) handleSwitch(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			On *bool `json:"on"`
		}
		if err := readJSON(w, r, &body); err != nil || body.On == nil {
			writeError(w, http.StatusBadRequest, `body must be {"on": true|false}`)
			return
		}
		v := "0"
		if *body.On {
			v = "1"
		}
		s.submit(w, r, device.Command{Class: device.ClassManual, Kind: kind, Value: v})
	}
}

func (s *Server) handleMode(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Mode string `json:"mode"`
	}
	if err := readJSON(w, r, &body); err != nil || !device.KnownMode(body.Mode) {
		writeError(w, http.StatusBadRequest, "mode must be one of heat cool auto tank heat+tank cool+tank auto+tank")
		return
	}
	s.submit(w, r, device.Command{Class: device.ClassManual, Kind: device.KindMode, Value: body.Mode})
}

// handleResetError queues a reset of the heat pump error; the body must be {}.
func (s *Server) handleResetError(w http.ResponseWriter, r *http.Request) {
	var body struct{}
	if err := readJSON(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "body must be {}")
		return
	}
	s.submit(w, r, device.Command{Class: device.ClassManual, Kind: device.KindResetError})
}

func (s *Server) handleSetSetting(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	var body struct {
		Value *int `json:"value"`
	}
	if err := readJSON(w, r, &body); err != nil || body.Value == nil {
		writeError(w, http.StatusBadRequest, `body must be {"value": <integer>}`)
		return
	}
	if forbiddenKeys[key] {
		writeError(w, http.StatusBadRequest, "unknown setting")
		return
	}
	view, err := s.settings.get(r.Context(), s.now)
	if err != nil {
		s.log.Printf("api: settings for write: %v", err)
		writeError(w, http.StatusServiceUnavailable, "setting limits unknown: "+errSettingsUnavailable.Error())
		return
	}
	st, ok := findSetting(view.list, key)
	if !ok {
		writeError(w, http.StatusBadRequest, "unknown setting")
		return
	}
	if err := checkRange(st, *body.Value); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.submit(w, r, device.Command{Class: device.ClassConfig, Kind: device.KindSetting, Key: key, Value: strconv.Itoa(*body.Value)})
}
