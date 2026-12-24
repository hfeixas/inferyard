package gateway

import (
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// doors slows down whoever tries one key after another. Only different wrong keys count: a tool that keeps sending an
// old one is no guesser. A key that has worked from an address goes on working there whatever others at it do.
type doors struct {
	mu    sync.Mutex
	from  map[string]*tries
	known map[string]bool // address and hash of keys that were right
	now   func() time.Time
}

type tries struct {
	wrong map[string]bool
	n     int
	last  time.Time
}

const (
	freeTries   = 10
	longestWait = time.Minute
	forgetTries = 15 * time.Minute
)

func newDoors() *doors {
	return &doors{from: map[string]*tries{}, known: map[string]bool{}, now: time.Now}
}

// address is who a request is from. A single IPv6 host has a whole /64 to itself.
func address(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	if ip := net.ParseIP(host); ip != nil && ip.To4() == nil {
		return ip.Mask(net.CIDRMask(64, 128)).String()
	}
	return host
}

// knock says how long a key from an address must wait before it is even looked at; 0 when it was looked at.
func (d *doors) knock(from, key string, right func() bool) time.Duration {
	if key == "" {
		return 0
	}
	h := hash(key)
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.known[from+h] {
		return 0 // it may have been removed since, which its own door says
	}
	t, now := d.from[from], d.now()
	if t != nil && now.Sub(t.last) > forgetTries {
		delete(d.from, from)
		t = nil
	}
	if t != nil && t.wrong[h] {
		return 0
	}
	if t != nil && t.n >= freeTries {
		if wait := t.last.Add(min(longestWait, time.Second<<min(t.n-freeTries, 10))).Sub(now); wait > 0 {
			return wait
		}
	}
	if right() {
		if len(d.known) > 10000 {
			clear(d.known)
		}
		d.known[from+h] = true
		return 0
	}
	if t == nil {
		if len(d.from) > 10000 {
			for a, old := range d.from {
				if now.Sub(old.last) > longestWait {
					delete(d.from, a)
				}
			}
		}
		t = &tries{wrong: map[string]bool{}}
		d.from[from] = t
	}
	if len(t.wrong) >= 1000 {
		clear(t.wrong)
	}
	t.wrong[h], t.last = true, now
	t.n++
	return 0
}

func tooMany(w http.ResponseWriter, wait time.Duration) string {
	seconds := int(wait/time.Second) + 1
	w.Header().Set("Retry-After", strconv.Itoa(seconds))
	return fmt.Sprintf("Too many different wrong keys came from this address. Try again in %s.", map[bool]string{true: "a second", false: strconv.Itoa(seconds) + " seconds"}[seconds == 1])
}

// watched puts the doors in front of everything a key opens.
func (g *Gateway) watched(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := keyOf(r)
		p := r.URL.Path
		gemini := strings.HasPrefix(p, "/v1beta/models/") || (r.Method == http.MethodPost && strings.HasPrefix(p, "/v1/models/"))
		if gemini && key == "" {
			key = first(r.Header.Get("X-Goog-Api-Key"), r.URL.Query().Get("key"))
		}
		key = first(key, g.sessionOf(r))
		if p == "/api/session" || !(gemini || apiAt(p) != "" || p == "/metrics" || strings.HasPrefix(p, "/v1/") || strings.HasPrefix(p, "/api/") || strings.HasPrefix(p, "/agent/")) {
			key = "" // the page itself opens for anyone, and signing in knocks for itself
		}
		if wait := g.doors.knock(address(r), key, func() bool { return g.store.knows(key) }); wait > 0 {
			said := tooMany(w, wait)
			if gemini {
				geminiSays(w, 429, said)
				return
			}
			if api := apiAt(p); api != "" || strings.HasPrefix(p, "/v1/") {
				g.refuse(w, api, 429, said)
				return
			}
			http.Error(w, said, 429)
			return
		}
		next.ServeHTTP(w, r)
	})
}
