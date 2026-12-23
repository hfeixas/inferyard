package gateway

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Session is one browser that is signed in. It has a key of its own, so the admin's isn't left in any browser and one
// session can be ended without the others.
type Session struct {
	Hash    string    `json:"hash"`
	Made    time.Time `json:"made"`
	Expires time.Time `json:"expires,omitzero"`
	Method  string    `json:"method,omitempty"` // key or entra
	Name    string    `json:"name,omitempty"`
	Email   string    `json:"email,omitempty"`
	Subject string    `json:"subject,omitempty"`
	Issuer  string    `json:"issuer,omitempty"`
}

const (
	sessionFor   = 90 * 24 * time.Hour
	mostSessions = 100
	linkFor      = time.Minute
)

func sessionValid(s Session, now time.Time) bool {
	if !s.Expires.IsZero() {
		return now.Before(s.Expires)
	}
	return now.Sub(s.Made) < sessionFor
}

func (st *Store) NewSession() (string, error) {
	return st.NewSessionFor(Session{Method: "key"}, 0)
}

// NewSessionFor signs in a browser as the given identity. ttl 0 uses the usual ninety days; otherwise the session
// ends at ttl.
func (st *Store) NewSessionFor(sess Session, ttl time.Duration) (string, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	key := newKey("iy_session_")
	now := time.Now().UTC()
	st.s.Sessions = slices.DeleteFunc(st.s.Sessions, func(s Session) bool { return !sessionValid(s, now) })
	if n := len(st.s.Sessions); n >= mostSessions {
		st.s.Sessions = slices.Delete(st.s.Sessions, 0, n-mostSessions+1) // the oldest
	}
	sess.Hash, sess.Made = hash(key), now
	if ttl > 0 {
		sess.Expires = now.Add(ttl)
	}
	st.s.Sessions = append(st.s.Sessions, sess)
	return key, st.save()
}

func (st *Store) IsSession(key string) bool {
	st.mu.RLock()
	defer st.mu.RUnlock()
	now := time.Now()
	return slices.ContainsFunc(st.s.Sessions, func(s Session) bool { return sessionValid(s, now) && matches(key, s.Hash) })
}

// SessionFor returns the identity a session was made for, when the session is still valid.
func (st *Store) SessionFor(key string) (Session, bool) {
	if key == "" {
		return Session{}, false
	}
	st.mu.RLock()
	defer st.mu.RUnlock()
	now := time.Now()
	for _, s := range st.s.Sessions {
		if matches(key, s.Hash) && sessionValid(s, now) {
			s.Hash = ""
			return s, true
		}
	}
	return Session{}, false
}

func (st *Store) EndSession(key string) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.s.Sessions = slices.DeleteFunc(st.s.Sessions, func(s Session) bool { return matches(key, s.Hash) })
	return st.save()
}

// EndOthers signs out every browser but the one with this session.
func (st *Store) EndOthers(session string) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.keepSession(session)
	return st.save()
}

func (st *Store) keepSession(key string) {
	st.s.Sessions = slices.DeleteFunc(st.s.Sessions, func(s Session) bool { return !matches(key, s.Hash) })
}

// cookie is the name a browser keeps its session under. Browsers don't tell ports apart, so each gateway has its own:
// signing in to one must not sign anyone out of another on the same machine.
func (g *Gateway) cookie() string { return "inferyard_" + g.identity.Print[:10] }

func (g *Gateway) secureCookie(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") || (g.oidc != nil && strings.HasPrefix(g.oidc.publicURL, "https://"))
}

func (g *Gateway) setSessionCookie(w http.ResponseWriter, r *http.Request, key string, maxAge int) {
	c := &http.Cookie{Name: g.cookie(), Value: key, Path: "/", MaxAge: maxAge, HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: g.secureCookie(r)}
	if maxAge < 0 {
		c.Expires = time.Unix(1, 0)
	}
	http.SetCookie(w, c)
}

func (g *Gateway) signIn(w http.ResponseWriter, r *http.Request) {
	var in struct{ Key, Code string }
	json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in)
	in.Key = strings.TrimSpace(in.Key)
	right := false
	try := func() bool { right = right || g.store.IsAdmin(in.Key) || g.store.useLink(in.Code); return right }
	if wait := g.doors.knock(address(r), first(in.Key, in.Code), try); wait > 0 {
		http.Error(w, tooMany(w, wait), 429)
		return
	}
	if !try() {
		http.Error(w, first(map[bool]string{true: "That link was used already, or is too old. Run inferyard open for a new one."}[in.Code != ""], "That isn't this gateway's admin key."), 401)
		return
	}
	key, err := g.store.NewSession()
	if err != nil {
		http.Error(w, "The gateway couldn't save its settings: "+err.Error(), 500)
		return
	}
	g.setSessionCookie(w, r, key, int(sessionFor.Seconds()))
	w.WriteHeader(204)
}

func (g *Gateway) signOut(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(g.cookie()); err == nil && sameSite(r) {
		g.store.EndSession(c.Value)
	}
	g.setSessionCookie(w, r, "", -1)
	w.WriteHeader(204)
}

// Whoever can write in the gateway's own folder is its owner. "inferyard open" leaves the hash of a code there, and the
// page gives the code back: once, within a minute.

func linkFile(dir string) string { return filepath.Join(dir, "link") }

// NewLink makes a code that signs a browser in to the gateway kept in dir.
func NewLink(dir string) (string, error) {
	code := newKey("")
	return code, os.WriteFile(linkFile(dir), []byte(hash(code)), 0o600)
}

func (st *Store) useLink(code string) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	path := linkFile(filepath.Dir(st.path))
	info, err := os.Stat(path)
	if err != nil || code == "" {
		return false
	}
	want, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	fresh, right := time.Since(info.ModTime()) < linkFor, matches(code, string(want))
	if !fresh || right {
		if os.Remove(path) != nil {
			return false // it would work again
		}
	}
	return fresh && right
}

// Where a running gateway listens, for "inferyard open".

func placeFile(dir string) string { return filepath.Join(dir, "address") }

func SaveAddress(dir, at string) error { return os.WriteFile(placeFile(dir), []byte(at), 0o600) }

func Address(dir string) (string, error) {
	at, err := os.ReadFile(placeFile(dir))
	return strings.TrimSpace(string(at)), err
}
