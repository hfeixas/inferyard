package gateway

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Tell is a web address that hears when a name can't be answered, or is again.
type Tell struct {
	URL    string `json:"url"`
	Models bool   `json:"models"` // every model too, not only names
	// NoLimits leaves out limits that are nearly reached, and keys that end soon.
	NoLimits bool `json:"noLimits,omitempty"`
}

// Change is one thing that is told.
type Change struct {
	Kind    string    `json:"kind"` // name, model, limit, key or ending
	Name    string    `json:"name"`
	Machine string    `json:"machine,omitempty"`
	State   string    `json:"state"` // ready, fallback or down; near or full
	Text    string    `json:"text"`
	Since   time.Time `json:"since"`
}

const (
	// steadyFor is how long a change must hold before anyone is told. A server that restarts is not news.
	steadyFor = 30 * time.Second
	lookAgain = 3 * time.Second
)

// tryAfter are the waits before each try to deliver a message.
var tryAfter = []time.Duration{0, 2 * time.Second, 30 * time.Second, 2 * time.Minute}

// thing is a name or a model that is watched. What was last said of it survives a restart, so nothing is said twice.
type thing struct {
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	Place   string `json:"place,omitempty"` // of a model, with its machine's id and name
	Owner   string `json:"owner,omitempty"`
	Machine string `json:"machine,omitempty"`
	Told    string `json:"told"`
	Most    int64  `json:"most,omitempty"` // of a limit: how high it is, and the day or month it was told of
	Term    int    `json:"term,omitempty"` // of an ending: the day it is on

	state, text  string
	scope, limit string    // whose limit it is, and which
	since        time.Time // when it stopped being as told
}

type watcher struct {
	path string
	mu   sync.Mutex
	all  map[string]*thing
	new  bool // what is true now needs no telling
	last sent
	post chan []Change
}

// sent is how the latest message fared.
type sent struct {
	At    time.Time `json:"at,omitzero"`
	Error string    `json:"error,omitempty"`
}

func newWatcher(dir string) *watcher {
	w := &watcher{path: filepath.Join(dir, "told.json"), all: map[string]*thing{}, post: make(chan []Change, 64)}
	if data, err := os.ReadFile(w.path); err == nil {
		if json.Unmarshal(data, &w.all) != nil || w.all == nil {
			w.all = map[string]*thing{}
		}
		maps.DeleteFunc(w.all, func(_ string, t *thing) bool { return t == nil })
	}
	return w
}

// renew forgets what was told, because someone else is told from now on.
func (w *watcher) renew() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.all, w.new, w.last = map[string]*thing{}, true, sent{}
}

// watch looks every few seconds, and tells what has changed and stayed so.
func (g *Gateway) watch(ctx context.Context) {
	go g.deliver(ctx)
	tick := time.NewTicker(lookAgain)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			if err := g.fleet.remember(); err != nil {
				g.log.Warn("the machines can't be written down for after a restart", "err", err)
			}
			g.lookAt(now)
		}
	}
}

func (g *Gateway) lookAt(now time.Time) {
	to := g.store.Tell()
	if to.URL == "" {
		return
	}
	if said := g.watcher.look(now, g.signs(to)); len(said) > 0 {
		select {
		case g.watcher.post <- said:
		default:
			g.log.Warn("a message was dropped, because many wait to be sent")
		}
	}
}

// signs says how each name is doing, how near each limit is, and each model that was seen to answer, unless someone took it
// away on purpose.
func (g *Gateway) signs(to Tell) map[string]thing {
	all, out, names := g.fleet.backends(), map[string]thing{}, []NameView(nil)
	for _, a := range g.store.Aliases() {
		v := g.doing(a, all)
		names = append(names, v)
		t := thing{Kind: "name", Name: a.Name, state: v.State}
		at := v.Model + " on " + v.Machine
		switch v.State {
		case nameFull, nameReady:
			t.state, t.text = nameReady, a.Name+" is back. "+at+" answers."
		case nameFallback:
			t.text = a.Name + " is on its fallback, " + at + ". " + v.Why
		case nameSpent:
			t.state, t.text = nameDown, a.Name+" can't answer. "+v.Why
		default:
			t.text = a.Name + " can't answer. " + v.Why
		}
		out["name "+a.Name] = t
	}
	endings(names, g.gate.now(), out)
	if !to.NoLimits {
		g.nearing(g.gate.now(), out)
	}
	if !to.Models {
		return out
	}
	for _, b := range all {
		if !b.cloud() {
			t := thing{Kind: "model", Name: b.model.ID, Place: b.place, Owner: b.machine, Machine: b.name, state: nameReady, text: b.model.ID + " on " + b.name + " is back."}
			if rest := g.health.resting(b.key()); rest != "" {
				t.state, t.text = nameDown, b.model.ID+" on "+b.name+" isn't answering. "+rest
			}
			out["model "+b.key()] = t
		}
	}
	g.watcher.mu.Lock()
	defer g.watcher.mu.Unlock()
	for id, known := range g.watcher.all {
		if _, here := out[id]; here || known.Kind != "model" || !g.store.joined(known.Owner) || !g.store.shared(known.Place, true) {
			continue
		}
		t := *known
		t.state, t.text = nameDown, known.Name+" on "+known.Machine+" has stopped."
		if !g.fleet.online(known.Owner) {
			t.text = known.Machine + " is offline, and " + known.Name + " with it."
		}
		out[id] = t
	}
	return out
}

