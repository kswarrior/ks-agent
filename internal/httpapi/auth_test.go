package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"ks-agent/internal/config"
)

func TestLoginSettingsAndEnforcement(t *testing.T) {
	h := testServer(t)

	// Default: login is available in settings but effectively disabled.
	status := decode[map[string]any](t, request(t, h, "GET", "/api/auth/status", nil))
	if status["enabled"] != false || status["passwordSet"] != false {
		t.Fatalf("default auth status = %#v", status)
	}

	// Without a server password the toggle cannot be enabled.
	rec := request(t, h, "PUT", "/api/settings/login", map[string]any{"enabled": true})
	if rec.Code != 400 {
		t.Fatalf("enable without password should be rejected, got %d: %s", rec.Code, rec.Body.String())
	}

	// With a password configured, the toggle persists and API calls require
	// a session except for the exempt endpoints.
	cfgWithPassword := config.Config{LoginPassword: "secret-pass"}
	h2 := newTestServerWithConfig(t, &cfgWithPassword)
	before := decode[map[string]any](t, request(t, h2, "GET", "/api/auth/status", nil))
	if before["passwordSet"] != true {
		t.Fatalf("password should be set: %#v", before)
	}
	rec = request(t, h2, "PUT", "/api/settings/login", map[string]any{"enabled": true})
	if rec.Code != 200 {
		t.Fatalf("enable login: %d %s", rec.Code, rec.Body.String())
	}
	// The browser that enabled login receives a session cookie, so this
	// follow-up call is authenticated (cookie jar attached to h2).
	settings := decode[map[string]any](t, requestWithClient(t, h2, "GET", "/api/settings/login", nil))
	if settings["enabled"] != true {
		t.Fatalf("login setting not persisted: %#v", settings)
	}

	// A fresh, unauthenticated client is locked out of the API.
	fresh := newTestServerWithConfig(t, &config.Config{LoginPassword: "secret-pass"})
	rec = request(t, fresh, "GET", "/api/projects", nil)
	if rec.Code != 401 {
		t.Fatalf("unauthenticated API call should be 401, got %d", rec.Code)
	}
	if rec := request(t, fresh, "GET", "/api/health", nil); rec.Code != 200 {
		t.Fatalf("health must stay exempt, got %d", rec.Code)
	}
	if rec := request(t, fresh, "GET", "/api/auth/status", nil); rec.Code != 200 {
		t.Fatalf("auth status must stay exempt, got %d", rec.Code)
	}

	// Wrong password is rejected; correct password issues a session that
	// unlocks the API.
	rec = request(t, fresh, "POST", "/api/auth/login", map[string]any{"password": "wrong"})
	if rec.Code != 401 {
		t.Fatalf("wrong password should be 401, got %d", rec.Code)
	}
	rec = request(t, fresh, "POST", "/api/auth/login", map[string]any{"password": "secret-pass"})
	if rec.Code != 200 {
		t.Fatalf("login: %d %s", rec.Code, rec.Body.String())
	}
	cookie := loginCookie(t, rec)
	rec = requestWithCookie(t, fresh, "GET", "/api/projects", cookie)
	if rec.Code != 200 {
		t.Fatalf("authenticated API call failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = requestWithCookie(t, fresh, "POST", "/api/auth/logout", cookie)
	if rec.Code != 200 {
		t.Fatalf("logout: %d %s", rec.Code, rec.Body.String())
	}
	rec = requestWithCookie(t, fresh, "GET", "/api/projects", cookie)
	if rec.Code != 401 {
		t.Fatalf("call after logout should be 401, got %d", rec.Code)
	}

	// Turning login back off (authenticated) reopens the API.
	rec = requestWithCookie(t, fresh, "POST", "/api/auth/login", map[string]any{"password": "secret-pass"})
	if rec.Code != 200 {
		t.Fatalf("re-login: %d", rec.Code)
	}
	cookie = loginCookie(t, rec)
	rec = requestWithCookie(t, fresh, "PUT", "/api/settings/login", map[string]any{"enabled": false})
	if rec.Code != 200 {
		t.Fatalf("disable login: %d %s", rec.Code, rec.Body.String())
	}
	rec = request(t, fresh, "GET", "/api/projects", nil)
	if rec.Code != 200 {
		t.Fatalf("API should be open again after disabling login, got %d", rec.Code)
	}
}

func loginCookie(t *testing.T, rec *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name == sessionCookieName {
			return cookie
		}
	}
	t.Fatalf("no session cookie in response: %s", rec.Body.String())
	return nil
}

func requestWithCookie(t *testing.T, h http.Handler, method, path string, cookie *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	var body *http.Request
	body = httptest.NewRequest(method, path, nil)
	body.Header.Set("content-type", "application/json")
	if cookie != nil {
		body.AddCookie(&http.Cookie{Name: cookie.Name, Value: cookie.Value})
	}
	h.ServeHTTP(rec, body)
	return rec
}


