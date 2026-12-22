package gateway

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// Clouds take their models away again, on a day that some of them give in their list. Whoever has one behind a name should
// hear of that before the name stops working.

const (
	endsShown = 90 * 24 * time.Hour // before the day, the page says so
	endsTold  = 30 * 24 * time.Hour // an alert goes out
	endsSoon  = 7 * 24 * time.Hour  // and once more
)

// Ending is a model behind a name that its cloud will stop.
type Ending struct {
	Model string    `json:"model"`
	At    time.Time `json:"at"`
	Soon  bool      `json:"soon"` // within the time in which alerts go out
}

// ending lists those of a name, the one on trial too. A model that also runs somewhere without such a day goes on.
func ending(a Alias, all []backend, now time.Time) (out []Ending) {
	targets := a.Targets
	if a.Trial != nil {
		targets = append(slices.Clone(targets), a.Trial.Model)
	}
	for _, t := range targets {
		var last int64
		id := ""
		for _, b := range serving(all, t) {
			if b.model.Ends == 0 {
				last = 0
				break
			}
			last, id = max(last, b.model.Ends), b.model.ID
		}
		at := time.Unix(last, 0).UTC()
		if last > 0 && at.Sub(now) <= endsShown && !slices.ContainsFunc(out, func(e Ending) bool { return e.Model == id }) {
			out = append(out, Ending{id, at, at.Sub(now) <= endsTold})
		}
	}
	return out
}

// endings adds the models that will stop to what is watched, each with the names that go to it.
func endings(names []NameView, now time.Time, out map[string]thing) {
	users, ends := map[string][]string{}, map[string]Ending{}
	for _, v := range names {
		for _, e := range v.Ends {
			users[e.Model], ends[e.Model] = append(users[e.Model], v.Name), e
		}
	}
	for id, e := range ends {
		t := thing{Kind: "ending", Name: id, Term: int(e.At.Unix() / 86400), state: nameReady}
		left := e.At.Sub(now)
		if left <= endsSoon {
			t.state = limitFull
		} else if left <= endsTold {
			t.state = limitNear
		}
		day, use := e.At.Format("2 January 2006"), " uses it."
		if len(users[id]) > 1 {
			use = " use it."
		}
		t.text = fmt.Sprintf("%s stops on %s, by its cloud's own date. ", id, day)
		if left <= 0 {
			t.text = fmt.Sprintf("%s was to stop on %s, by its cloud's own date. ", id, day)
		}
		t.text += strings.Join(users[id], ", ") + use
		out["ending "+strings.ToLower(id)] = t
	}
}
