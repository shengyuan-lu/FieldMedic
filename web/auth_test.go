package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

var team = Users{"shengyuan": "pw-s", "angela": "pw-a"}

func TestParseUsers(t *testing.T) {
	u := ParseUsers(" shengyuan:pw-s , angela:pw:with:colons,broken,:nouser,nopw: ")
	if len(u) != 2 || u["shengyuan"] != "pw-s" || u["angela"] != "pw:with:colons" {
		t.Fatalf("%v", u)
	}
	if len(ParseUsers("")) != 0 {
		t.Fatal("no users from an empty setting")
	}
}

func TestSessionTokens(t *testing.T) {
	s, now := &signIn{users: team}, time.Now()
	tok := s.token("angela", now.Add(time.Hour))
	if user, ok := s.valid(tok, now); !ok || user != "angela" {
		t.Fatalf("fresh token: %q %v", user, ok)
	}
	if _, ok := s.valid(tok, now.Add(2*time.Hour)); ok {
		t.Error("expired token accepted")
	}
	if _, ok := s.valid(strings.Replace(tok, "angela", "shengyuan", 1), now); ok {
		t.Error("a token rewritten to another user was accepted")
	}
	if _, ok := s.valid(tok[:len(tok)-2]+"00", now); ok {
		t.Error("tampered token accepted")
	}
	for _, junk := range []string{"", "junk", "angela.x.y", "nobody.9999999999.abc"} {
		if _, ok := s.valid(junk, now); ok {
			t.Errorf("%q accepted", junk)
		}
	}
	changed := &signIn{users: Users{"shengyuan": "pw-s", "angela": "new"}}
	if _, ok := changed.valid(tok, now); ok {
		t.Error("angela's new password should sign her out")
	}
	if _, ok := changed.valid(s.token("shengyuan", now.Add(time.Hour)), now); !ok {
		t.Error("angela's new password shouldn't sign shengyuan out")
	}
}

func TestChangesFromTheInternetNeedSigningIn(t *testing.T) {
	a, _, _ := setup(t)
	srv := httptest.NewServer(Handler(a, &fakeFaults{}, nil, team))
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
		return resp
	}
	status := func(r *http.Response) int { r.Body.Close(); return r.StatusCode }
	session := func(cookie *http.Cookie) (s struct {
		Needed bool
		User   string
	}) {
		r := do("GET", "/api/session", "", true, cookie)
		defer r.Body.Close()
		json.NewDecoder(r.Body).Decode(&s)
		return s
	}

	if c := status(do("GET", "/api/faults", "", true, nil)); c != http.StatusOK {
		t.Errorf("looking needs no sign-in: %d", c)
	}
	if c := status(do("POST", "/api/faults/cpu/start", "", true, nil)); c != http.StatusUnauthorized {
		t.Errorf("a change from the internet without a session: %d", c)
	}
	if c := status(do("POST", "/api/faults/cpu/start", "", false, nil)); c != http.StatusNoContent {
		t.Errorf("the CLI on the droplet needs no session: %d", c)
	}
	for _, wrong := range []string{`{"user":"angela","password":"pw-s"}`, `{"user":"admin","password":"pw-a"}`} {
		if r := do("POST", "/api/login", wrong, true, nil); status(r) != http.StatusUnauthorized || len(r.Cookies()) != 0 {
			t.Errorf("%s: %d %v", wrong, r.StatusCode, r.Cookies())
		}
	}
	if s := session(nil); !s.Needed || s.User != "" {
		t.Errorf("signed out: %+v", s)
	}
	r := do("POST", "/api/login", `{"user":"angela","password":"pw-a"}`, true, nil)
	if status(r) != http.StatusNoContent || len(r.Cookies()) != 1 {
		t.Fatalf("angela's login: %d %v", r.StatusCode, r.Cookies())
	}
	c := r.Cookies()[0]
	if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteStrictMode || c.MaxAge != int(sessionFor.Seconds()) {
		t.Errorf("cookie %+v", c)
	}
	if s := session(c); s.User != "angela" {
		t.Errorf("signed in, the session says %+v", s)
	}
	if code := status(do("POST", "/api/faults/cpu/start", "", true, c)); code != http.StatusNoContent {
		t.Errorf("signed in: %d", code)
	}
	if r := do("POST", "/api/logout", "", true, c); status(r) != http.StatusNoContent || len(r.Cookies()) != 1 || r.Cookies()[0].MaxAge >= 0 {
		t.Errorf("logout should delete the cookie: %d %v", r.StatusCode, r.Cookies())
	}
}

func TestNoUsersNoSignIn(t *testing.T) {
	req := httptest.NewRequest("POST", "/api/faults/cpu/start", nil)
	req.Header.Set("X-Forwarded-For", "203.0.113.7")
	if !(&signIn{}).allowed(req) {
		t.Error("without users, as in local development, changes are open")
	}
}
