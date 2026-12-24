// Package gateway is the one address every client uses. It knows which models are running where, sends each request to a
// server that can answer it, and keeps count of what was used.
package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	stdlog "log"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hfeixas/inferyard/internal/agent"
	"github.com/hfeixas/inferyard/internal/trust"
	"github.com/hfeixas/inferyard/web"
)

type Gateway struct {
	store     *Store
	fleet     *fleet
	ledger    *ledger
	gate      *gate
	health    *health
	scales    *scales
	recalls   *recalls
	fussy     fussy
	talks     *talks
	again     *again
	paths     paths
	events    *events
	doors     *doors
	watcher   *watcher
	catalogue *catalogue
	accounts  *accounts
	oidc      *oidcClient
	log       *slog.Logger
	version   string
	// publicList is where public prices are looked up, when it isn't the usual place.
	publicList string
	azureList  string
	// identity is what agents know this gateway by.
	identity trust.Identity
	// Finish is how long answers under way may still take once Serve's context has ended. Left is told as soon as another
	// gateway can take this one's place.
	Finish time.Duration
	Left   func()
	asking atomic.Int32 // the requests to models under way
}

// New opens the gateway kept in dir. fresh holds a new gateway's keys, to be shown once.
func New(dir, version string, log *slog.Logger) (g *Gateway, fresh *Fresh, err error) {
	return NewWithOIDC(dir, version, log, OIDCConfig{})
}

// NewWithOIDC opens the gateway and, when cfg is set, enables Microsoft Entra ID sign-in through it.
func NewWithOIDC(dir, version string, log *slog.Logger, oidc OIDCConfig) (g *Gateway, fresh *Fresh, err error) {
	store, fresh, err := Open(dir)
	if err != nil {
		return nil, nil, err
	}
	identity, err := trust.Load(dir)
	if err != nil {
		return nil, nil, err
	}
	if fresh != nil {
		fresh.Join = trust.JoinKey(fresh.Join, identity.Print)
	}
	gate := newGate()
	talks, again := newTalks(), newAgain()
	l, err := openLedger(dir, func(r Record) { gate.remember(r); talks.remember(r); again.remember(r) })
	if err != nil {
		return nil, nil, err
	}
	g = &Gateway{store: store, fleet: newFleet(store), ledger: l, gate: gate, health: newHealth(), scales: newScales(), recalls: newRecalls(), talks: talks, again: again, paths: paths{at: map[string]map[string]int{}}, events: &events{to: map[chan message]bool{}, over: make(chan struct{})}, doors: newDoors(), watcher: newWatcher(dir), catalogue: newCatalogue(dir), log: log, version: version, identity: identity}
	g.fleet.speeds, g.fleet.tools, g.fleet.answered, g.fleet.health = l.speed, l.usesTools, l.answered, g.health
	g.fleet.changed = func() { g.events.say("fleet", nil) }
	g.fleet.limit, g.fleet.catalogue = gate.full, g.catalogue
	g.fleet.recall(dir)
	if g.accounts, err = openAccounts(dir, g); err != nil {
		return nil, nil, err
	}
	if oidc.Issuer != "" || oidc.ClientID != "" || oidc.ClientSecret != "" || oidc.PublicURL != "" {
		if g.oidc, err = newOIDC(oidc); err != nil {
			return nil, nil, err
		}
	}
	return g, fresh, nil
}

