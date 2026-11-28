package fake

import (
	"crypto/subtle"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

// apiUser is the Basic auth user the fake demands, like the ESP.
const apiUser = "aquarea"

// Handler serves the ESP contract. Password defaults to "x"; use HandlerWithPassword to change.
func (s *Sim) Handler() http.Handler { return s.HandlerWithPassword("x") }

// HandlerWithPassword is Handler with a chosen Basic auth password.
func (s *Sim) HandlerWithPassword(pass string) http.Handler {
	mux := http.NewServeMux()
	auth := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if s.takeFault(true) == "unreachable" {
				if hj, ok := w.(http.Hijacker); ok {
					if c, _, err := hj.Hijack(); err == nil {
						c.Close()
						return
					}
				}
				return
			}
			u, p, ok := r.BasicAuth()
			if !ok || subtle.ConstantTimeCompare([]byte(u), []byte(apiUser)) != 1 ||
				subtle.ConstantTimeCompare([]byte(p), []byte(pass)) != 1 {
				w.Header().Set("WWW-Authenticate", `Basic realm="aquarea"`)
				http.Error(w, "Unauthorized", http.StatusUnauthorized)
				return
			}
			h(w, r)
		}
	}
	mux.HandleFunc("/api/state", auth(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, s.stateJSON())
	}))
	mux.HandleFunc("/api/settings", auth(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, s.settingsJSON()) // refresh=1 is ignored: nothing is ever read from the bus
	}))
	mux.HandleFunc("/api/power", auth(func(w http.ResponseWriter, r *http.Request) {
		if !post(w, r) {
			return
		}
		on := r.URL.Query().Get("on")
		if on != "0" && on != "1" {
			bad(w, "on=1 or on=0 required")
			return
		}
		if s.writeFault(w, 27) {
			return
		}
		s.setPower(on == "1")
		ok(w, "ok", 27)
	}))
	for _, name := range []string{"quiet", "heater"} {
		mux.HandleFunc("/api/"+name, auth(func(w http.ResponseWriter, r *http.Request) {
			if !post(w, r) {
				return
			}
			on := r.URL.Query().Get("on")
			if on != "0" && on != "1" {
				bad(w, "on=1 or on=0 required")
				return
			}
			if s.writeFault(w, 144) {
				return
			}
			s.setSwitch(name, on == "1")
			ok(w, "ok (power, mode and the other switches kept)", 144)
		}))
	}
	mux.HandleFunc("/api/reset_error", auth(func(w http.ResponseWriter, r *http.Request) {
		if !post(w, r) {
			return
		}
		if s.writeFault(w, 129) {
			return
		}
		s.resetError()
		ok(w, "ok", 129)
	}))
	mux.HandleFunc("/api/mode", auth(func(w http.ResponseWriter, r *http.Request) {
		if !post(w, r) {
			return
		}
		m := strings.ToLower(r.URL.Query().Get("m"))
		m = strings.NewReplacer(" ", "+", "_", "+").Replace(m)
		if _, found := modeBits[m]; !found {
			bad(w, "m must be one of heat cool auto tank heat+tank cool+tank auto+tank")
			return
		}
		if s.writeFault(w, 27) {
			return
		}
		s.setMode(m)
		ok(w, "ok (power state kept from the status flags)", 27)
	}))
	mux.HandleFunc("/api/set", auth(func(w http.ResponseWriter, r *http.Request) {
		if !post(w, r) {
			return
		}
		k := r.URL.Query().Get("k")
		if s.settingReg(k) == 0 {
			bad(w, "unknown k, see GET /api/settings")
			return
		}
		n, err := strconv.Atoi(r.URL.Query().Get("v"))
		if err != nil {
			bad(w, "integer v required")
			return
		}
		if n < -128 || n > 127 {
			n = 1000
		}
		if s.writeFault(w, s.settingReg(k)) {
			return
		}
		if msg, _ := s.applySetting(k, n); msg != "" {
			result(w, 502, false, msg, s.settingReg(k))
			return
		}
		ok(w, "ok", s.settingReg(k))
	}))

	// Demo-only control endpoints. They are deliberately unauthenticated: the fake is
	// never exposed outside a local demo or test, and they let a human drive faults.
	mux.HandleFunc("/fake/fault", func(w http.ResponseWriter, r *http.Request) {
		if !post(w, r) {
			return
		}
		kind := r.URL.Query().Get("kind")
		n, err := strconv.Atoi(r.URL.Query().Get("count"))
		if !validKind(kind) || err != nil || n < 1 {
			bad(w, "kind=timeout|no_slot|mismatch|unreachable and count>=1 required")
			return
		}
		s.Inject(Fault{Kind: kind, Count: n})
		writeJSON(w, 200, `{"ok":true}`+"\n")
	})
	mux.HandleFunc("/fake/error", func(w http.ResponseWriter, r *http.Request) {
		if !post(w, r) {
			return
		}
		code, err := strconv.Atoi(r.URL.Query().Get("code"))
		if err != nil || code < 0 || code > 255 {
			bad(w, "code=0..255 required (0 clears the current error)")
			return
		}
		s.setError(code)
		writeJSON(w, 200, `{"ok":true}`+"\n")
	})
	mux.HandleFunc("/fake/defrost", func(w http.ResponseWriter, r *http.Request) {
		if !post(w, r) {
			return
		}
		on := r.URL.Query().Get("on")
		if on != "0" && on != "1" {
			bad(w, "on=1 or on=0 required")
			return
		}
		s.setDefrost(on == "1")
		writeJSON(w, 200, `{"ok":true}`+"\n")
	})
	mux.HandleFunc("/fake/tank", func(w http.ResponseWriter, r *http.Request) {
		if !post(w, r) {
			return
		}
		t, err := strconv.ParseFloat(r.URL.Query().Get("t"), 64)
		if err != nil {
			bad(w, "t required")
			return
		}
		s.setTank(t)
		writeJSON(w, 200, `{"ok":true}`+"\n")
	})
	return mux
}

func writeJSON(w http.ResponseWriter, code int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	fmt.Fprint(w, body)
}

func result(w http.ResponseWriter, code int, okv bool, msg string, reg int) {
	writeJSON(w, code, fmt.Sprintf(`{"ok":%t,"message":%q,"reg":%d,"sent":0,"reply":0}`+"\n", okv, msg, reg))
}

func ok(w http.ResponseWriter, msg string, reg int) { result(w, 200, true, msg, reg) }

func bad(w http.ResponseWriter, msg string) {
	writeJSON(w, 400, fmt.Sprintf(`{"ok":false,"message":%q}`+"\n", msg))
}

func post(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, `{"ok":false,"message":"use POST"}`+"\n")
		return false
	}
	return true
}

// writeFault answers 502 and reports true when an injected write fault applies.
func (s *Sim) writeFault(w http.ResponseWriter, reg int) bool {
	if k := s.takeFault(false); k != "" {
		result(w, 502, false, k, reg)
		return true
	}
	return false
}
