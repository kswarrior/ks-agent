package httpapi

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"net"
	"net/http"
	"strings"
	"time"
)

// Optional login protection for the web UI/API.
//
// Login is effective only when a password is configured on the server via
// the KS_LOGIN_PASSWORD (or KS_AUTH_PASSWORD) environment variable. The
// on/off toggle (Settings → Security) persists the enabled flag in the DB
// settings table; with no password configured the toggle has no effect and
// the app stays open, exactly as before this feature existed.
const loginEnabledSettingKey = "securityLoginEnabled"

const sessionCookieName = "ks_session"

const sessionTTL = 7 * 24 * time.Hour

func (s *Server) loginPasswordSet() bool {
	return s.cfg != nil && strings.TrimSpace(s.cfg.LoginPassword) != ""
}

// loginSettingEnabled reads the persisted toggle (default on).
func (s *Server) loginSettingEnabled() bool {
	if s.store == nil {
		return true
	}
	raw, ok, err := s.store.GetSetting(loginEnabledSettingKey)
	if err != nil || !ok {
		return true
	}
	return raw != "false"
}

func (s *Server) loginEffectivelyEnabled() bool {
	return s.loginPasswordSet() && s.loginSettingEnabled()
}

func (s *Server) loginSettingsPayload() map[string]any {
	passwordSet := s.loginPasswordSet()
	setting := s.loginSettingEnabled()
	return map[string]any{
		"enabled":          setting,
		"effectiveEnabled": passwordSet && setting,
		"passwordSet":      passwordSet,
	}
}

func (s *Server) getLoginSettings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.loginSettingsPayload())
}

func (s *Server) putLoginSettings(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Enabled bool `json:"enabled"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.Enabled && !s.loginPasswordSet() {
		writeJSON(w, 400, map[string]string{"error": "Login cannot be enabled until a password is configured on the server with the KS_LOGIN_PASSWORD environment variable."})
		return
	}
	value := "false"
	if body.Enabled {
		value = "true"
	}
	if err := s.store.SetSetting(loginEnabledSettingKey, value); err != nil {
		writeError(w, err)
		return
	}
	if body.Enabled {
		// Keep the toggling browser signed in: it just had unrestricted
		// access with login off, and forcing an immediate password prompt
		// here would only confuse. Future sessions still need the password.
		s.issueSession(w, r)
	}
	writeJSON(w, 200, s.loginSettingsPayload())
}

func (s *Server) authStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{
		"enabled":       s.loginEffectivelyEnabled(),
		"passwordSet":   s.loginPasswordSet(),
		"authenticated": s.authenticated(r),
	})
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if !s.loginPasswordSet() {
		writeJSON(w, 400, map[string]string{"error": "Login is not configured on this server (set KS_LOGIN_PASSWORD)."})
		return
	}
	if s.loginTooManyAttempts(r) {
		writeJSON(w, 429, map[string]string{"error": "Too many failed login attempts. Try again in a few minutes."})
		return
	}
	var body struct {
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	expected := s.cfg.LoginPassword
	if subtle.ConstantTimeCompare([]byte(body.Password), []byte(expected)) != 1 {
		s.recordLoginFailure(r)
		writeJSON(w, 401, map[string]string{"error": "Incorrect password."})
		return
	}
	s.clearLoginFailures(r)
	s.issueSession(w, r)
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(sessionCookieName); err == nil {
		s.dropSession(cookie.Value)
	}
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookieName, Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteLaxMode,
	})
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) issueSession(w http.ResponseWriter, r *http.Request) {
	tokenBytes := make([]byte, 32)
	if _, err := rand.Read(tokenBytes); err != nil {
		return
	}
	token := hex.EncodeToString(tokenBytes)
	s.authMu.Lock()
	if s.sessions == nil {
		s.sessions = map[string]time.Time{}
	}
	s.sessions[token] = time.Now().Add(sessionTTL)
	s.authMu.Unlock()
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		MaxAge:   int(sessionTTL.Seconds()),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   r.TLS != nil,
	})
}

func (s *Server) dropSession(token string) {
	s.authMu.Lock()
	defer s.authMu.Unlock()
	delete(s.sessions, token)
}

func (s *Server) authenticated(r *http.Request) bool {
	cookie, err := r.Cookie(sessionCookieName)
	if err != nil || cookie.Value == "" {
		return false
	}
	s.authMu.Lock()
	defer s.authMu.Unlock()
	expiry, ok := s.sessions[cookie.Value]
	if !ok {
		return false
	}
	if time.Now().After(expiry) {
		delete(s.sessions, cookie.Value)
		return false
	}
	return true
}

func loginClientKey(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (s *Server) loginTooManyAttempts(r *http.Request) bool {
	key := loginClientKey(r)
	cutoff := time.Now().Add(-5 * time.Minute)
	s.authMu.Lock()
	defer s.authMu.Unlock()
	if s.loginFailures == nil {
		s.loginFailures = map[string][]time.Time{}
	}
	attempts := s.loginFailures[key]
	recent := attempts[:0]
	for _, at := range attempts {
		if at.After(cutoff) {
			recent = append(recent, at)
		}
	}
	s.loginFailures[key] = recent
	return len(recent) >= 10
}

func (s *Server) recordLoginFailure(r *http.Request) {
	s.authMu.Lock()
	defer s.authMu.Unlock()
	if s.loginFailures == nil {
		s.loginFailures = map[string][]time.Time{}
	}
	key := loginClientKey(r)
	s.loginFailures[key] = append(s.loginFailures[key], time.Now())
}

func (s *Server) clearLoginFailures(r *http.Request) {
	s.authMu.Lock()
	defer s.authMu.Unlock()
	delete(s.loginFailures, loginClientKey(r))
}

func loginExemptPath(path string) bool {
	switch path {
	case "/api/health", "/api/auth/status", "/api/auth/login":
		return true
	}
	return false
}