func (g *Gateway) Handler() http.Handler {
	mux := http.NewServeMux()
	for api, j := range jobs {
		for _, path := range j.paths {
			mux.HandleFunc("POST "+path, g.ask(api))
		}
	}
	mux.HandleFunc("POST /v1/messages/count_tokens", g.count)
	mux.HandleFunc("GET /v1/models", g.models)
	mux.HandleFunc("GET /v1/models/{id...}", g.models)
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]string{"status": "ok", "version": g.version})
	})

	mux.HandleFunc("POST /agent/join", func(w http.ResponseWriter, r *http.Request) {
		if !g.store.IsJoin(keyOf(r)) {
			http.Error(w, "That join key isn't this gateway's, or it has been replaced. Make a new one on the gateway's Machines page.", 401)
			return
		}
		var in struct{ ID, Key string }
		json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in)
		if err := g.store.Join(in.ID, in.Key); err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		g.log.Info("a machine joined", "id", in.ID)
		reply(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /agent/report", g.joined(func(w http.ResponseWriter, r *http.Request) {
		var report agent.Report
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<20)).Decode(&report) != nil || report.ID != r.Header.Get("X-Machine") {
			http.Error(w, "that isn't this machine's report", 400)
			return
		}
		g.store.Describe(report)
		g.fleet.report(report)
		reply(w, map[string]bool{"ok": true})
	}))
	mux.HandleFunc("POST /agent/tunnel", g.joined(func(w http.ResponseWriter, r *http.Request) {
		pool := g.fleet.tunnel(r.Header.Get("X-Machine"))
		if pool == nil {
			http.Error(w, "that machine hasn't reported yet", 409)
			return
		}
		pool.Accept(w, r)
	}))

	mux.HandleFunc("GET /api/fleet", g.reads(func(w http.ResponseWriter, r *http.Request) {
		names, auto := g.names()
		reply(w, map[string]any{"machines": g.fleet.view(), "aliases": names, "auto": g.autos(), "autoUse": auto, "autoNow": g.paths.of(Auto)})
	}))
	mux.HandleFunc("GET /api/usage", g.usage)
	mux.HandleFunc("GET /api/usage.csv", g.usageFile)
	mux.HandleFunc("GET /api/requests", g.requests)
	mux.HandleFunc("GET /api/conversations", g.conversations)
	mux.HandleFunc("GET /metrics", g.reads(g.metrics))
	for _, how := range []string{"GET", "PUT", "POST"} {
		mux.HandleFunc(how+" /api/tell", g.admin(g.tell))
	}
	mux.HandleFunc("GET /api/events", g.reads(g.events.serve))
	mux.HandleFunc("GET /api/auth", g.authMethods)
	mux.HandleFunc("GET /api/session", g.sessionInfo)
	mux.HandleFunc("GET /api/auth/entra/login", g.entraLogin)
	mux.HandleFunc("GET /api/auth/entra/callback", g.entraCallback)
	mux.HandleFunc("POST /api/session", g.signIn)
	mux.HandleFunc("DELETE /api/session", g.signOut)
	mux.HandleFunc("GET /api/keys", g.admin(func(w http.ResponseWriter, r *http.Request) {
		out := []KeyView{}
		for _, k := range g.store.Keys() {
			out = append(out, g.keyView(k))
		}
		reply(w, out)
	}))
	mux.HandleFunc("POST /api/keys", g.admin(func(w http.ResponseWriter, r *http.Request) {
		in, ok := keyIn(w, r)
		if !ok {
			return
		}
		var key Key
		var secret string
		var err error
		if in.Keyless {
			key, err = g.store.AddKeyless(in.Name, in.Limits)
		} else {
			key, secret, err = g.store.AddKey(in.Name, in.Limits)
		}
		if bad(w, err) {
			return
		}
		key.Hash = ""
		reply(w, map[string]any{"key": key, "secret": secret})
	}))
	mux.HandleFunc("PUT /api/keys/{id}", g.admin(func(w http.ResponseWriter, r *http.Request) {
		if in, ok := keyIn(w, r); ok {
			done(w, g.store.SetKey(r.PathValue("id"), in.Name, in.Limits))
		}
	}))
	mux.HandleFunc("DELETE /api/keys/{id}", g.admin(func(w http.ResponseWriter, r *http.Request) { done(w, g.store.DropKey(r.PathValue("id"))) }))
	mux.HandleFunc("GET /api/limits", g.admin(g.limits))
	mux.HandleFunc("PUT /api/limits", g.admin(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			ID string
			Rule
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
			http.Error(w, "those limits can't be read: "+err.Error(), 400)
			return
		}
		done(w, g.store.SetLimits(in.ID, in.Rule))
		g.events.say("fleet", nil)
	}))
	mux.HandleFunc("POST /api/try", g.admin(g.askAs("chat", tryPage)))
	mux.HandleFunc("GET /api/prices", g.admin(g.prices))
	mux.HandleFunc("PUT /api/prices", g.admin(g.setPrices))
	mux.HandleFunc("POST /api/prices/public", g.admin(g.publicPrices))
	mux.HandleFunc("PUT /api/aliases", g.admin(func(w http.ResponseWriter, r *http.Request) {
		var a Alias
		if json.NewDecoder(r.Body).Decode(&a) != nil {
			http.Error(w, "that isn't a name", 400)
			return
		}
		done(w, g.store.SetAlias(a))
		g.events.say("fleet", nil)
	}))
	mux.HandleFunc("GET /api/trial", g.admin(g.trial))
	mux.HandleFunc("PUT /api/trial", g.admin(g.setTrial))
	mux.HandleFunc("DELETE /api/trial", g.admin(g.setTrial))
	mux.HandleFunc("PUT /api/auto", g.admin(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Kind    string
			Target  string   // one model, as older pages send
			Targets []string // models or machines, in the order to try them
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil {
			http.Error(w, "say which kind of work, and which models", 400)
			return
		}
		if len(in.Targets) == 0 && strings.TrimSpace(in.Target) != "" {
			in.Targets = []string{in.Target}
		}
		done(w, g.store.SetAuto(in.Kind, in.Targets...))
		g.events.say("fleet", nil)
	}))
	mux.HandleFunc("DELETE /api/aliases/{name...}", g.admin(func(w http.ResponseWriter, r *http.Request) {
		done(w, g.store.DropAlias(r.PathValue("name")))
		g.events.say("fleet", nil)
	}))
	mux.HandleFunc("POST /api/share", g.admin(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Place string
			On    bool
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil || in.Place == "" {
			http.Error(w, "say which server", 400)
			return
		}
		done(w, g.store.Share(in.Place, in.On))
		g.events.say("fleet", nil)
	}))
	mux.HandleFunc("GET /api/clouds", g.reads(g.inClouds))
	mux.HandleFunc("POST /api/clouds", g.admin(g.checkCloud))
	mux.HandleFunc("GET /api/accounts", g.admin(g.accounts.list))
	mux.HandleFunc("POST /api/accounts", g.admin(g.accounts.add))
	mux.HandleFunc("PUT /api/accounts/{id}", g.admin(g.accounts.renew))
	mux.HandleFunc("DELETE /api/accounts/{id}", g.admin(g.accounts.remove))
	mux.HandleFunc("POST /api/join", g.admin(func(w http.ResponseWriter, r *http.Request) {
		key, err := g.store.NewJoin()
		if bad(w, err) {
			return
		}
		reply(w, map[string]string{"key": trust.JoinKey(key, g.identity.Print)})
	}))
	mux.HandleFunc("DELETE /api/machines/{id}", g.admin(func(w http.ResponseWriter, r *http.Request) {
		err := g.store.DropMachine(r.PathValue("id")) // first, so it can't report again in between
		g.fleet.forget(r.PathValue("id"))
		done(w, err)
	}))
	mux.HandleFunc("POST /api/admin", g.admin(func(w http.ResponseWriter, r *http.Request) {
		key, err := g.store.NewAdmin(g.sessionOf(r))
		if !bad(w, err) {
			reply(w, map[string]string{"key": key})
		}
	}))
	mux.HandleFunc("DELETE /api/sessions", g.admin(func(w http.ResponseWriter, r *http.Request) { done(w, g.store.EndOthers(g.sessionOf(r))) }))

	files, _ := fs.Sub(web.Files, "dist")
	static := http.FileServerFS(files)
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-cache")
		static.ServeHTTP(w, r)
	})
	g.ollama(mux)
	inside := byAddress(g.watched(mux))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Server", "Inferyard") // so an agent on this machine knows it isn't a model server
		inside.ServeHTTP(w, r)
	})
}