// look compares what is with what was told, and returns what has been different for long enough.
func (w *watcher) look(now time.Time, signs map[string]thing) (said []Change) {
	w.mu.Lock()
	defer w.mu.Unlock()
	changed := w.new
	for id := range w.all {
		if _, still := signs[id]; !still { // no longer anyone's concern
			delete(w.all, id)
			changed = true
		}
	}
	for _, id := range slices.Sorted(maps.Keys(signs)) {
		is, was := signs[id], w.all[id]
		if was == nil {
			told := is.state
			if (is.Kind == "name" || is.Kind == "ending") && !w.new {
				told = nameReady // a name is made to be answered, and to go on being so
			}
			t := is
			t.Told = told
			was, w.all[id], changed = &t, &t, true
		}
		quiet := is.state == was.Told
		if is.Kind == "limit" || is.Kind == "key" || is.Kind == "ending" {
			var again bool
			quiet, again = was.settled(is)
			changed = changed || again
		}
		if quiet {
			was.since = time.Time{}
			continue
		}
		if was.since.IsZero() {
			was.since = now
		}
		if now.Sub(was.since) >= steadyFor {
			said = append(said, Change{Kind: is.Kind, Name: is.Name, Machine: is.Machine, State: is.state, Text: strings.TrimSpace(is.text), Since: was.since.UTC().Truncate(time.Second)})
			was.Told, was.since, changed = is.state, time.Time{}, true
		}
	}
	if w.new = false; changed {
		if data, err := json.Marshal(w.all); err == nil {
			replace(w.path, data)
		}
	}
	return said
}

// deliver sends messages one after another, so that "down" never arrives after "back".
func (g *Gateway) deliver(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case said := <-g.watcher.post:
			var err error
			for _, wait := range tryAfter {
				select {
				case <-ctx.Done():
					return
				case <-time.After(wait):
				}
				if err = g.send(ctx, g.store.Tell().URL, said); err == nil {
					break
				}
			}
			if err != nil {
				g.log.Warn("a message could not be sent", "err", err)
			}
		}
	}
}

var courier = &http.Client{Timeout: 10 * time.Second}

// letter writes what changed the way the place it goes to shows it. Any other gets the text and the changes one by one.
func letter(host string, said []Change) (body []byte, kind string) {
	lines := make([]string, len(said))
	for i, c := range said {
		lines[i] = c.Text
	}
	text := strings.Join(lines, "\n")
	of := func(domain string) bool { return host == domain || strings.HasSuffix(host, "."+domain) }
	var v any
	switch {
	case of("ntfy.sh"):
		return []byte(text), "text/plain; charset=utf-8"
	case of("discord.com"), of("discordapp.com"): // a name must not call everyone
		if r := []rune(text); len(r) > 1900 {
			text = string(r[:1900]) + "…"
		}
		v = map[string]any{"content": text, "allowed_mentions": map[string]any{"parse": []string{}}}
	case of("slack.com"):
		v = map[string]any{"text": strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(text)}
	case of("chat.googleapis.com"): // it refuses fields it doesn't know
		v = map[string]any{"text": text}
	default:
		v = map[string]any{"text": text, "changes": said}
	}
	body, _ = json.Marshal(v)
	return body, "application/json"
}

// send posts what changed.
func (g *Gateway) send(ctx context.Context, to string, said []Change) (err error) {
	if to == "" {
		return nil // nobody wants it any more
	}
	defer func() {
		g.watcher.mu.Lock()
		defer g.watcher.mu.Unlock()
		if g.watcher.last = (sent{At: time.Now().UTC().Truncate(time.Second)}); err != nil {
			g.watcher.last.Error = err.Error()
		}
	}()
	u, err := url.Parse(to)
	if err != nil {
		return errors.New("the address can't be read")
	}
	body, kind := letter(u.Hostname(), said)
	req, err := http.NewRequestWithContext(ctx, "POST", to, bytes.NewReader(body))
	if err != nil {
		return errors.New("the address can't be read")
	}
	req.Header.Set("Content-Type", kind)
	res, err := courier.Do(req)
	if err != nil {
		var whole *url.Error
		if errors.As(err, &whole) { // its words hold the whole address, which is often a secret
			err = whole.Err
		}
		return fmt.Errorf("%s could not be reached: %w", req.URL.Host, err)
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		more, _ := io.ReadAll(io.LimitReader(res.Body, 200))
		return fmt.Errorf("%s answered %d: %s", req.URL.Host, res.StatusCode, cmp.Or(strings.Join(strings.Fields(string(more)), " "), http.StatusText(res.StatusCode)))
	}
	return nil
}

// tell is how the page sets the address, and tries it.
func (g *Gateway) tell(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case "PUT":
		var in Tell
		if json.NewDecoder(r.Body).Decode(&in) != nil {
			http.Error(w, "say which address", 400)
			return
		}
		if in.URL = strings.TrimSpace(in.URL); in.URL != "" {
			if u, err := url.Parse(in.URL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
				http.Error(w, "The address must start with https:// or http://.", 400)
				return
			}
		}
		was := g.store.Tell()
		if bad(w, g.store.SetTell(in)) {
			return
		}
		if was.URL != in.URL {
			g.watcher.renew()
		}
	case "POST":
		to := g.store.Tell()
		if to.URL == "" {
			http.Error(w, "There is no address yet.", 400)
			return
		}
		if err := g.send(r.Context(), to.URL, []Change{{Kind: "test", State: nameReady, Text: "Inferyard can reach you here. You will hear when a name can't answer, when it is back, and when a limit is nearly used up.", Since: time.Now().UTC().Truncate(time.Second)}}); err != nil {
			http.Error(w, "It didn't arrive: "+err.Error()+".", 502)
			return
		}
	}
	g.watcher.mu.Lock()
	last := g.watcher.last
	g.watcher.mu.Unlock()
	reply(w, struct {
		Tell
		Last sent `json:"last,omitzero"`
	}{g.store.Tell(), last})
}
