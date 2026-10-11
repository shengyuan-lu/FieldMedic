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

// Users are who may change things from the internet, by name with their
// passwords; with none, anyone may.
type Users map[string]string

// ParseUsers reads "name:password,name:password".
func ParseUsers(s string) Users {
	u := Users{}
	for _, pair := range strings.Split(s, ",") {
		if name, pw, ok := strings.Cut(strings.TrimSpace(pair), ":"); ok && name != "" && pw != "" {
			u[name] = pw
		}
	}
	return u
}

// signIn asks for a login before changes from the internet, then keeps the
// browser signed in. Each session is signed with a key from its user's
// password, so changing that signs only that user out.
type signIn struct {
	users Users
	mu    sync.Mutex // one guess at a time, and a second's wait after a miss
}

// viaProxy is a request Caddy forwarded from the internet. The agent's own port
// is reachable only from the droplet, so the CLI there needs no session.
func viaProxy(r *http.Request) bool { return r.Header.Get("X-Forwarded-For") != "" }

// origin is the dashboard as the viewer reached it, such as https://host.
func origin(r *http.Request) string {
	return cmp.Or(r.Header.Get("X-Forwarded-Proto"), "http") + "://" + r.Host
}

// needed is whether r's changes take signing in.
func (s *signIn) needed(r *http.Request) bool { return len(s.users) > 0 && viaProxy(r) }

// user is who r's session belongs to, or "" without a valid one.
func (s *signIn) user(r *http.Request) string {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return ""
	}
	user, _ := s.valid(c.Value, time.Now())
	return user
}

func (s *signIn) allowed(r *http.Request) bool { return !s.needed(r) || s.user(r) != "" }

// token is a session: its user, its expiry, and a MAC over both.
func (s *signIn) token(user string, until time.Time) string {
	msg := user + "." + strconv.FormatInt(until.Unix(), 10)
	return msg + "." + s.mac(user, msg)
}

func (s *signIn) valid(token string, now time.Time) (user string, ok bool) {
	i := strings.LastIndex(token, ".")
	if i < 0 {
		return "", false
	}
	msg, mac := token[:i], token[i+1:]
	user, exp, _ := strings.Cut(msg, ".")
	secs, err := strconv.ParseInt(exp, 10, 64)
	if _, known := s.users[user]; !known || err != nil || now.Unix() >= secs || !hmac.Equal([]byte(mac), []byte(s.mac(user, msg))) {
		return "", false
	}
	return user, true
}

func (s *signIn) mac(user, msg string) string {
	key := sha256.Sum256([]byte("fieldmedic session\x00" + user + "\x00" + s.users[user]))
	h := hmac.New(sha256.New, key[:])
	h.Write([]byte(msg))
	return hex.EncodeToString(h.Sum(nil))
}

func (s *signIn) login(w http.ResponseWriter, r *http.Request) {
	var body struct{ User, Password string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&body); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	want, known := s.users[body.User]
	ok := known && subtle.ConstantTimeCompare([]byte(body.Password), []byte(want)) == 1
	if !ok {
		time.Sleep(time.Second)
	}
	s.mu.Unlock()
	if !ok {
		http.Error(w, "wrong username or password", http.StatusUnauthorized)
		return
	}
	setSession(w, r, s.token(body.User, time.Now().Add(sessionFor)), int(sessionFor.Seconds()))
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
