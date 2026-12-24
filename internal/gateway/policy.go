package gateway

import (
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/hfeixas/inferyard/internal/detect"
)

// A policy edits one existing name or one kind of auto work. Slot changes
// are patches, not replacements for a model's or machine's other limits.
type policyOrder struct {
	Targets []string `json:"targets"`
	Spill   bool     `json:"spill"`
}

type slotChange struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Was    int    `json:"was"`
	AtOnce int    `json:"atOnce"`
}

type policyDraft struct {
	Name string `json:"name"`
	policyOrder
	Slots    []slotChange `json:"slots"`
	Previous *policyOrder `json:"previous"`
	Busy     string       `json:"busy"`  // place and model, separated by one space
	Extra    int          `json:"extra"` // 0 fills the server; otherwise add this many gateway requests
}

func readPolicy(w http.ResponseWriter, r *http.Request) (policyDraft, bool) {
	var p policyDraft
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&p) != nil || p.Targets == nil || len(p.Targets) > 200 || p.Extra < 0 || p.Extra > 1000000 {
		http.Error(w, "Give a route, up to 200 targets and a valid load.", 400)
		return p, false
	}
	kind, auto := autoKind(p.Name)
	if auto && (kind == "" || p.Spill) || !auto && (!aliasName.MatchString(p.Name) || len(p.Targets) == 0 || slices.Contains(p.Targets, p.Name)) || !slices.Equal(p.Targets, cleanTargets(p.Targets)) {
		http.Error(w, "Choose an auto work type or a name with distinct model targets.", 400)
		return p, false
	}
	seen := map[string]bool{}
	for _, c := range p.Slots {
		kind, id, _ := strings.Cut(c.ID, " ")
		if (kind != "machine" && kind != "model") || id == "" || strings.TrimSpace(c.Name) == "" || (kind == "model" && c.ID != modelScope(c.Name)) || seen[c.ID] || c.AtOnce < 0 {
			http.Error(w, "Set one non-negative slot limit per model or machine.", 400)
			return p, false
		}
		seen[c.ID] = true
	}
	return p, true
}

func (p policyDraft) patch(rules map[string]Rule) map[string]Rule {
	if len(p.Slots) > 0 && rules == nil {
		rules = map[string]Rule{}
	}
	for _, c := range p.Slots {
		rule := rules[c.ID]
		if rule.Name == "" {
			rule.Name = c.Name
		}
		rule.AtOnce = c.AtOnce
		if rule.empty() {
			delete(rules, c.ID)
		} else {
			rules[c.ID] = rule
		}
	}
	return rules
}

var errPolicyChanged = errors.New("The route or a slot limit changed. Reopen the policy to see the current settings.")
var errTrialPrimary = errors.New("End the trial before changing the first model. Its results compare against that model.")

func (st *Store) savePolicy(p policyDraft) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	for _, c := range p.Slots {
		if st.s.Limits[c.ID].AtOnce != c.Was {
			return errPolicyChanged
		}
	}
	was := st.s
	if kind, auto := autoKind(p.Name); auto {
		if !slices.Equal(st.s.Auto[kind], p.Previous.Targets) {
			return errPolicyChanged
		}
		st.s.Auto = maps.Clone(st.s.Auto)
		if len(p.Targets) == 0 {
			delete(st.s.Auto, kind)
		} else {
			if st.s.Auto == nil {
				st.s.Auto = AutoOrder{}
			}
			st.s.Auto[kind] = p.Targets
		}
	} else {
		i := slices.IndexFunc(st.s.Aliases, func(a Alias) bool { return a.Name == p.Name })
		if i < 0 {
			return errPolicyChanged
		}
		a := st.s.Aliases[i]
		if !slices.Equal(a.Targets, p.Previous.Targets) || a.Spill != p.Previous.Spill {
			return errPolicyChanged
		}
		if !strings.EqualFold(a.Targets[0], p.Targets[0]) {
			if a.Trial != nil {
				return errTrialPrimary
			}
			a.Before = a.Targets[0]
		}
		a.Targets, a.Spill = p.Targets, p.Spill
		st.s.Aliases = slices.Clone(st.s.Aliases)
		st.s.Aliases[i] = a
	}
	if len(p.Slots) > 0 {
		st.s.Limits = p.patch(maps.Clone(st.s.Limits))
	}
	if err := st.save(); err != nil {
		st.s = was
		return err
	}
	return nil
}

func (g *Gateway) setPolicy(w http.ResponseWriter, r *http.Request) {
	p, ok := readPolicy(w, r)
	if !ok {
		return
	}
	if p.Previous == nil || p.Previous.Targets == nil {
		http.Error(w, "Include the previous target order.", 400)
		return
	}
	if err := g.store.savePolicy(p); err != nil {
		if err == errPolicyChanged || err == errTrialPrimary {
			http.Error(w, err.Error(), 409)
		} else {
			http.Error(w, "Could not save the policy.", 500)
		}
		return
	}
	g.events.say("fleet", nil)
	w.WriteHeader(204)
}

// A private gate can check quotas and hold cloud costs with the production
// rules without using a real slot, starting the minute clock or billing anyone.
func (t *gate) previewGate(rules map[string]Rule) *gate {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	copy := newGate()
	copy.now = func() time.Time { return now }
	for id := range rules {
		if src := t.all[id]; src != nil {
			a := copy.of(id)
			a.load = src.load
			a.starts = slices.Clone(src.starts)
			if today := src.days[dayOf(now)]; today != nil {
				*a.day(dayOf(now)) = *today
			}
			a.months[monthOf(now)] = src.months[monthOf(now)]
		}
	}
	return copy
}

