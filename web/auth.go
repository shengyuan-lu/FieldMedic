package web

import (
	"cmp"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	sessionCookie = "fieldmedic_session"
	sessionFor    = 30 * 24 * time.Hour
)

// Login is who may change things from the internet; an empty Password lets anyone.
type Login struct{ User, Password string }

// signIn asks for the login before changes from the internet, then keeps the
// browser signed in. Its key comes from the login, so changing that signs
// everyone out.
type signIn struct {
	Login
	key []byte
	mu  sync.Mutex // one guess at a time, and a second's wait after a miss
}

func newSignIn(l Login) *signIn {
	k := sha256.Sum256([]byte("fieldmedic session\x00" + l.User + "\x00" + l.Password))
	return &signIn{Login: l, key: k[:]}
}

// viaProxy is a request Caddy forwarded from the internet. The agent's own port
// is reachable only from the droplet, so the CLI there needs no session.
func viaProxy(r *http.Request) bool { return r.Header.Get("X-Forwarded-For") != "" }

// origin is the dashboard as the viewer reached it, such as https://host.
func origin(r *http.Request) string {
	return cmp.Or(r.Header.Get("X-Forwarded-Proto"), "http") + "://" + r.Host
}

// needed is whether r's changes take signing in.
func (s *signIn) needed(r *http.Request) bool { return s.Password != "" && viaProxy(r) }

func (s *signIn) allowed(r *http.Request) bool {
	if !s.needed(r) {
		return true
	}
	c, err := r.Cookie(sessionCookie)
	return err == nil && s.valid(c.Value, time.Now())
}

// token is a session's expiry and its MAC.
func (s *signIn) token(until time.Time) string {
	exp := strconv.FormatInt(until.Unix(), 10)
	return exp + "." + s.mac(exp)
}

func (s *signIn) valid(token string, now time.Time) bool {
	exp, mac, ok := strings.Cut(token, ".")
	secs, err := strconv.ParseInt(exp, 10, 64)
	return ok && err == nil && now.Unix() < secs && hmac.Equal([]byte(mac), []byte(s.mac(exp)))
}

func (s *signIn) mac(msg string) string {
	h := hmac.New(sha256.New, s.key)
	h.Write([]byte(msg))
	return hex.EncodeToString(h.Sum(nil))
}

func (s *signIn) login(w http.ResponseWriter, r *http.Request) {
	var body Login
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&body); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	ok := s.Password != "" && subtle.ConstantTimeCompare([]byte(body.User), []byte(s.User)) == 1 &&
		subtle.ConstantTimeCompare([]byte(body.Password), []byte(s.Password)) == 1
	if !ok {
		time.Sleep(time.Second)
	}
	s.mu.Unlock()
	if !ok {
		http.Error(w, "wrong username or password", http.StatusUnauthorized)
		return
	}
	setSession(w, r, s.token(time.Now().Add(sessionFor)), int(sessionFor.Seconds()))
	w.WriteHeader(http.StatusNoContent)
}

func (s *signIn) logout(w http.ResponseWriter, r *http.Request) {
	setSession(w, r, "", -1)
	w.WriteHeader(http.StatusNoContent)
}

// setSession sets the cookie for maxAge seconds, or with a negative one deletes it.
func setSession(w http.ResponseWriter, r *http.Request, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: value, Path: "/", MaxAge: maxAge,
		HttpOnly: true, Secure: strings.HasPrefix(origin(r), "https:"), SameSite: http.SameSiteStrictMode})
}
