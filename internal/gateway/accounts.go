package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hfeixas/inferyard/internal/detect"
)

// accountID begins the id of a cloud's account, which stands among the machines. No machine may join with one like it.
const accountID = "cloud:"

const (
	accountPort = 443
	// relist is how often a cloud is asked for its models. That costs nothing.
	relist = 30 * time.Minute
)

// cloud is an account at one, which the gateway asks itself. Its key is kept in accounts.json, which only the gateway's
// user can read. It goes to that cloud and nowhere else: not to the page, not into the log, not into an answer.
type cloud struct {
	Name     string         `json:"name"`
	Provider string         `json:"provider"`
	Base     string         `json:"base"`
	Key      string         `json:"key,omitempty"`
	Added    time.Time      `json:"added"`
	APIs     []string       `json:"apis"`
	Models   []detect.Model `json:"models"` // as last listed, so that they are there at once after a restart
	Checked  time.Time      `json:"checked"`
	Refused  bool           `json:"refused,omitempty"`
	Why      string         `json:"why,omitempty"`

	next  time.Time
	fails int
}

func (a *cloud) id() string { return accountID + a.Name }

func (a *cloud) provider() *detect.Provider {
	if p := detect.ProviderOf(a.Provider); p != nil {
		return p
	}
	return detect.ProviderOf("other")
}

type accounts struct {
	g    *Gateway
	path string
	mu   sync.Mutex
	all  []*cloud
	soon chan struct{}
}

func openAccounts(dir string, g *Gateway) (*accounts, error) {
	c := &accounts{g: g, path: filepath.Join(dir, "accounts.json"), soon: make(chan struct{}, 1)}
	data, err := os.ReadFile(c.path)
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err == nil {
		err = json.Unmarshal(data, &c.all)
	}
	if err != nil { // the error of a file that can't be read as JSON may quote it
		return nil, fmt.Errorf("%s can't be read. Restore it from a backup, or remove it and add the clouds again", c.path)
	}
	for _, a := range c.all {
		c.seat(a)
	}
	return c, nil
}

func (c *accounts) save() error {
	data, err := json.MarshalIndent(c.all, "", "  ")
	if err != nil {
		return err
	}
	return replace(c.path, data)
}

// seat shows the fleet what an account offers.
func (c *accounts) seat(a *cloud) {
	s := detect.Server{Port: accountPort, Engine: a.Provider, State: detect.Ready, Why: a.Why, Cloud: true, APIs: a.APIs, Models: a.Models}
	if a.Refused {
		s.State = detect.NeedsKey
	}
	c.g.fleet.seat(a.id(), a.Name, s, &door{c: c, name: a.Name, p: a.provider(), base: a.Base, key: a.Key})
}

func (c *accounts) find(name string) *cloud {
	if i := slices.IndexFunc(c.all, func(a *cloud) bool { return a.Name == name }); i >= 0 {
		return c.all[i]
	}
	return nil
}

// keepUp asks each cloud for its models now and then, until ctx ends.
func (c *accounts) keepUp(ctx context.Context) {
	tick := time.NewTicker(20 * time.Second)
	defer tick.Stop()
	for {
		c.mu.Lock()
		var due []string
		for _, a := range c.all {
			if time.Now().After(a.next) {
				due = append(due, a.Name)
			}
		}
		c.mu.Unlock()
		var each sync.WaitGroup
		for _, name := range due {
			each.Go(func() { c.check(ctx, name) })
		}
		each.Wait()
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-c.soon:
		}
	}
}

// hurry has one account looked at now, or all of them when name is empty.
func (c *accounts) hurry(name string) {
	c.mu.Lock()
	for _, a := range c.all {
		if name == "" || a.Name == name {
			a.next = time.Time{}
		}
	}
	c.mu.Unlock()
	select {
	case c.soon <- struct{}{}:
	default:
	}
}

