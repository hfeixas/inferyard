package gateway

import (
	"cmp"
	"encoding/json"
	"hash/fnv"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hfeixas/inferyard/internal/agent"
	"github.com/hfeixas/inferyard/internal/detect"
	"github.com/hfeixas/inferyard/internal/tunnel"
)

// goneAfter is how long a machine may say nothing before its models are no longer offered.
const goneAfter = 15 * time.Second

type machine struct {
	agent.Report
	seen      time.Time
	began     map[string]time.Time // when each model was first ready, by port and name; zero if it was before we looked
	pool      *tunnel.Pool
	transport *http.Transport
	last      time.Time         // when it was seen by an earlier run of the gateway, if it was away already
	due       bool              // it was here when the gateway stopped
	door      http.RoundTripper // of a cloud that the gateway asks itself: there is no agent and no tunnel
}

// away says that a machine has stopped reporting. A cloud never reports.
func (m *machine) away() bool { return m.door == nil && time.Since(m.seen) > goneAfter }

// way is how requests get there.
func (m *machine) way() http.RoundTripper {
	if m.door != nil {
		return m.door
	}
	return m.transport
}

// fleet is every machine, what it serves, and what we have sent there.
type fleet struct {
	mu        sync.RWMutex
	machines  map[string]*machine
	flying    map[string]int // requests of ours at each server now, by place
	stuck     map[uint64]stay
	store     *Store
	speeds    func(place, model string) Speed
	tools     func(place, model string) bool
	answered  func(place, model string) time.Time
	health    *health
	catalogue *catalogue
	limit     func([]scope) *refusal // what keeps a server from taking another request
	changed   func()

	due     time.Time     // until when machines from before a restart are waited for
	back    chan struct{} // closed, and made anew, when a machine reports for the first time
	path    string        // where the machines are kept for the next run
	writing sync.Mutex
	retired bool // another gateway writes from now on
	written string
}

// stay remembers where a conversation went, so its next turn finds its prompt cache.
type stay struct {
	key string // the place and the model
	at  time.Time
}

func newFleet(store *Store) *fleet {
	f := &fleet{machines: map[string]*machine{}, flying: map[string]int{}, stuck: map[uint64]stay{}, back: make(chan struct{}), store: store, changed: func() {}, speeds: func(string, string) Speed { return Speed{} }, tools: func(string, string) bool { return false }, answered: func(string, string) time.Time { return time.Time{} }, health: newHealth(), catalogue: &catalogue{at: map[string]*shelf{}}, limit: func([]scope) *refusal { return nil }}
	for _, m := range store.Machines() { // away until it reports
		f.machines[m.ID] = &machine{Report: agent.Report{ID: m.ID, Name: m.Name, OS: m.OS, Arch: m.Arch, MemoryGB: m.MemoryGB, Version: m.Version}}
	}
	return f
}

func place(machine string, port int) string { return machine + ":" + strconv.Itoa(port) }

func (f *fleet) report(r agent.Report) {
	f.mu.Lock()
	m := f.machines[r.ID]
	if m == nil {
		m = &machine{}
		f.machines[r.ID] = m
	}
	back := m.away()
	was := shape(m.Servers)
	for _, now := range r.Servers { // an engine whose own numbers move is alive
		for _, s := range m.Servers {
			if s.Port == now.Port && s.Load != nil && now.Load != nil && *s.Load != *now.Load {
				f.health.hear(place(r.ID, now.Port))
			}
		}
	}
	m.starts(r.Servers)
	m.Report, m.seen = r, time.Now()
	if m.pool == nil {
		m.pool = tunnel.NewPool()
		m.transport = m.pool.Transport()
		close(f.back)
		f.back = make(chan struct{})
	}
	f.mu.Unlock()
	if back || was != shape(r.Servers) {
		f.remember()
		f.changed()
	}
}

// starts notes which models have come up since the last report. What is there at the first look may have run for days, and
// one that stops answering for a while, or is loaded from disk again, isn't new.
func (m *machine) starts(all []detect.Server) {
	first, began := m.began == nil, map[string]time.Time{}
	for _, s := range all {
		for _, model := range s.Models {
			key := strconv.Itoa(s.Port) + " " + model.ID
			if at, known := m.began[key]; known || first {
				began[key] = at
			} else if s.State == detect.Ready && !s.Cloud {
				began[key] = time.Now()
			}
		}
	}
	m.began = began
}