type policyResult struct {
	Choice  int    `json:"choice"`
	Model   string `json:"model,omitempty"`
	Machine string `json:"machine,omitempty"`
	Place   string `json:"place,omitempty"`
	Busy    int    `json:"busy"`
	Slots   int    `json:"slots"`
	Cloud   bool   `json:"cloud,omitempty"`
	Waiting bool   `json:"waiting,omitempty"`
	What    string `json:"what"`
	Path    []Step `json:"path"`
}

// load changes only the snapshot. Physical slots belong to a server, while
// gateway concurrency counts across every route using the same model or machine.
func (p policyDraft) load(all []backend, t *gate) bool {
	if p.Busy == "" {
		return true
	}
	i := slices.IndexFunc(all, func(b backend) bool { return b.key() == p.Busy })
	if i < 0 {
		return false
	}
	target := all[i]
	for i := range all {
		b := &all[i]
		if b.place != target.place {
			continue
		}
		if p.Extra > 0 {
			b.busy += p.Extra
		} else {
			if b.server.Load == nil || b.server.Load.Slots == 0 {
				b.server.Load = &detect.Load{Slots: max(1, b.busy)}
			}
			b.busy = max(b.busy, b.server.Load.Slots)
		}
	}
	if p.Extra > 0 {
		for _, id := range []string{everything, machineScope(target.machine), modelScope(target.model.ID)} {
			t.of(id).Now += p.Extra
		}
	}
	return true
}

func (g *Gateway) preview(w http.ResponseWriter, r *http.Request) {
	p, ok := readPolicy(w, r)
	if !ok {
		return
	}
	rules := p.patch(g.store.Limits())
	t := g.gate.previewGate(rules)
	all := g.fleet.available(nil)
	if !p.load(all, t) {
		http.Error(w, "That model is no longer available. Choose a different load.", 400)
		return
	}
	for i, b := range all {
		if _, machine := rules[machineScope(b.machine)]; machine || rules[modelScope(b.model.ID)].any() {
			all[i].limit = t.full(server(rules, b))
		}
	}
	kind, auto := autoKind(p.Name)
	priorities := g.store.Auto()
	var aliases []Alias
	if auto {
		priorities[kind] = p.Targets
	} else {
		kind = "chat"
		aliases = []Alias{{Name: p.Name, Targets: p.Targets, Spill: p.Spill}}
	}
	// One short, new chat. No affinity, trial, key-specific limits or model call.
	n := need{kind: kind, images: kind == "vision", tools: kind == "code", prompt: 128, answer: 128, tokens: 256}
	needs := func() need { return n }
	order, _ := g.fleet.ordered(all, p.Name, "", 0, needs, aliases, func() map[string][]string { return priorities })
	order = compatible(fit("chat", order), n)
	out := policyResult{Choice: -1, Path: []Step{}, What: "No model can take this chat."}
	pass := hold{t: t, on: []scope{{id: everything, Limits: rules[everything].Limits, who: "this gateway", name: "The gateway"}}}
	if stop := t.full(pass.on); stop != nil {
		out.What = stop.short
		reply(w, out)
		return
	}
	skips := map[string]string{}
	for _, b := range order {
		stop := b.limit
		if b.cloud() && (stop == nil || !stop.quota) {
			price := g.priceFor("chat", b)
			account := hold{t: t, on: server(rules, b)}
			no := pass.cloud(p.Name, needs)
			if no == nil {
				no = pass.pay(p.Name, b, price, needs)
			}
			if no == nil {
				no = account.pay(p.Name, b, price, needs)
			}
			if no != nil {
				skips[b.key()] = no.short
				continue
			}
		}
		if stop != nil && stop.quota {
			skips[b.key()] = stop.short
			continue
		}
		out.Model, out.Machine, out.Place, out.Busy, out.Cloud = b.model.ID, b.name, b.place, b.busy, b.cloud()
		if b.server.Load != nil {
			out.Slots = b.server.Load.Slots
		}
		out.Waiting = b.full()
		switch {
		case stop != nil:
			out.What = "Would wait. " + stop.short
		case b.full():
			out.What = "Would wait for a free server slot."
		case g.health.resting(b.key()) != "":
			out.What = "Would retry a resting model as a last resort."
		default:
			out.What = "Would take the request now."
		}
		break
	}
	// Spill and health can move a target behind the winner. Explain the
	// original priority list, not just the already reordered backends.
	for i, target := range p.Targets {
		var matches []backend
		if auto {
			for _, b := range all {
				if b.rank([]string{target}) == 0 {
					matches = append(matches, b)
				}
			}
		} else {
			matches, _ = g.fleet.choices(all, target, needs, func() map[string][]string { return priorities })
		}
		if slices.ContainsFunc(matches, func(b backend) bool { return b.place == out.Place && b.model.ID == out.Model }) {
			out.Choice = i
			break
		}
		if len(matches) == 0 {
			out.Path = append(out.Path, Step{Model: target, What: g.fleet.missing(target)})
		}
		for _, b := range matches {
			why := skips[b.key()]
			if why == "" {
				switch {
				case b.limit != nil:
					why = b.limit.short
				case g.health.resting(b.key()) != "":
					why = "Resting after a failure."
				case b.full():
					why = "All server slots are in use."
				case !canServe("chat", b) || b.model.Kind != "chat":
					why = "Doesn’t serve chat."
				case n.cant(b) != "":
					why = n.cant(b) + "."
				default:
					why = "Not eligible for this request."
				}
			}
			out.Path = append(out.Path, Step{Model: b.model.ID, Machine: b.name, What: why})
		}
	}
	reply(w, out)
}
