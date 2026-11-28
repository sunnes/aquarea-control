// Package fake is a stand-in for the proxy ESP (Aquarea LAN proxy) used in local
// development, tests and demos. It reproduces the ESP's HTTP contract and shape.
package fake

import (
	"fmt"
	"math"
	"strings"
	"sync"
	"time"
)

// Config is the initial state of the simulator. Tick == 0 disables the background
// ticker (tests call Step instead).
type Config struct {
	Tank    float64
	Power   bool
	Mode    string
	TankSet int
	Tick    time.Duration
}

// Fault makes the next Count calls fail. Kinds: timeout, no_slot, mismatch (writes
// answer 502 and change nothing) and unreachable (any request dies at transport level).
type Fault struct {
	Kind  string
	Count int
}

var modeBits = map[string]int{
	"heat": 2, "cool": 4, "auto": 32, "tank": 16,
	"heat+tank": 18, "cool+tank": 20, "auto+tank": 48,
}

type setting struct {
	key      string
	reg, min int
	max, val int
}

// Settings whitelist as in the firmware. heat_shift (register 138) is deliberately
// absent: it must never be read, so the fake does not list or accept it.
func defaultSettings() []*setting {
	return []*setting{
		{"low_outdoor", 130, -20, 5, -15},
		{"high_outdoor", 131, 5, 25, 15},
		{"flow_low", 132, 20, 60, 39},
		{"flow_high", 133, 20, 60, 28},
		{"heat_off_outdoor", 134, 5, 35, 20},
		{"backup_on", 135, -20, 10, -5},
		{"cool_set", 136, 5, 25, 10},
		{"tank_set", 137, 40, 75, 48},
	}
}

// Sim is the simulated heat pump.
type Sim struct {
	mu       sync.Mutex
	tank     float64
	power    bool
	quiet    bool // quiet mode switch (status flags bit 64)
	heater   bool // heater switch (reported from the last command)
	mode     string
	settings []*setting
	faults   []Fault
	errCur   int // register 20, current error
	errLast  int // register 24, last error
	defrost  bool
	start    time.Time
	stop     chan struct{}
	once     sync.Once
}

// New builds a simulator and, when cfg.Tick > 0, starts its ticker.
func New(cfg Config) *Sim {
	if _, ok := modeBits[cfg.Mode]; !ok {
		cfg.Mode = "heat"
	}
	s := &Sim{tank: cfg.Tank, power: cfg.Power, mode: cfg.Mode, settings: defaultSettings(), start: time.Now(), stop: make(chan struct{})}
	if cfg.TankSet != 0 {
		for _, st := range s.settings {
			if st.key == "tank_set" {
				st.val = cfg.TankSet
			}
		}
	}
	if cfg.Tick > 0 {
		go func() {
			t := time.NewTicker(cfg.Tick)
			defer t.Stop()
			for {
				select {
				case <-t.C:
					s.Step()
				case <-s.stop:
					return
				}
			}
		}()
	}
	return s
}

// Close stops the background ticker.
func (s *Sim) Close() { s.once.Do(func() { close(s.stop) }) }

// Step advances one tick: +0.5 C with power on and a tank mode, otherwise -0.1 C (min 5).
func (s *Sim) Step() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.power && strings.Contains(s.mode, "tank") {
		s.tank += 0.5
	} else if s.tank > 5 {
		s.tank = math.Max(5, s.tank-0.1)
	}
}

// TankTemp returns the current simulated tank temperature.
func (s *Sim) TankTemp() float64 { s.mu.Lock(); defer s.mu.Unlock(); return s.tank }

func (s *Sim) setTank(t float64) { s.mu.Lock(); s.tank = t; s.mu.Unlock() }

// Inject queues a fault.
func (s *Sim) Inject(f Fault) {
	if f.Count <= 0 {
		return
	}
	s.mu.Lock()
	s.faults = append(s.faults, f)
	s.mu.Unlock()
}

func validKind(k string) bool {
	return k == "timeout" || k == "no_slot" || k == "mismatch" || k == "unreachable"
}

// takeFault consumes one use of the first queued fault matching want (unreachable
// when transport is true, otherwise a write fault) and returns its kind.
func (s *Sim) takeFault(transport bool) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.faults {
		if (s.faults[i].Kind == "unreachable") != transport {
			continue
		}
		k := s.faults[i].Kind
		if s.faults[i].Count--; s.faults[i].Count <= 0 {
			s.faults = append(s.faults[:i], s.faults[i+1:]...)
		}
		return k
	}
	return ""
}

func (s *Sim) flags() int {
	f := modeBits[s.mode] &^ 32 // the status flags have no auto bit
	if s.power {
		f |= 1
	}
	if s.quiet {
		f |= 64
	}
	return f
}

func rawByte(v int) int { return int(uint8(int8(v))) }

func (s *Sim) tankRaw() int { return rawByte(int(math.Floor(s.tank))) }