// shape is what matters of a machine's servers to someone choosing a model: not how busy they are.
func shape(all []detect.Server) string {
	var b strings.Builder
	for _, s := range all {
		b.WriteString(strconv.Itoa(s.Port) + s.Engine + string(s.State))
		for _, m := range s.Models {
			b.WriteString(" " + m.ID + strconv.FormatBool(m.Loaded))
			b.WriteString(":" + strconv.Itoa(m.Context) + ":" + strconv.Itoa(m.Output))
			b.WriteString(strconv.FormatBool(m.Vision) + strconv.FormatBool(m.VisionKnown))
			if m.ToolSupport != nil {
				b.WriteString("tools:" + strconv.FormatBool(*m.ToolSupport))
			}
			if r := m.Reasoning; r != nil {
				b.WriteString("effort:" + strconv.FormatBool(r.Supported) + strconv.FormatBool(r.Required) + strconv.FormatBool(r.AdaptiveOnly) + r.Default)
				for _, level := range r.Efforts {
					b.WriteByte(':')
					b.WriteString(level)
				}
			}
		}
		b.WriteByte('\n')
	}
	return b.String()
}

// seat puts a cloud's account in the fleet, or what has become of it.
func (f *fleet) seat(id, name string, s detect.Server, door http.RoundTripper) {
	// Don't write inferred limits into the account's saved provider data.
	s.Models = slices.Clone(s.Models)
	for i, m := range s.Models {
		s.Models[i] = detect.Enrich(m)
	}
	f.mu.Lock()
	m := f.machines[id]
	news := m == nil || m.Name != name || shape(m.Servers) != shape([]detect.Server{s})
	f.machines[id] = &machine{Report: agent.Report{ID: id, Name: name, Servers: []detect.Server{s}}, door: door}
	f.mu.Unlock()
	if news {
		f.changed()
	}
}

func (f *fleet) tunnel(id string) *tunnel.Pool {
	f.mu.RLock()
	defer f.mu.RUnlock()
	if m := f.machines[id]; m != nil {
		return m.pool
	}
	return nil
}

// backend is one model at one server, as a request could be sent to it.
type backend struct {
	place     string
	machine   string
	name      string
	port      int
	server    detect.Server
	model     detect.Model
	busy      int
	limit     *refusal // of its own or its machine's, reached now
	transport http.RoundTripper
	trial     bool   // it is asked because it is on trial for the name
	auto      bool   // this choice was made by Auto, not a direct model request
	autoKind  string // the priorities used, including any explicit auto:kind override
}

func (b backend) cloud() bool { return b.server.Cloud }

// has says whether the model answers in an API without translation.
func (b backend) has(api string) bool {
	if b.model.Only != "" {
		return api == b.model.Only
	}
	return slices.Contains(b.server.APIs, api)
}

func (b backend) full() bool {
	return b.limit != nil || b.server.Load != nil && b.server.Load.Slots > 0 && b.busy >= b.server.Load.Slots
}

// atCapacity is a deliberate concurrency threshold, not an engine's estimate of its physical slots.
func (b backend) atCapacity() bool { return b.limit != nil && b.limit.kind == "at once" }

// queued says that requests wait there for a place.
func (b backend) queued() bool {
	return b.limit != nil || b.server.Load != nil && (b.server.Load.Waiting > 0 || b.server.Load.Slots > 0 && b.busy > b.server.Load.Slots)
}

// pressure compares how loaded two servers are: the share of its slots in use.
func (b backend) pressure() float64 {
	slots := 4 // when it doesn't say
	if b.server.Load != nil && b.server.Load.Slots > 0 {
		slots = b.server.Load.Slots
	}
	return float64(b.busy) / float64(slots)
}

// backends lists every model that can be asked now.
func (f *fleet) backends() []backend {
	return f.available(f.store.Limits())
}