// quietly is where the web server's own complaints go, such as a browser that doesn't like our certificate.
func (g *Gateway) quietly() *stdlog.Logger {
	return slog.NewLogLogger(g.log.Handler(), slog.LevelDebug)
}

// Who may do what ------------------------------------------------------------------------------------------------------

// joined lets in a machine with its own key, as itself and as no other.
func (g *Gateway) joined(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !g.store.IsMachine(r.Header.Get("X-Machine"), keyOf(r)) {
			http.Error(w, "this machine hasn't joined, or it was removed", 401)
			return
		}
		next(w, r)
	}
}

func (g *Gateway) isAdmin(r *http.Request) bool {
	if g.store.IsAdmin(keyOf(r)) {
		return true
	}
	return sameSite(r) && g.store.IsSession(g.sessionOf(r))
}

func (g *Gateway) sessionOf(r *http.Request) string {
	if c, err := r.Cookie(g.cookie()); err == nil {
		return c.Value
	}
	return ""
}

// sameSite refuses a request another site made with our cookie.
func sameSite(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return r.Method == "GET" || r.Header.Get("Sec-Fetch-Site") == "same-origin"
	}
	u, err := url.Parse(origin)
	return err == nil && u.Host == r.Host
}

func (g *Gateway) admin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !g.isAdmin(r) {
			http.Error(w, "sign in with the admin key first", 401)
			return
		}
		next(w, r)
	}
}