func (c *accounts) check(ctx context.Context, name string) {
	c.mu.Lock()
	a := c.find(name)
	if a == nil {
		c.mu.Unlock()
		return
	}
	was, p := *a, a.provider()
	c.mu.Unlock()
	s, err := p.Open(ctx, was.Base, was.Key)
	if ctx.Err() != nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if a = c.find(name); a == nil || a.Key != was.Key || a.Base != was.Base {
		return // it was removed or given another key meanwhile
	}
	a.next = time.Now().Add(relist)
	switch {
	case err == nil:
		a.take(s)
	case errors.Is(err, detect.ErrKey):
		a.Refused, a.fails, a.Why = true, 0, told(p, a.Base, err)+" Give it a new one."
	default: // what it had is most likely still there
		a.fails++
		a.next = time.Now().Add(min(relist, time.Minute<<min(a.fails-1, 10)))
		a.Why = told(p, a.Base, err)
	}
	if was.Refused && !a.Refused {
		c.g.health.clear(place(a.id(), accountPort))
	}
	if was.Why != a.Why {
		c.g.log.Info("a cloud was asked for its models", "cloud", a.Name, "models", len(a.Models), "why", a.Why)
	}
	if err := c.save(); err != nil {
		c.g.log.Error("a cloud's models could not be kept", "err", err)
	}
	c.seat(a)
}

func (a *cloud) take(s detect.Server) {
	a.APIs, a.Models, a.Checked, a.Refused, a.Why, a.fails = s.APIs, s.Models, time.Now().UTC().Truncate(time.Second), false, "", 0
	a.next = time.Now().Add(relist)
}

// told says what went wrong with a cloud, in a sentence.
func told(p *detect.Provider, base string, err error) string {
	who := p.Name
	if p.ID == "other" {
		who = "The cloud"
		if u, e := url.Parse(base); e == nil && u.Host != "" {
			who = u.Host
		}
	}
	said := err.Error()
	if rest, ok := strings.CutPrefix(said, "it "); ok {
		return who + " " + rest + "."
	}
	return strings.ToUpper(said[:1]) + said[1:] + "."
}

// How it is asked -----------------------------------------------------------------------------------------------------

// door takes requests to a cloud the way a machine's agent takes them to its servers: it knows the address and the key.
type door struct {
	c         *accounts
	name      string
	p         *detect.Provider
	base, key string
}

// errorSize is how much of a refusal is read to see what it is about.
const errorSize = 64 << 10

// broke is how clouds say that an account has no money left: some call it a bad request, some a busy moment.
var broke = regexp.MustCompile(`(?i)insufficient[_ ](user[_ ])?(quota|balance|credit|funds)|exceeded_current_quota|credit balance is too low`)

func (d *door) RoundTrip(r *http.Request) (*http.Response, error) {
	_, path, ok := strings.Cut(r.URL.Path, fmt.Sprintf("/s/%d/v1/", accountPort))
	if !ok {
		return nil, errors.New("a cloud has no such address")
	}
	to, err := url.Parse(d.base + "/" + path)
	if err != nil {
		return nil, err
	}
	out := r.Clone(r.Context())
	out.URL, out.Host = to, ""
	for _, h := range []string{"Authorization", "X-Api-Key", "Api-Key", "Cookie"} {
		out.Header.Del(h)
	}
	d.p.Sign(out.Header, d.key)
	res, err := detect.Clouds.RoundTrip(out)
	if err != nil {
		return nil, err
	}
	res.Header.Del("X-Inferyard-Down") // only an agent says that
	switch {
	case res.StatusCode >= 300 && res.StatusCode < 400:
		res.Body.Close()
		return nil, errors.New("it sends requests elsewhere, and the key may not go there")
	case res.StatusCode >= 400:
		d.read(res)
	}
	return res, nil
}