// available leaves limits out when rules is nil, so a preview can apply its own to the same fleet.
func (f *fleet) available(rules map[string]Rule) []backend {
	settings := f.store.overrides()
	f.mu.RLock()
	defer f.mu.RUnlock()
	var out []backend
	for id, m := range f.machines {
		if m.away() {
			continue
		}
		for _, s := range m.Servers {
			at := place(id, s.Port)
			if s.State != detect.Ready || s.Front != 0 || !f.store.shared(at, !s.Cloud) {
				continue
			}
			busy := f.flying[at]
			if s.Load != nil {
				busy = max(busy, s.Load.Running+s.Load.Waiting)
			}
			for _, model := range f.catalogue.there(at, s) {
				model = settings.resolve(at, f.detected(at, model))
				b := backend{place: at, machine: id, name: m.Name, port: s.Port, server: s, model: model, busy: busy, transport: m.way()}
				if len(rules) > 0 {
					b.limit = f.limit(server(rules, b))
				}
				out = append(out, b)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].place+out[i].model.ID < out[j].place+out[j].model.ID })
	return out
}

// answering lists what answers to a name or to auto, best first. auto is said to be so, as its order is not to be changed.
func (f *fleet) answering(all []backend, name string, needs func() need) (list []backend, auto bool) {
	return f.choices(all, name, needs, f.store.Auto)
}

func (f *fleet) choices(all []backend, name string, needs func() need, priorities func() map[string][]string) (list []backend, auto bool) {
	kind, auto := autoKind(name)
	if !auto {
		return serving(all, name), false
	}
	n := needs()
	if kind != "" {
		n.kind = kind
	}
	return f.pick(all, n, priorities()[n.kind]...), true
}

// route lists where a request for name may go, best first, and the name's alias when it is one. needs reads what the
// request needs, for when auto must choose. whole is the conversation, or the session it is part of: a model on trial gets
// all of one or nothing.
func (f *fleet) route(name string, conversation, whole uint64, needs func() need) (order []backend, alias string) {
	return f.routeFrom(f.backends(), name, conversation, whole, needs)
}

func (f *fleet) routeFrom(all []backend, name string, conversation, whole uint64, needs func() need) (order []backend, alias string) {
	f.mu.RLock()
	home := f.stuck[conversation]
	f.mu.RUnlock()
	return f.ordered(all, name, home.key, whole, needs, f.store.Aliases(), f.store.Auto)
}

// ordered is shared by live requests and unsaved policies. Only auto needs to read the priorities.
func (f *fleet) ordered(all []backend, name, home string, whole uint64, needs func() need, aliases []Alias, priorities func() map[string][]string) (order []backend, alias string) {
	picked := map[int]bool{} // the tiers auto put in order
	list, auto := f.choices(all, name, needs, priorities)
	tiers := [][]backend{list}
	picked[0] = auto
	var trial *Trial
	if a, ok := aliasFor(aliases, name); ok && (a.Name == name || len(tiers[0]) == 0) {
		alias, tiers, trial = a.Name, nil, a.Trial
		for i, t := range a.Targets {
			list, picked[i] = f.choices(all, t, needs, priorities)
			tiers = append(tiers, list)
		}
		if a.Spill {
			var free, full [][]backend
			for _, t := range tiers {
				var open, shut []backend
				for _, b := range t {
					if b.full() {
						shut = append(shut, b)
					} else {
						open = append(open, b)
					}
				}
				free, full = append(free, open), append(full, shut)
			}
			tiers = append(free, full...)
			for i := range free {
				picked[i+len(free)] = picked[i]
			}
		}
	}
	for i, t := range tiers {
		if picked[i] {
			order = append(order, atHome(t, home)...)
			continue
		}
		order = append(order, nearest(t, home)...)
	}
	if trial != nil {
		order = trial.first(nearest(serving(all, trial.Model), home), order, home, whole, needs)
	}
	// One that is resting is asked only when nothing else is left.
	sort.SliceStable(order, func(i, j int) bool {
		return f.health.resting(order[i].key()) == "" && f.health.resting(order[j].key()) != ""
	})
	return order, alias
}

