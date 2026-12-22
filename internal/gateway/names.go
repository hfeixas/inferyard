package gateway

import (
	"cmp"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hfeixas/inferyard/internal/detect"
)

// How a name is doing.
const (
	nameReady    = "ready"
	nameFallback = "fallback" // its first choice can't answer, and another does
	nameFull     = "full"     // every place for its model is taken, and requests wait for one
	nameSpent    = "spent"    // nothing left today
	nameDown     = "down"
)

// NameView is a name with where it goes now, and who asked for it in the last day.
type NameView struct {
	Alias
	State string `json:"state"`
	// Why says what is wrong with the first choice, or with all of them.
	Why     string `json:"why,omitempty"`
	Choice  int    `json:"choice"`          // which of its targets answers now; -1 for none
	Model   string `json:"model,omitempty"` // that answers now
	Machine string `json:"machine,omitempty"`
	Place   string `json:"place,omitempty"`
	Next    string `json:"next,omitempty"` // the model that takes new requests while the first is full
	// Now is how many of its requests are at each model at this moment, by place and model.
	Now map[string]int `json:"now,omitempty"`
	// Idle is why the model on trial can't take any of its requests now.
	Idle string `json:"idle,omitempty"`
	// Ends are the models behind it that their clouds will stop in the next months.
	Ends []Ending `json:"ends,omitempty"`
	Uses
}

// paths counts the requests of each name at each model, while they run.
type paths struct {
	mu sync.Mutex
	at map[string]map[string]int
}

// move takes one request of a name from a model to another. An empty one is where requests come from, and where they end.
func (p *paths) move(name, from, to string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.at[name] == nil {
		p.at[name] = map[string]int{}
	}
	if to != "" {
		p.at[name][to]++
	}
	if from != "" {
		if p.at[name][from]--; p.at[name][from] <= 0 {
			delete(p.at[name], from)
		}
	}
}

func (p *paths) of(name string) map[string]int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return maps.Clone(p.at[name])
}

// Uses is who asked for a name in the last day.
type Uses struct {
	Requests int       `json:"requests"`
	Failed   int       `json:"failed"`
	Tools    []string  `json:"tools"` // the busiest first
	Last     time.Time `json:"last,omitzero"`
	// by says how many each tool sent, so that the busiest comes first.
	by map[string]int
}

func (u *Uses) add(r *Record) { // the latest request first
	if u.Requests++; r.failed() {
		u.Failed++
	}
	if u.Last.IsZero() {
		u.Last = r.At
	}
	if u.by == nil {
		u.by = map[string]int{}
	}
	if r.Client != "" {
		u.by[r.Client]++
	}
}

// sort puts the tool that asked most first. The latest first would change places with every request.
func (u *Uses) sort() {
	u.Tools = slices.SortedFunc(maps.Keys(u.by), func(a, b string) int { return cmp.Or(u.by[b]-u.by[a], strings.Compare(a, b)) })
	if u.Tools == nil {
		u.Tools = []string{}
	}
}

// names says how each name is doing, by the rules that route its requests, and what auto was used for.
func (g *Gateway) names() ([]NameView, Uses) {
	aliases, all, auto := g.store.Aliases(), g.fleet.backends(), Uses{}
	out, at := make([]NameView, len(aliases)), map[string]*NameView{}
	for i, a := range aliases {
		out[i], at[a.Name] = g.doing(a, all), &out[i]
	}
	g.ledger.back(time.Now().Add(-24*time.Hour), func(r *Record) {
		if a, ok := aliasFor(aliases, r.Asked); ok {
			at[a.Name].add(r)
		} else if _, is := autoKind(r.Asked); is {
			auto.add(r)
		}
	})
	auto.sort()
	for i := range out {
		out[i].sort()
		out[i].Now = g.paths.of(out[i].Name)
	}
	return out, auto
}

func (g *Gateway) doing(a Alias, all []backend) NameView {
	v := NameView{Alias: a, State: nameDown, Choice: -1, Ends: ending(a, all, g.gate.now())}
	if a.Trial != nil {
		if there := serving(all, a.Trial.Model); len(there) == 0 {
			v.Idle = g.fleet.missing(a.Trial.Model)
		} else if !slices.ContainsFunc(there, func(b backend) bool { return g.health.resting(b.key()) == "" }) {
			v.Idle = a.Trial.Model + " on " + there[0].name + " isn't answering."
		}
	}
	spent := false
	for i, t := range a.Targets {
		list, _ := g.fleet.answering(all, t, func() need { return need{kind: "chat"} })
		why, up, room, queue := "", []backend{}, false, false
		for _, b := range list {
			if rest := g.health.resting(b.key()); rest != "" {
				why = cmp.Or(why, t+" on "+b.name+" isn't answering.")
			} else if b.limit != nil && b.limit.quota {
				said := b.limit.short
				if b.limit.kind == "tokens" {
					said = t + " on " + b.name + " has used its tokens for today."
				}
				why, spent = cmp.Or(why, said), true
			} else {
				up, room, queue = append(up, b), room || !b.full(), queue || b.queued()
			}
		}
		if len(up) == 0 {
			if v.Choice < 0 && v.Why == "" {
				v.Why = cmp.Or(why, g.fleet.missing(t))
			}
			continue
		}
		best := up[0]
		for _, b := range up {
			if best.full() && !b.full() {
				best = b
			}
		}
		if v.Choice >= 0 { // the first is full: does this one take over?
			if room {
				v.Next, v.State = best.model.ID, map[bool]string{true: nameReady, false: nameFallback}[v.Choice == 0]
				break
			}
			continue
		}
		v.Choice, v.Model, v.Machine, v.Place, v.State = i, best.model.ID, best.name, best.place, nameReady
		if i > 0 {
			v.State = nameFallback
		}
		if room {
			break
		}
		if queue { // every place taken with nobody waiting is a machine that is well used, not a problem
			v.State = nameFull
		}
		if !a.Spill {
			break
		}
	}
	if v.Choice < 0 && spent {
		v.State = nameSpent
	}
	return v
}

// missing says why a model can't be asked: it runs nowhere, or somewhere that can't be used now.
func (f *fleet) missing(target string) string {
	if _, auto := autoKind(target); auto {
		return "No model is running for auto to choose."
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	why := ""
	for id, m := range f.machines {
		for _, s := range m.Servers {
			if s.Front != 0 {
				continue
			}
			for _, model := range s.Models {
				if !strings.EqualFold(model.ID, target) && !strings.EqualFold(m.Name+"/"+model.ID, target) {
					continue
				}
				switch {
				case m.away():
					why = cmp.Or(why, m.Name+", which runs "+model.ID+", is offline.")
				case s.State == detect.NeedsKey:
					why = cmp.Or(why, s.Why)
				case s.State == "loading":
					return model.ID + " is still loading on " + m.Name + "."
				case !f.store.shared(place(id, s.Port), !s.Cloud):
					why = model.ID + " runs on " + m.Name + ", but Inferyard isn't using it."
				default:
					why = model.ID + " on " + m.Name + " isn't answering."
				}
			}
		}
	}
	return cmp.Or(why, target+" isn't running.")
}
