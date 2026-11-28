package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"math"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// SessionCookie is the name of the session cookie.
const SessionCookie = "aquarea_session"

const (
	sessionVersion   = "v1"
	loginWindow      = time.Minute
	loginPerClient   = 5  // failed logins per client IP per window
	loginGlobalLimit = 20 // failed logins from all clients per window
)

var b64 = base64.RawURLEncoding

// sessionState holds the in-memory revocation point: sessions issued before
// the last logout are invalid (single owner, so logout ends every session).
// It is lost on restart; sessions then live until their 12 h expiry.
type sessionState struct {
	mu            sync.Mutex
	revokedBefore int64 // unix nanoseconds
}

// newSession returns a signed token "v1.<issued ns>.<expiry s>.<hmac>".
func (s *Server) newSession(now time.Time) string {
	payload := sessionVersion + "." + strconv.FormatInt(now.UnixNano(), 10) + "." +
		strconv.FormatInt(now.Add(sessionTTL).Unix(), 10)
	return payload + "." + b64.EncodeToString(s.sign(payload))
}

func (s *Server) sign(payload string) []byte {
	m := hmac.New(sha256.New, s.secret)
	m.Write([]byte(payload))
	return m.Sum(nil)
}

// validSession checks the signature (constant time), expiry and revocation.
func (s *Server) validSession(token string, now time.Time) bool {
	i := strings.LastIndexByte(token, '.')
	if i < 0 || len(token) > 256 {
		return false
	}
	payload, sig := token[:i], token[i+1:]
	got, err := b64.DecodeString(sig)
	if err != nil || !hmac.Equal(got, s.sign(payload)) {
		return false
	}
	parts := strings.Split(payload, ".")
	if len(parts) != 3 || parts[0] != sessionVersion {
		return false
	}
	iat, err1 := strconv.ParseInt(parts[1], 10, 64)
	exp, err2 := strconv.ParseInt(parts[2], 10, 64)
	if err1 != nil || err2 != nil || now.Unix() >= exp {
		return false
	}
	s.sessions.mu.Lock()
	revoked := s.sessions.revokedBefore
	s.sessions.mu.Unlock()
	return iat > revoked
}

func (s *Server) requireSession(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(SessionCookie)
		if err != nil || !s.validSession(c.Value, s.now()) {
			writeError(w, http.StatusUnauthorized, "login required")
			return
		}
		next(w, r)
	}
}

func (s *Server) setCookie(w http.ResponseWriter, value string, maxAge int, exp time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name: SessionCookie, Value: value, Path: s.cookiePath(),
		MaxAge: maxAge, Expires: exp,
		HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode,
	})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	now := s.now()
	slot, retry := s.limiter.reserve(ip, now)
	if slot == nil {
		w.Header().Set("Retry-After", strconv.Itoa(retry))
		writeError(w, http.StatusTooManyRequests, "too many failed logins, try again later")
		return
	}
	var body struct {
		Password string `json:"password"`
	}
	ok := false
	if err := readJSON(w, r, &body); err == nil && body.Password != "" {
		ok = bcrypt.CompareHashAndPassword(s.hash, []byte(body.Password)) == nil
	}
	if !ok {
		// The reserved slot stays counted as a failure. Never log the password.
		s.log.Printf("api: failed login from %s", ip)
		writeError(w, http.StatusUnauthorized, "invalid password")
		return
	}
	s.limiter.success(ip, slot)
	exp := now.Add(sessionTTL)
	s.setCookie(w, s.newSession(now), int(sessionTTL/time.Second), exp)
	writeJSON(w, http.StatusOK, map[string]any{"expiresAt": exp.UTC()})
}

// handleLogout always clears the cookie, but only a request carrying a valid
// session revokes sessions; otherwise anyone could keep the owner logged out.
func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	now := s.now()
	if c, err := r.Cookie(SessionCookie); err == nil && s.validSession(c.Value, now) {
		s.sessions.mu.Lock()
		s.sessions.revokedBefore = now.UnixNano()
		s.sessions.mu.Unlock()
	}
	s.setCookie(w, "", -1, time.Unix(0, 0))
	w.WriteHeader(http.StatusNoContent)
}

// clientIP is the peer address, or X-Real-IP when the peer is a loopback or
// private address (nginx on the same host or LAN); a public peer cannot
// choose its own identity for the rate limit.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	peer, err := netip.ParseAddr(host)
	if err != nil {
		return host
	}
	peer = peer.Unmap()
	if peer.IsLoopback() || peer.IsPrivate() {
		if real, err := netip.ParseAddr(strings.TrimSpace(r.Header.Get("X-Real-IP"))); err == nil {
			return real.Unmap().String()
		}
	}
	return peer.String()
}

// loginLimiter counts failed logins in a sliding window per client and in
// total. A login attempt reserves a failure slot before the password check,
// so concurrent attempts cannot exceed the limit; a success releases it.
type loginLimiter struct {
	mu     sync.Mutex
	per    map[string][]*time.Time
	global []*time.Time
}

func newLoginLimiter() *loginLimiter { return &loginLimiter{per: map[string][]*time.Time{}} }

func prune(ts []*time.Time, now time.Time) []*time.Time {
	out := ts[:0]
	for _, t := range ts {
		if now.Sub(*t) < loginWindow {
			out = append(out, t)
		}
	}
	return out
}

func retryAfter(oldest *time.Time, now time.Time) int {
	return max(1, int(math.Ceil(oldest.Add(loginWindow).Sub(now).Seconds())))
}

// reserve returns a slot, or nil and the seconds to wait.
func (l *loginLimiter) reserve(ip string, now time.Time) (*time.Time, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.global = prune(l.global, now)
	for k, ts := range l.per {
		if ts = prune(ts, now); len(ts) == 0 {
			delete(l.per, k)
		} else {
			l.per[k] = ts
		}
	}
	if ts := l.per[ip]; len(ts) >= loginPerClient {
		return nil, retryAfter(ts[0], now)
	}
	if len(l.global) >= loginGlobalLimit {
		return nil, retryAfter(l.global[0], now)
	}
	t := now
	slot := &t
	l.per[ip] = append(l.per[ip], slot)
	l.global = append(l.global, slot)
	return slot, 0
}

// success releases the reserved slot and forgets the client's failures.
func (l *loginLimiter) success(ip string, slot *time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.per, ip)
	for i, t := range l.global {
		if t == slot {
			l.global = append(l.global[:i], l.global[i+1:]...)
			break
		}
	}
}