// nearest sorts the places that have the same model, the best first.
func nearest(t []backend, home string) []backend {
	sort.SliceStable(t, func(i, j int) bool {
		a, b := t[i], t[j]
		// Where the conversation already is, its prompt needn't be read again: worth waiting for, unless it is full and
		// another isn't.
		if x, y := a.key() == home && !a.full(), b.key() == home && !b.full(); x != y {
			return x
		}
		if a.model.Loaded != b.model.Loaded {
			return a.model.Loaded
		}
		return a.pressure() < b.pressure()
	})
	return t
}

// passed says what was in the way of the choices of a name that come before the one a request goes to.
func (f *fleet) passed(alias string, to backend) []Step {
	return f.passedFrom(f.backends(), alias, to)
}

func (f *fleet) passedFrom(all []backend, alias string, to backend) []Step {
	a, ok := aliasFor(f.store.Aliases(), alias)
	if !ok || to.trial {
		return nil
	}
	var steps []Step
	for _, t := range a.Targets {
		if _, auto := autoKind(t); auto {
			return steps
		}
		there := serving(all, t)
		if slices.ContainsFunc(there, func(b backend) bool { return b.key() == to.key() }) {
			return steps
		}
		if len(there) == 0 {
			steps = append(steps, Step{Skipped: true, Model: t, What: "wasn't running"})
		}
		for _, b := range there {
			s := skipped(b)
			if why := f.health.resting(b.key()); why != "" {
				s.What = "was being left alone. " + why
			} else if b.limit != nil {
				s.What = "was passed over. " + b.limit.short
			} else if b.full() {
				s.What = "was full"
			} else {
				continue // left out by the request, or asked in vain, which is recorded where it happens
			}
			steps = append(steps, s)
		}
	}
	return steps
}

// atHome puts the model a conversation is already with first, unless it is full and one as good isn't.
func atHome(t []backend, home string) []backend {
	i := slices.IndexFunc(t, func(b backend) bool { return b.key() == home })
	if i < 1 || (t[i].atCapacity() && !t[0].atCapacity()) || (t[i].full() && !t[0].full() && sizeOf(t[0].model.ID) >= sizeOf(t[i].model.ID)) {
		return t
	}
	return append([]backend{t[i]}, slices.Delete(slices.Clone(t), i, i+1)...)
}