// read makes a refusal mean the same whichever cloud it is from: 401 for its key and 402 for its account's money. What
// a cloud says may hold the key it was given, so that is taken out.
func (d *door) read(res *http.Response) {
	said, _ := io.ReadAll(io.LimitReader(res.Body, errorSize))
	res.Body.Close()
	switch {
	case detect.RefusesKey(res.StatusCode, said):
		res.StatusCode = 401
		said, _ = json.Marshal(map[string]any{"error": map[string]string{"type": "authentication_error",
			"message": told(d.p, d.base, detect.ErrKey) + " Give it a new one on the gateway's Machines page."}})
		res.Header.Set("Content-Type", "application/json")
		d.c.doubt(d.name, d.key)
	case (res.StatusCode == 400 || res.StatusCode == 403 || res.StatusCode == 429) && broke.Match(said):
		res.StatusCode = 402
	}
	if d.key != "" {
		said = bytes.ReplaceAll(said, []byte(d.key), []byte("[key]"))
	}
	res.Body, res.ContentLength = io.NopCloser(bytes.NewReader(said)), int64(len(said))
	res.Header.Del("Content-Length")
}

// doubt looks at an account whose key was just refused, unless that is known.
func (c *accounts) doubt(name, key string) {
	c.mu.Lock()
	a := c.find(name)
	known := a == nil || a.Key != key || a.Refused || time.Since(a.next.Add(-relist)) < 10*time.Second
	c.mu.Unlock()
	if !known {
		c.hurry(name)
	}
}

// What the page asks ----------------------------------------------------------------------------------------------------

// AccountView is an account without its key.
type AccountView struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Provider string    `json:"provider"`
	Base     string    `json:"base"`
	Hint     string    `json:"hint,omitempty"` // how the key ends
	Added    time.Time `json:"added"`
	Checked  time.Time `json:"checked"`
	Models   int       `json:"models"`
	Refused  bool      `json:"refused,omitempty"`
	Why      string    `json:"why,omitempty"`
}

func (a *cloud) view() AccountView {
	v := AccountView{ID: a.id(), Name: a.Name, Provider: a.Provider, Base: a.Base, Added: a.Added, Checked: a.Checked, Models: len(a.Models), Refused: a.Refused, Why: a.Why}
	if len(a.Key) >= 20 {
		v.Hint = a.Key[len(a.Key)-4:]
	}
	return v
}

func (c *accounts) list(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	all := []AccountView{}
	for _, a := range c.all {
		all = append(all, a.view())
	}
	c.mu.Unlock()
	reply(w, map[string]any{"providers": detect.Providers, "accounts": all})
}

var accountName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

// cleanKey takes a key as it was pasted.
func cleanKey(typed string) (string, error) {
	key := strings.TrimSpace(typed)
	if len(key) > 7 && strings.EqualFold(key[:7], "Bearer ") {
		key = strings.TrimSpace(key[7:])
	}
	if len(key) > 4096 || strings.ContainsFunc(key, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return "", errors.New("That isn't a key: it has spaces or other characters that no key has.")
	}
	return key, nil
}

type accountInput struct{ Provider, Name, Base, Key string }

func readAccount(w http.ResponseWriter, r *http.Request) (in accountInput, ok bool) {
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in) != nil {
		http.Error(w, "The request could not be read.", 400)
		return in, false
	}
	key, err := cleanKey(in.Key)
	in.Key = key
	return in, !bad(w, err)
}