func (s *Sim) stateJSON() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	pw := "off"
	if s.power {
		pw = "on"
	}
	var ts *setting
	for _, st := range s.settings {
		if st.key == "tank_set" {
			ts = st
		}
	}
	return fmt.Sprintf(`{"version":"fake","uptime_s":%d,"power":%q,"mode":%q,"quiet":%t,"heater":%t,"flags":%d,"forwarding":true,`+
		`"control":{"state":"idle","reg":0,"sent":0,"reply":0},`+
		`"stats":{"txn":10,"sets":0,"naks":0,"noreply":0,"unmatched":0},"registers":{`+
		`"20":{"name":"current_error","raw":%d,"text":%q,"age_s":1},`+
		`"22":{"name":"tank_temp","raw":%d,"text":"%d C","age_s":1},`+
		`"24":{"name":"last_error","raw":%d,"text":%q,"age_s":1},`+
		`"27":{"name":"flags","raw":%d,"text":"%d","age_s":1},`+
		`%s`+
		`"137":{"name":"tank_set","raw":%d,"text":"%d C","age_s":1,"set_key":"tank_set"},`+
		`"138":{"name":"reg138","raw":3,"text":"3","age_s":30}}}`+"\n",
		int(time.Since(s.start).Seconds()), pw, s.mode, s.quiet, s.heater, s.flags(),
		s.errCur, errorText(s.errCur),
		s.tankRaw(), int(int8(s.tankRaw())),
		s.errLast, errorText(s.errLast), s.flags(), s.flags(), s.readingsJSON(), rawByte(ts.val), ts.val)
}

func (s *Sim) settingsJSON() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var b strings.Builder
	b.WriteString(`{"settings":{`)
	for i, st := range s.settings {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `%q:{"reg":%d,"min":%d,"max":%d,"value":%d,"raw":%d,"text":"%d C","age_s":1}`,
			st.key, st.reg, st.min, st.max, st.val, rawByte(st.val), st.val)
	}
	b.WriteString("}}\n")
	return b.String()
}

// readingsJSON returns registers 17-19, 21, 23 and 29-34 with fixed plausible
// values: the compressor and the power of each active circuit only while on.
// The caller holds s.mu.
func (s *Sim) readingsJSON() string {
	flow, ret, hz := 22, 22, 0
	var heat, cool, tank int
	if s.power {
		flow, ret, hz = 38, 33, 42
		bits := modeBits[s.mode]
		if bits&2 != 0 || bits&32 != 0 {
			heat = 1200
		}
		if bits&4 != 0 {
			cool = 1200
		}
		if bits&16 != 0 {
			tank = 1200
		}
	}
	defrost := 0
	if s.defrost {
		defrost = 64
	}
	var b strings.Builder
	reg := func(r, raw int, name string) { fmt.Fprintf(&b, `"%d":{"name":%q,"raw":%d,"age_s":1},`, r, name, raw) }
	reg(17, defrost, "defrost")
	reg(18, rawByte(2), "outdoor_temp")
	reg(19, rawByte(flow), "flow_temp")
	reg(21, rawByte(ret), "return_temp")
	reg(23, hz, "compressor_freq")
	for i, w := range []int{heat, cool, tank} {
		reg(29+2*i, w%256, "power_lo")
		reg(30+2*i, w/256, "power_hi")
	}
	return b.String()
}

func (s *Sim) setDefrost(on bool) { s.mu.Lock(); s.defrost = on; s.mu.Unlock() }

// errorText decodes an error register as the firmware does (protocol.cpp describe).
func errorText(v int) string {
	switch v {
	case 0:
		return "none"
	case 38:
		return "H72 tank sensor"
	case 156:
		return "H76 control panel comm"
	}
	return fmt.Sprintf("code %d", v)
}

// setError sets the current error; a non-zero code also becomes the last error.
func (s *Sim) setError(code int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.errCur = code
	if code != 0 {
		s.errLast = code
	}
}

// resetError clears the current and the last error, as the real heat pump's
// reset does (seen on 2026-11-28: both registers read none afterwards).
func (s *Sim) resetError() { s.mu.Lock(); s.errCur, s.errLast = 0, 0; s.mu.Unlock() }

func (s *Sim) setPower(on bool) { s.mu.Lock(); s.power = on; s.mu.Unlock() }

// setSwitch sets quiet or heater; power and mode are kept, as on the real ESP.
func (s *Sim) setSwitch(name string, on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if name == "quiet" {
		s.quiet = on
	} else {
		s.heater = on
	}
}
func (s *Sim) setMode(m string) { s.mu.Lock(); s.mode = m; s.mu.Unlock() }

// applySetting returns an error message (empty on success) and whether the key exists.
func (s *Sim) applySetting(k string, v int) (msg string, found bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, st := range s.settings {
		if st.key != k {
			continue
		}
		if v == 0 {
			return "0 cannot be written (the protocol reads 0 as a query)", true
		}
		if v < st.min || v > st.max {
			return "value out of range", true
		}
		st.val = v
		return "", true
	}
	return "", false
}

func (s *Sim) settingReg(k string) int {
	for _, st := range s.settings {
		if st.key == k {
			return st.reg
		}
	}
	return 0
}