// why says what keeps a name from being answered now, when a machine we know has the model; "" when none does.
func (f *fleet) why(name string) string {
	wanted := []string{name}
	if a, ok := aliasFor(f.store.Aliases(), name); ok {
		wanted = append(wanted, a.Targets...)
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	for _, w := range wanted {
		for id, m := range f.machines {
			for _, s := range m.Servers {
				if s.Front != 0 || !f.store.shared(place(id, s.Port), !s.Cloud) {
					continue
				}
				for _, model := range s.Models {
					if !strings.EqualFold(model.ID, w) && !strings.EqualFold(m.Name+"/"+model.ID, w) {
						continue
					}
					switch {
					case s.Cloud && f.catalogue.gone(place(id, s.Port), model.ID):
						return model.ID + " is listed by the cloud behind " + m.Name + ", but isn't set up there. Once it is, choose Check again on the Models page."
					case m.away():
						return m.Name + ", which serves " + model.ID + ", can't be reached."
					case s.State == detect.Loading:
						return model.ID + " on " + m.Name + " is still starting."
					case s.State == detect.NeedsKey:
						return s.Why
					case s.State == detect.Failing:
						return model.ID + " on " + m.Name + " isn't answering. " + s.Why
					}
				}
			}
		}
	}
	return ""
}

func serving(all []backend, name string) []backend {
	var out, there []backend
	for _, b := range all {
		if strings.EqualFold(b.name+"/"+b.model.ID, name) {
			there = append(there, b)
		} else if strings.EqualFold(b.model.ID, name) {
			out = append(out, b)
		}
	}
	if len(there) > 0 { // OpenRouter calls OpenAI's models openai/…, and somebody who has both means the one they named
		return there
	}
	return out
}

func aliasFor(all []Alias, name string) (Alias, bool) {
	best, found := Alias{}, false
	for _, a := range all {
		if a.Name == name {
			return a, true
		}
		if start, wild := strings.CutSuffix(a.Name, "*"); wild && strings.HasPrefix(name, start) && len(a.Name) > len(best.Name) {
			best, found = a, true
		}
	}
	return best, found
}

func (f *fleet) settle(conversation uint64, key string) {
	if conversation == 0 {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stuck[conversation] = stay{key, time.Now()}
	if len(f.stuck) > 5000 {
		for k, s := range f.stuck {
			if time.Since(s.at) > time.Hour {
				delete(f.stuck, k)
			}
		}
		for k := range f.stuck {
			if len(f.stuck) <= 5000 {
				break
			}
			delete(f.stuck, k)
		}
	}
}

func (f *fleet) fly(at string, by int) {
	f.mu.Lock()
	if f.flying[at] += by; f.flying[at] <= 0 {
		delete(f.flying, at)
	}
	f.mu.Unlock()
}

// conversation is what a request goes on with, and the session that is part of, for a client that says which. A session's
// helpers have conversations of their own.
func conversation(k Key, name string, h http.Header, top map[string]json.RawMessage) (one, whole uint64) {
	one = conversationOf(k.ID+" "+name, opening(h, top)...)
	if s := sessionOf(h, top); s != "" {
		return one, conversationOf(k.ID+" "+name, []byte(s))
	}
	return one, one
}

// conversationOf tells conversations apart by who asks and how they open, which stays the same from turn to turn.
func conversationOf(key string, opening ...[]byte) uint64 {
	h := fnv.New64a()
	h.Write([]byte(key))
	some := false
	for _, o := range opening {
		h.Write(o)
		some = some || len(o) > 0
	}
	if !some {
		return 0
	}
	return h.Sum64()
}

// What the fleet looks like from outside --------------------------------------------------------------------------------

// Speed is what requests through the gateway have measured, in tokens a second; 0 until there are some.
type Speed struct {
	Write   float64 `json:"write,omitempty"`
	Read    float64 `json:"read,omitempty"`
	FirstMs int     `json:"firstMs,omitempty"`
	Samples int     `json:"samples"`
}

type ModelView struct {
	detect.Model
	// Family is the same for one model under different names and quantisations, as far as its name tells.
	Family string `json:"family"`
	// Tools is true once the model has used a tool in an answer that came through here.
	Tools bool `json:"tools"`
	// Resting says why requests go elsewhere for now, after it failed or fell silent.
	Resting string `json:"resting,omitempty"`
	// Spent says that it, or its machine, has used its tokens for today.
	Spent string `json:"spent,omitempty"`
	// Answered is when it last answered, a request or a test.
	Answered *time.Time `json:"answered,omitempty"`
	// Since is when it came up, if that was after the gateway began to look.
	Since   *time.Time `json:"since,omitempty"`
	Speed   Speed      `json:"speed"`
	Aliases []string   `json:"aliases"`
}

type ServerView struct {
	Place   string       `json:"place"`
	Port    int          `json:"port"`
	Engine  string       `json:"engine"`
	Name    string       `json:"name"` // of the engine, as it calls itself
	Version string       `json:"version,omitempty"`
	State   string       `json:"state"` // ready, busy, loading, needs-key, failing
	Why     string       `json:"why,omitempty"`
	Shared  bool         `json:"shared"`
	Cloud   bool         `json:"cloud,omitempty"`
	Front   int          `json:"front,omitempty"`
	Load    *detect.Load `json:"load,omitempty"`
	Free    *int         `json:"free,omitempty"` // slots open now, when the server says how many it has
	Ours    int          `json:"ours"`
	APIs    []string     `json:"apis"`
	Models  []ModelView  `json:"models"`
	Count   int          `json:"count"`
	// Unset is how many more a cloud lists that aren't set up there, Checking how many are still to be asked about.
	Unset    int        `json:"unset,omitempty"`
	Checking int        `json:"checking,omitempty"`
	Checked  *time.Time `json:"checked,omitempty"`
}

type MachineView struct {
	ID       string       `json:"id"`
	Name     string       `json:"name"`
	OS       string       `json:"os"`
	Arch     string       `json:"arch"`
	MemoryGB int          `json:"memoryGB,omitempty"`
	Version  string       `json:"version"`
	Online   bool         `json:"online"`
	Account  bool         `json:"account,omitempty"` // it is a cloud that the gateway asks itself
	Seen     time.Time    `json:"seen,omitzero"`     // when it last reported, if it is known
	Servers  []ServerView `json:"servers"`
}

func (f *fleet) view() []MachineView {
	aliases, rules, settings := f.store.Aliases(), f.store.Limits(), f.store.overrides()
	f.mu.RLock()
	defer f.mu.RUnlock()
	out := []MachineView{}
	for id, m := range f.machines {
		v := MachineView{ID: id, Name: m.Name, OS: m.OS, Arch: m.Arch, MemoryGB: m.MemoryGB, Version: m.Version, Online: !m.away(), Account: m.door != nil, Seen: m.lastSeen().UTC(), Servers: []ServerView{}}
		for _, s := range m.Servers {
			at := place(id, s.Port)
			models := f.catalogue.there(at, s)
			sv := ServerView{Place: at, Port: s.Port, Engine: s.Engine, Name: detect.EngineName(s.Engine), Version: s.Version, State: string(s.State), Why: s.Why, Shared: s.Front == 0 && f.store.shared(at, !s.Cloud), Cloud: s.Cloud, Front: s.Front,
				Load: s.Load, Ours: f.flying[at], APIs: s.APIs, Models: []ModelView{}, Count: len(models), Unset: len(s.Models) - len(models)}
			if left, last := f.catalogue.looking(at); s.Cloud {
				if sv.Checking = left; !last.IsZero() {
					last = last.UTC().Truncate(time.Second)
					sv.Checked = &last
				}
			}
			if s.State == detect.Ready && s.Load != nil && s.Load.Slots > 0 && max(s.Load.Running+s.Load.Waiting, f.flying[at]) >= s.Load.Slots {
				sv.State = "busy"
			}
			if s.Load != nil && s.Load.Slots > 0 {
				free := max(0, s.Load.Slots-max(s.Load.Running+s.Load.Waiting, f.flying[at]))
				sv.Free = &free
			}
			for i, model := range models {
				if i == 40 {
					break // a proxy to a cloud: Count says how many there are
				}
				model = settings.resolve(at, f.detected(at, model))
				mv := ModelView{Model: model, Family: family(model.ID), Tools: f.tools(at, model.ID), Speed: f.speeds(at, model.ID), Resting: f.health.resting(at + " " + model.ID), Aliases: []string{}}
				if len(rules) > 0 {
					if stop := f.limit(server(rules, backend{machine: id, name: m.Name, server: s, model: model})); stop != nil && stop.quota {
						mv.Spent = stop.short
					}
				}
				if t := m.began[strconv.Itoa(s.Port)+" "+model.ID]; !t.IsZero() {
					t = t.UTC().Truncate(time.Second)
					mv.Since = &t
				}
				last := f.answered(at, model.ID)
				if s.Tested != nil && s.Tested.Model == model.ID { // its clock may differ from ours
					if t := m.seen.Add(-time.Duration(s.Tested.Ago) * time.Second); t.After(last) {
						last = t
					}
				}
				if !last.IsZero() {
					last = last.UTC().Truncate(time.Second)
					mv.Answered = &last
				}
				for _, a := range aliases {
					for _, t := range a.Targets {
						if strings.EqualFold(t, model.ID) || strings.EqualFold(t, m.Name+"/"+model.ID) {
							mv.Aliases = append(mv.Aliases, a.Name)
							break
						}
					}
				}
				sv.Models = append(sv.Models, mv)
			}
			v.Servers = append(v.Servers, sv)
		}
		out = append(out, v)
	}
	slices.SortFunc(out, func(a, b MachineView) int { // clouds come last
		return cmp.Or(bit(a.Account)-bit(b.Account), strings.Compare(a.Name, b.Name))
	})
	return out
}

func (f *fleet) online(id string) bool {
	f.mu.RLock()
	defer f.mu.RUnlock()
	m := f.machines[id]
	return m != nil && !m.away()
}

func (f *fleet) forget(id string) {
	f.mu.Lock()
	if m := f.machines[id]; m != nil {
		if m.pool != nil {
			m.pool.Close()
			m.transport.CloseIdleConnections()
		}
		delete(f.machines, id)
	}
	f.mu.Unlock()
	f.changed()
}