// add takes an account once its cloud has accepted the key.
func (c *accounts) add(w http.ResponseWriter, r *http.Request) {
	in, ok := readAccount(w, r)
	if !ok {
		return
	}
	p := detect.ProviderOf(in.Provider)
	if p == nil {
		http.Error(w, "Say which cloud.", 400)
		return
	}
	base, err := p.At(in.Base)
	if bad(w, err) {
		return
	}
	if in.Key == "" && p.ID != "other" {
		http.Error(w, "Paste a key from "+p.Name+".", 400)
		return
	}
	name := strings.ToLower(strings.TrimSpace(in.Name))
	if name == "" {
		name = p.ID
	}
	taken := func() string {
		switch {
		case !accountName.MatchString(name):
			return "A name is up to 40 letters, digits and hyphens."
		case c.find(name) != nil:
			return fmt.Sprintf("There is a cloud called %s already. Give this one another name.", name)
		case len(c.all) >= 100:
			return "A gateway takes at most 100 clouds."
		}
		return ""
	}
	c.mu.Lock()
	why := taken()
	c.mu.Unlock()
	if why == "" && slices.ContainsFunc(c.g.fleet.view(), func(m MachineView) bool { return !m.Account && strings.EqualFold(m.Name, name) }) {
		why = fmt.Sprintf("There is a machine called %s. Give this cloud another name.", name)
	}
	if why != "" {
		http.Error(w, why, 409)
		return
	}
	s, err := p.Open(r.Context(), base, in.Key)
	if err != nil {
		http.Error(w, told(p, base, err), 400)
		return
	}
	a := &cloud{Name: name, Provider: p.ID, Base: base, Key: in.Key, Added: time.Now().UTC().Truncate(time.Second)}
	a.take(s)
	c.mu.Lock()
	defer c.mu.Unlock()
	if why := taken(); why != "" { // somebody was quicker
		http.Error(w, why, 409)
		return
	}
	c.all = append(c.all, a)
	if err := c.save(); err != nil {
		c.all = c.all[:len(c.all)-1]
		http.Error(w, "It could not be saved: "+err.Error(), 500)
		return
	}
	if err := c.g.store.Share(place(a.id(), accountPort), true); err != nil { // adding it is choosing to use it
		c.g.log.Error("a cloud could not be put to use", "err", err)
	}
	c.g.log.Info("a cloud was added", "cloud", name, "provider", p.ID, "models", len(a.Models))
	c.seat(a)
	reply(w, a.view())
}

// renew gives an account another key, once its cloud has accepted that.
func (c *accounts) renew(w http.ResponseWriter, r *http.Request) {
	in, ok := readAccount(w, r)
	if !ok {
		return
	}
	name := strings.TrimPrefix(r.PathValue("id"), accountID)
	c.mu.Lock()
	a := c.find(name)
	if a == nil {
		c.mu.Unlock()
		http.Error(w, "That cloud is gone already.", 404)
		return
	}
	p, base := a.provider(), a.Base
	c.mu.Unlock()
	if in.Key == "" && p.ID != "other" {
		http.Error(w, "Paste a key from "+p.Name+".", 400)
		return
	}
	s, err := p.Open(r.Context(), base, in.Key)
	if err != nil {
		http.Error(w, told(p, base, err), 400)
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if a = c.find(name); a == nil {
		http.Error(w, "That cloud is gone already.", 404)
		return
	}
	was := *a
	a.Key = in.Key
	a.take(s)
	if err := c.save(); err != nil {
		*a = was
		http.Error(w, "It could not be saved: "+err.Error(), 500)
		return
	}
	c.g.health.clear(place(a.id(), accountPort))
	c.g.log.Info("a cloud was given another key", "cloud", name)
	c.seat(a)
	reply(w, a.view())
}

func (c *accounts) remove(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.PathValue("id"), accountID)
	c.mu.Lock()
	defer c.mu.Unlock()
	a := c.find(name)
	if a == nil {
		http.Error(w, "That cloud is gone already.", 404)
		return
	}
	was := c.all
	c.all = slices.DeleteFunc(slices.Clone(c.all), func(o *cloud) bool { return o == a })
	if err := c.save(); err != nil {
		c.all = was
		http.Error(w, "It could not be removed: "+err.Error(), 500)
		return
	}
	if err := c.g.store.dropAccount(a.id()); err != nil {
		c.g.log.Error("a removed cloud's settings could not be cleared", "err", err)
	}
	c.g.health.clear(place(a.id(), accountPort))
	c.g.log.Info("a cloud was removed", "cloud", name)
	c.g.fleet.forget(a.id())
	w.WriteHeader(204)
}
