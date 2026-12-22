package gateway

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
)

// Trial gives another model a share of the conversations that ask for a name, to compare the two on real work.
type Trial struct {
	Model string    `json:"model"`
	Share int       `json:"share"` // of 100 conversations, how many it gets
	Since time.Time `json:"since"`
}

// How a request that the model on trial was asked for ended.
const (
	trialNew  = "new"
	trialLost = "lost" // it gave no answer, and one of the name's own models did
)

// takes says whether a conversation is one of its share. It says the same every time, also after a restart, and a larger
// share keeps the conversations of the smaller one.
func (t *Trial) takes(whole uint64) bool {
	sum := sha256.Sum256(fmt.Appendf(nil, "%d %d", whole, t.Since.UnixNano()))
	return whole != 0 && binary.BigEndian.Uint64(sum[:])%100 < uint64(t.Share)
}

// first puts the model on trial before the others when the conversation is one of its own. One that began with another
// model stays there. The name's own models take what it has no place or no room for, as nobody should wait for a trial.
func (t *Trial) first(there, order []backend, home string, whole uint64, needs func() need) []backend {
	atHome := func(b backend) bool { return b.key() == home }
	if !slices.ContainsFunc(there, atHome) && (home != "" || !t.takes(whole)) {
		return order
	}
	var first []backend
	for _, b := range there {
		if (!b.full() || atHome(b)) && needs().cant(b) == "" {
			b.trial = true
			first = append(first, b)
		}
	}
	return append(first, slices.DeleteFunc(slices.Clone(order), func(b backend) bool {
		return slices.ContainsFunc(first, func(f backend) bool { return f.key() == b.key() })
	})...)
}

// SetTrial starts a trial for a name, or changes the share of the one it has. No trial ends it.
func (st *Store) SetTrial(name string, t *Trial) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	i := slices.IndexFunc(st.s.Aliases, func(a Alias) bool { return a.Name == name })
	if i < 0 {
		return fmt.Errorf("there is no name %q", name)
	}
	a := &st.s.Aliases[i]
	if t != nil {
		if t.Model = strings.TrimSpace(t.Model); t.Model == "" {
			return errors.New("choose a model to try")
		}
		if _, auto := autoKind(t.Model); auto {
			return errors.New("auto can't be on trial, as it isn't one model")
		}
		if strings.EqualFold(t.Model, a.Targets[0]) {
			return fmt.Errorf("%s already gets every conversation of %s", t.Model, name)
		}
		if t.Share < 1 || t.Share > 99 {
			return errors.New("the share is 1 to 99 of every 100 conversations")
		}
		now := time.Now().UTC()
		if a.Trial != nil && strings.EqualFold(a.Trial.Model, t.Model) {
			t.Since = a.Trial.Since
		} else if t.Since.IsZero() || t.Since.After(now) { // one that is taken up again says when it began
			t.Since = now
		}
	}
	a.Trial = t
	return st.save()
}

func (g *Gateway) setTrial(w http.ResponseWriter, r *http.Request) {
	name, t := r.FormValue("name"), (*Trial)(nil)
	if r.Method == "PUT" {
		if json.NewDecoder(r.Body).Decode(&t) != nil || t == nil {
			http.Error(w, "say which model, and its share", 400)
			return
		}
	}
	done(w, g.store.SetTrial(name, t))
	g.events.say("fleet", nil)
}

// Side is how one side of a trial did.
type Side struct {
	Total
	Conversations int `json:"conversations"`
	Lost          int `json:"lost,omitempty"` // requests another model had to answer
}

// trial compares the model on trial with those that usually answer to the name.
func (g *Gateway) trial(w http.ResponseWriter, r *http.Request) {
	all, name := g.store.Aliases(), r.FormValue("name")
	i := slices.IndexFunc(all, func(a Alias) bool { return a.Name == name })
	if i < 0 || all[i].Trial == nil {
		http.Error(w, "nothing is on trial for "+name, 404)
		return
	}
	t := *all[i].Trial
	var usual, tried []Record
	lost := 0
	g.ledger.back(t.Since, func(r *Record) {
		if a, ok := aliasFor(all, r.Asked); !ok || a.Name != name || r.Job != "" || r.Model == "" {
			return
		}
		switch r.Trial {
		case trialNew:
			tried = append(tried, *r)
		case trialLost:
			lost++
		default:
			usual = append(usual, *r)
		}
	})
	side := func(rs []Record) Side {
		talks := map[string]bool{}
		for _, r := range rs {
			if r.Talk != "" {
				talks[r.Talk] = true
			}
		}
		s := Side{Conversations: len(talks)}
		if all := totals(rs, func(Record) string { return name }); len(all) > 0 {
			s.Total = all[0]
		}
		return s
	}
	out := struct {
		Trial
		Usual Side `json:"usual"`
		Tried Side `json:"tried"`
	}{t, side(usual), side(tried)}
	out.Usual.Name, out.Tried.Name, out.Tried.Lost = all[i].Targets[0], t.Model, lost
	reply(w, out)
}