// reads lets the admin and a client's key see what is running. A key with limits was made for someone who needn't.
func (g *Gateway) reads(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !g.isAdmin(r) {
			k, wrong := g.client(r)
			if wrong != "" {
				http.Error(w, wrong, 401)
				return
			}
			if k.any() {
				http.Error(w, "This key has limits, so it can only see its own use, at /api/usage.", 403)
				return
			}
		}
		next(w, r)
	}
}

// KeyView is a key, and what it has used today.
type KeyView struct {
	Key
	Use  Use       `json:"use"`
	Ends time.Time `json:"ends"` // when the day's counts start again
}

func (g *Gateway) keyView(k Key) KeyView {
	k.Hash = ""
	use, ends := g.gate.today(keyScope(k.ID))
	return KeyView{k, use, ends}
}

type keyWish struct {
	Name    string
	Keyless bool
	Limits
}

func keyIn(w http.ResponseWriter, r *http.Request) (in keyWish, ok bool) {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
		http.Error(w, "those limits can't be read: "+err.Error(), 400)
		return in, false
	}
	return in, true
}

// Answers --------------------------------------------------------------------------------------------------------------

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(v)
}

func bad(w http.ResponseWriter, err error) bool {
	if err != nil {
		http.Error(w, err.Error(), 400)
	}
	return err != nil
}

func done(w http.ResponseWriter, err error) {
	if !bad(w, err) {
		w.WriteHeader(204)
	}
}

// models lists what can be asked for, in a shape both OpenAI's and Anthropic's clients read.
func (g *Gateway) models(w http.ResponseWriter, r *http.Request) {
	client, wrong := g.client(r)
	if wrong != "" && !g.isAdmin(r) {
		g.refuse(w, "chat", 401, wrong)
		return
	}
	type model struct {
		ID      string `json:"id"`
		Object  string `json:"object"`
		Type    string `json:"type"`
		Display string `json:"display_name"`
		Created int    `json:"created"`
		At      string `json:"created_at"`
		Owner   string `json:"owned_by"`
		Context int    `json:"context_length,omitempty"`
		Max     int    `json:"max_model_len,omitempty"`
	}
	soon, cancel := context.WithTimeout(r.Context(), 5*time.Second) // a tool that starts with an empty list may stay with it
	g.fleet.await(soon, "")
	cancel()
	list := []model{}
	for _, l := range g.list(client) {
		list = append(list, model{l.ID, "model", "model", l.ID, 1700000000, "2023-11-14T22:13:20Z", l.Owner, l.Context, l.Context})
	}
	if id := r.PathValue("id"); id != "" {
		for _, m := range list {
			if m.ID == id {
				reply(w, m)
				return
			}
		}
		g.refuse(w, "chat", 404, g.notHere(id, client.Limits))
		return
	}
	out := map[string]any{"object": "list", "data": list, "has_more": false}
	if len(list) > 0 {
		out["first_id"], out["last_id"] = list[0].ID, list[len(list)-1].ID
	}
	reply(w, out)
}

// AutoView is where one kind of work goes now.
type AutoView struct {
	Kind    string   `json:"kind"`
	Target  string   `json:"target,omitempty"`  // the first choice, for older pages
	Targets []string `json:"targets,omitempty"` // what the user chose, in order
	Model   string   `json:"model,omitempty"`
	Machine string   `json:"machine,omitempty"`
	Context int      `json:"context,omitempty"`
}

func (g *Gateway) autos() []AutoView {
	all, chosen, out := g.fleet.backends(), g.store.Auto(), []AutoView{}
	for _, kind := range Kinds {
		v := AutoView{Kind: kind, Targets: slices.Clone(chosen[kind])}
		if len(v.Targets) > 0 {
			v.Target = v.Targets[0]
		}
		order := g.fleet.pick(all, need{kind: kind, images: kind == "vision", tools: kind == "code"}, v.Targets...)
		if i := slices.IndexFunc(order, func(b backend) bool { return g.health.resting(b.key()) == "" }); i >= 0 {
			v.Model, v.Machine, v.Context = order[i].model.ID, order[i].name, order[i].model.Context
		}
		out = append(out, v)
	}
	return out
}

