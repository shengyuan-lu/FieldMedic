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

// signIn asks for a password before changes from the internet, then keeps the
// browser signed in. Its key comes from the password, so changing that signs
// everyone out.
type signIn struct {
	password string
	key      []byte
	mu       sync.Mutex // one guess at a time, and a second's wait after a miss
}

func newSignIn(password string) *signIn {
	k := sha256.Sum256([]byte("fieldmedic session\x00" + password))
	return &signIn{password: password, key: k[:]}
}

// viaProxy is a request Caddy forwarded from the internet. The agent's own port
// is reachable only from the droplet, so the CLI there needs no session.
func viaProxy(r *http.Request) bool { return r.Header.Get("X-Forwarded-For") != "" }

// origin is the dashboard as the viewer reached it, such as https://host.
func origin(r *http.Request) string {
	return cmp.Or(r.Header.Get("X-Forwarded-Proto"), "http") + "://" + r.Host
}

func (s *signIn) allowed(r *http.Request) bool {
	if s.password == "" || !viaProxy(r) {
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
	var body struct{ Password string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&body); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	ok := s.password != "" && subtle.ConstantTimeCompare([]byte(body.Password), []byte(s.password)) == 1
	if !ok {
		time.Sleep(time.Second)
	}
	s.mu.Unlock()
	if !ok {
		http.Error(w, "wrong password", http.StatusUnauthorized)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: s.token(time.Now().Add(sessionFor)), Path: "/",
		MaxAge: int(sessionFor.Seconds()), HttpOnly: true, Secure: strings.HasPrefix(origin(r), "https:"), SameSite: http.SameSiteStrictMode})
	w.WriteHeader(http.StatusNoContent)
}
