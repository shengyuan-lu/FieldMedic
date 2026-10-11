package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSessionTokens(t *testing.T) {
	s, now := newSignIn(Login{"admin", "pw"}), time.Now()
	tok := s.token(now.Add(time.Hour))
	if !s.valid(tok, now) {
		t.Fatal("fresh token rejected")
	}
	if s.valid(tok, now.Add(2*time.Hour)) {
		t.Error("expired token accepted")
	}
	exp, mac, _ := strings.Cut(tok, ".")
	if s.valid(exp+"9."+mac, now) || s.valid(exp+".00"+mac[2:], now) || s.valid("junk", now) {
		t.Error("tampered token accepted")
	}
	if newSignIn(Login{"admin", "new password"}).valid(tok, now) {
		t.Error("a new password should sign everyone out")
	}
}

func TestChangesFromTheInternetNeedSigningIn(t *testing.T) {
	a, _, _ := setup(t)
	srv := httptest.NewServer(Handler(a, &fakeFaults{}, nil, Login{"admin", "pw"}))
	defer srv.Close()
	do := func(method, path, body string, proxied bool, cookie *http.Cookie) *http.Response {
		t.Helper()
		req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
		req.Header.Set(csrfHeader, "1")
		if proxied {
			req.Header.Set("X-Forwarded-For", "203.0.113.7")
			req.Header.Set("X-Forwarded-Proto", "https")
		}
		if cookie != nil {
			req.AddCookie(cookie)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp
	}
	if r := do("GET", "/api/faults", "", true, nil); r.StatusCode != http.StatusOK {
		t.Errorf("looking needs no sign-in: %d", r.StatusCode)
	}
	if r := do("POST", "/api/faults/cpu/start", "", true, nil); r.StatusCode != http.StatusUnauthorized {
		t.Errorf("a change from the internet without a session: %d", r.StatusCode)
	}
	if r := do("POST", "/api/faults/cpu/start", "", false, nil); r.StatusCode != http.StatusNoContent {
		t.Errorf("the CLI on the droplet needs no session: %d", r.StatusCode)
	}
	if r := do("POST", "/api/login", `{"user":"admin","password":"wrong"}`, true, nil); r.StatusCode != http.StatusUnauthorized || len(r.Cookies()) != 0 {
		t.Errorf("wrong password: %d %v", r.StatusCode, r.Cookies())
	}
	if r := do("POST", "/api/login", `{"user":"root","password":"pw"}`, true, nil); r.StatusCode != http.StatusUnauthorized {
		t.Errorf("wrong username: %d", r.StatusCode)
	}
	r := do("POST", "/api/login", `{"user":"admin","password":"pw"}`, true, nil)
	if r.StatusCode != http.StatusNoContent || len(r.Cookies()) != 1 {
		t.Fatalf("right password: %d %v", r.StatusCode, r.Cookies())
	}
	c := r.Cookies()[0]
	if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteStrictMode || c.MaxAge != int(sessionFor.Seconds()) {
		t.Errorf("cookie %+v", c)
	}
	if r := do("POST", "/api/faults/cpu/start", "", true, c); r.StatusCode != http.StatusNoContent {
		t.Errorf("signed in: %d", r.StatusCode)
	}
	type sessionState struct {
		Needed, SignedIn bool
		User             string
	}
	session := func(cookie *http.Cookie) (s sessionState) {
		req, _ := http.NewRequest("GET", srv.URL+"/api/session", nil)
		req.Header.Set("X-Forwarded-For", "203.0.113.7")
		if cookie != nil {
			req.AddCookie(cookie)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var raw map[string]any
		json.NewDecoder(resp.Body).Decode(&raw)
		s.Needed, _ = raw["needed"].(bool)
		s.SignedIn, _ = raw["signed_in"].(bool)
		s.User, _ = raw["user"].(string)
		return s
	}
	if s := session(c); !s.Needed || !s.SignedIn || s.User != "admin" {
		t.Errorf("signed in, the session says %+v", s)
	}
	if s := session(nil); !s.Needed || s.SignedIn {
		t.Errorf("signed out, the session says %+v", s)
	}
	if r := do("POST", "/api/logout", "", true, c); r.StatusCode != http.StatusNoContent || len(r.Cookies()) != 1 || r.Cookies()[0].MaxAge >= 0 {
		t.Errorf("logout should delete the cookie: %d %v", r.StatusCode, r.Cookies())
	}
}

func TestNoPasswordNoSignIn(t *testing.T) {
	s := newSignIn(Login{})
	req := httptest.NewRequest("POST", "/api/faults/cpu/start", nil)
	req.Header.Set("X-Forwarded-For", "203.0.113.7")
	if !s.allowed(req) {
		t.Error("without a password, as in local development, changes are open")
	}
}