// listing is a name or a model that can be asked for now.
type listing struct {
	ID, Owner, Kind string
	Context         int // the least of the models behind a name, so a conversation still fits when one steps in for another
	Vision, Loaded  bool
}

func (g *Gateway) list(client Key) []listing {
	list, seen := []listing{}, map[string]bool{}
	add := func(l listing) {
		if !seen[l.ID] && client.may(l.ID, nil) {
			seen[l.ID] = true
			list = append(list, l)
		}
	}
	if now := g.autos(); len(now) > 0 && now[0].Model != "" {
		add(listing{ID: Auto, Owner: "inferyard", Kind: "chat", Context: now[0].Context, Loaded: true})
	}
	for _, a := range g.store.Aliases() {
		if strings.HasSuffix(a.Name, "*") {
			continue
		}
		order, _ := g.fleet.route(a.Name, 0, 0, func() need { return need{kind: "chat"} })
		if len(order) == 0 {
			continue
		}
		l := listing{ID: a.Name, Owner: "inferyard", Kind: order[0].model.Kind, Vision: order[0].model.Vision, Loaded: order[0].model.Loaded}
		for _, b := range order {
			if c := b.model.Context; c > 0 && (l.Context == 0 || c < l.Context) {
				l.Context = c
			}
		}
		add(l)
	}
	for _, b := range g.fleet.backends() {
		add(listing{b.model.ID, b.server.Engine, b.model.Kind, b.model.Context, b.model.Vision, b.model.Loaded})
	}
	return list
}

func (g *Gateway) listed(client Key, name string) *listing {
	for _, l := range g.list(client) {
		if strings.EqualFold(l.ID, name) {
			return &l
		}
	}
	return nil
}

// counts says whose requests someone may read: everyone's, or, for a key with limits, only its own.
func (g *Gateway) counts(w http.ResponseWriter, r *http.Request, out map[string]any) (only string, ok bool) {
	if g.isAdmin(r) {
		return "", true
	}
	k, wrong := g.client(r)
	if wrong != "" {
		http.Error(w, wrong, 401)
		return "", false
	}
	if out["key"] = g.keyView(k); k.any() {
		only = k.ID
	}
	return only, true
}

func number(q url.Values, name string, least, usual int) int {
	if n, err := strconv.Atoi(q.Get(name)); err == nil && n >= least {
		return n
	}
	return usual
}

// period is what a question about the log is about: so many hours up to now, or yesterday.
func period(q url.Values) (since, until time.Time) {
	since, until = time.Now().Add(-time.Duration(number(q, "hours", 1, 24))*time.Hour), time.Now().Add(time.Hour)
	if q.Get("day") == "yesterday" {
		y, m, d := time.Now().Date()
		since, until = time.Date(y, m, d-1, 0, 0, 0, 0, time.Local), time.Date(y, m, d, 0, 0, 0, 0, time.Local)
	}
	return since, until
}

// seen is what there is to choose from in a period: names, tools and models.
type seen map[string]map[string]bool

func newSeen() seen { return seen{"names": {}, "tools": {}, "models": {}} }

func (s seen) add(names []string, tool string, models []string) {
	for _, n := range names {
		s["names"][n] = true
	}
	for _, m := range models {
		s["models"][m] = true
	}
	s["tools"][tool] = true
}

func (s seen) into(out map[string]any) {
	for k, all := range s {
		delete(all, "")
		out[k] = slices.Sorted(maps.Keys(all))
	}
}

// shownAs is the name a person knows a request by: the one they made, when it ends in a star.
func shownAs(aliases []Alias, asked string) string {
	if a, ok := aliasFor(aliases, asked); ok {
		return a.Name
	}
	return asked
}

// searchMatch reports whether any of values contains needle. needle is already lower case and trimmed.
func searchMatch(needle string, values ...string) bool {
	if needle == "" {
		return true
	}
	return slices.ContainsFunc(values, func(v string) bool { return strings.Contains(strings.ToLower(v), needle) })
}

