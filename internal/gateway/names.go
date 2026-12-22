package gateway

import (
	"cmp"
	"slices"
	"strings"
	"time"
)

// How a name is doing.
const (
	nameReady    = "ready"
	nameFallback = "fallback" // its first choice can't answer, and another does
	nameFull     = "full"     // every place for its model is taken now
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
	Uses
}

// Uses is who asked for a name in the last day.
type Uses struct {
	Requests int       `json:"requests"`
	Failed   int       `json:"failed"`
	Tools    []string  `json:"tools"` // the latest first
	Last     time.Time `json:"last,omitzero"`
}

func (u *Uses) add(r *Record) { // the latest first
	if u.Requests++; r.failed() {
		u.Failed++
	}
	if u.Last.IsZero() {
		u.Last = r.At
	}
	if r.Client != "" && !slices.Contains(u.Tools, r.Client) {
		u.Tools = append(u.Tools, r.Client)
	}
}

// names says how each name is doing, by the rules that route its requests, and what auto was used for.
func (g *Gateway) names() ([]NameView, Uses) {
	aliases, all, auto := g.store.Aliases(), g.fleet.backends(), Uses{Tools: []string{}}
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
	return out, auto
}

func (g *Gateway) doing(a Alias, all []backend) NameView {
	v := NameView{Alias: a, State: nameDown, Choice: -1, Uses: Uses{Tools: []string{}}}
	spent := false
	for i, t := range a.Targets {
		list, _ := g.fleet.answering(all, t, func() need { return need{kind: "chat"} })
		why, up, room := "", []backend{}, false
		for _, b := range list {
			if rest := g.health.resting(b.key()); rest != "" {
				why = cmp.Or(why, t+" on "+b.name+" isn't answering.")
			} else if b.limit != nil && b.limit.quota {
				why, spent = cmp.Or(why, t+" on "+b.name+" has used its tokens for today."), true
			} else {
				up, room = append(up, b), room || !b.full()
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
				v.Next = best.model.ID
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
		v.State = nameFull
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
				case time.Since(m.seen) > goneAfter:
					why = cmp.Or(why, m.Name+", which runs "+model.ID+", is offline.")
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