// requests lists single requests: the latest first, or the slowest to begin an answer. Those of one conversation are
// listed whenever they were.
func (g *Gateway) requests(w http.ResponseWriter, r *http.Request) {
	out, q := map[string]any{}, r.URL.Query()
	only, ok := g.counts(w, r, out)
	if !ok {
		return
	}
	aliases, seen := g.store.Aliases(), newSeen()
	found, failed := []Record{}, 0
	needle := strings.ToLower(strings.TrimSpace(q.Get("search")))
	is := func(k, v string) bool { return q.Get(k) == "" || q.Get(k) == v }
	since, until := period(q)
	if q.Get("conversation") != "" {
		since = time.Time{}
	}
	g.ledger.back(since, func(x *Record) {
		if (only != "" && x.Key != only) || !x.At.Before(until) || !is("conversation", x.Talk) {
			return
		}
		name := shownAs(aliases, x.Asked)
		seen.add([]string{name}, x.Client, []string{x.Model})
		if !is("name", name) || !is("tool", x.Client) || !is("model", x.Model) || q.Get("trial") != "" && (x.Trial == "" || name != q.Get("trial")) {
			return
		}
		if !searchMatch(needle, name, x.Asked, x.Model, x.Client, x.Machine, x.Run, x.Task, x.Job, x.Error) {
			return
		}
		if x.failed() {
			failed++
		} else if q.Get("failed") != "" {
			return
		}
		if q.Get("again") != "" && x.Again == nil {
			return
		}
		found = append(found, *x)
	})
	slices.SortStableFunc(found, func(a, b Record) int { return b.At.Compare(a.At) })
	switch q.Get("sort") {
	case "slow":
		slices.SortStableFunc(found, func(a, b Record) int { return b.Ms - a.Ms })
	case "first": // by how long each took to begin
		slices.SortStableFunc(found, func(a, b Record) int { return b.waited() - a.waited() })
	}
	seen.into(out)
	from := min(number(q, "from", 0, 0), len(found))
	out["total"], out["failed"], out["requests"] = len(found), failed, found[from:min(len(found), from+min(200, number(q, "limit", 1, 50)))]
	reply(w, out)
}

// usage is what was asked for. A key sees its own limits and what is left of them; one with limits sees only its own requests.
func (g *Gateway) usage(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{}
	only, ok := g.counts(w, r, out)
	if !ok {
		return
	}
	q := r.URL.Query()
	hours := number(q, "hours", 1, 24)
	since := time.Now().Add(-time.Duration(hours) * time.Hour)
	run, task := q.Get("run"), q.Get("task")
	if run != "" || task != "" {
		since = time.Time{}
	}
	all := g.ledger.latest(2*kept, func(x Record) bool {
		return x.At.After(since) && (only == "" || x.Key == only) && (run == "" || x.Run == run) && (task == "" || x.Task == task)
	})
	out["hours"], out["requests"], out["latest"] = hours, len(all), all[:min(60, len(all))]
	var cost Money
	unpriced := 0
	for i := range all {
		cost += all[i].Cost
		unpriced += all[i].unpriced()
	}
	out["cost"], out["unpriced"] = cost, unpriced
	if run == "" && task == "" {
		out["series"] = overTime(all, hours, time.Now())
	}
	out["models"] = totals(all, func(x Record) string { return x.Model })
	out["clients"] = totals(all, func(x Record) string { return x.Client })
	out["runs"] = totals(all, func(x Record) string { return x.Run })
	out["tasks"] = totals(all, func(x Record) string { return x.Task })
	out["agents"] = totals(all, func(x Record) string { return x.Agent })
	reply(w, out)
}

// Events ---------------------------------------------------------------------------------------------------------------

type message struct {
	kind string
	data []byte
}

type events struct {
	mu   sync.Mutex
	to   map[chan message]bool
	over chan struct{} // closed when the gateway stops, or open pages would hold it up
	once sync.Once
}

func (e *events) end() { e.once.Do(func() { close(e.over) }) }

func (e *events) say(kind string, v any) {
	data, _ := json.Marshal(v)
	e.mu.Lock()
	defer e.mu.Unlock()
	for c := range e.to {
		select {
		case c <- message{kind, data}:
		default: // a reader too slow to follow asks again when it catches up
		}
	}
}

func (e *events) serve(w http.ResponseWriter, r *http.Request) {
	c := make(chan message, 32)
	e.mu.Lock()
	e.to[c] = true
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		delete(e.to, c)
		e.mu.Unlock()
	}()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	out := http.NewResponseController(w)
	fmt.Fprintf(w, "event: hello\ndata: {\"page\":%q}\n\n", web.Version)
	out.Flush()
	beat := time.NewTicker(20 * time.Second)
	defer beat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-e.over:
			return
		case <-beat.C:
			fmt.Fprint(w, ": here\n\n")
		case m := <-c:
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", m.kind, m.data)
		}
		if out.Flush() != nil {
			return
		}
	}
}
