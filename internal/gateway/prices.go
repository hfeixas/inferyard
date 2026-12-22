package gateway

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hfeixas/inferyard/internal/detect"
)

// Money is billionths of a dollar, so that sums of small amounts are exact. Outside of the gateway it is written in dollars.
type Money int64

const dollar Money = 1e9

func (m Money) dollars() string { return strconv.FormatFloat(float64(m)/float64(dollar), 'f', -1, 64) }

// String is how a person reads it. Small amounts keep two figures that say something.
func (m Money) String() string {
	d := float64(m) / float64(dollar)
	if m >= 1000*dollar {
		return "$" + commas(int(math.Round(d)))
	}
	if m > 0 && m < dollar/10 {
		return "$" + strings.TrimRight(strconv.FormatFloat(d, 'f', min(6, 1-int(math.Floor(math.Log10(d)))), 64), "0")
	}
	return "$" + strings.TrimSuffix(strconv.FormatFloat(d, 'f', 2, 64), ".00")
}

func (m Money) MarshalJSON() ([]byte, error) { return []byte(m.dollars()), nil }

func (m *Money) UnmarshalJSON(data []byte) error {
	var d float64
	if err := json.Unmarshal(data, &d); err != nil {
		return err
	}
	if math.Abs(d) > 1e9 {
		return errors.New("that is too much money")
	}
	*m = Money(math.Round(d * float64(dollar)))
	return nil
}

// amounts are the tokens a request used, for its price.
type amounts struct{ read, cached, saved, written int }

func costs(p detect.Price, u amounts) Money {
	r := p.Rates
	if p.Long != nil && u.read > p.Above {
		r = *p.Long
	}
	or := func(n *float64) float64 {
		if n == nil {
			return r.Read
		}
		return *n
	}
	millions := float64(max(0, u.read-u.cached-u.saved))*r.Read + float64(u.cached)*or(r.Cached) + float64(u.saved)*or(r.Saved) + float64(u.written)*r.Written
	return Money(math.Round(millions*1000 + p.Each*float64(dollar)))
}

// worst is the most a request could cost, as far as can be told: nothing comes from a cache, and all of it may be kept in one.
func worst(p detect.Price, n need) Money {
	in := n.most() - n.answered()
	return max(costs(p, amounts{read: in, written: n.answered()}), costs(p, amounts{read: in, saved: in, written: n.answered()}))
}

// price is what a model costs at a cloud: what its owner says, or else what the cloud's list does.
func (g *Gateway) price(b backend) *detect.Price {
	if p, ok := g.store.Price(b.model.ID); ok {
		return &p
	}
	return b.model.Price
}

// priceFor is a model's price for one kind of request. Nobody counts tokens of speech, so it needs a price for each.
func (g *Gateway) priceFor(api string, b backend) *detect.Price {
	p := g.price(b)
	if p != nil && jobs[api].kind == "speech" && p.Each == 0 && (p.Read > 0 || p.Written > 0) {
		return nil
	}
	return p
}

// PriceView is a model that could have a price.
type PriceView struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	// Here says that it can be asked now.
	Here bool `json:"here"`
	// Asked counts its requests in the log, and Names are those that lead to it.
	Asked  int           `json:"asked"`
	Names  []string      `json:"names,omitempty"`
	Own    *detect.Price `json:"own,omitempty"`
	Listed *detect.Price `json:"listed,omitempty"` // what its cloud says
}

// prices lists the models at clouds: those in use first, as only they cost anything.
func (g *Gateway) prices(w http.ResponseWriter, r *http.Request) {
	own, all := g.store.Prices(), map[string]*PriceView{}
	at := func(id string) *PriceView {
		k := strings.ToLower(id)
		if all[k] == nil {
			all[k] = &PriceView{ID: id, Kind: "chat"}
			if p, ok := own[k]; ok {
				all[k].Own = &p.Price
			}
		}
		return all[k]
	}
	for _, b := range g.fleet.backends() {
		if b.cloud() {
			v := at(b.model.ID)
			v.Kind, v.Here, v.Listed = b.model.Kind, true, b.model.Price
		}
	}
	for _, p := range own {
		at(p.Name)
	}
	g.ledger.back(time.Now().AddDate(0, -1, 0), func(x *Record) {
		if x.Cloud > 0 || x.Cost > 0 {
			at(x.Model).Asked++
		}
	})
	for _, a := range g.store.Aliases() {
		for _, t := range a.Targets {
			if v := all[strings.ToLower(t[strings.LastIndexByte(t, '/')+1:])]; v != nil {
				v.Names = append(v.Names, a.Name)
			}
		}
	}
	rank := func(v *PriceView) int { return v.Asked + 1000000*len(v.Names) }
	out := slices.SortedFunc(maps.Values(all), func(a, b *PriceView) int {
		if n := rank(b) - rank(a); n != 0 {
			return n
		}
		return strings.Compare(strings.ToLower(a.ID), strings.ToLower(b.ID))
	})
	reply(w, map[string]any{"models": append([]*PriceView{}, out...)})
}

// publicList has the prices that many model makers ask. It is read only when the owner asks for it, and told nothing.
const publicList = "https://openrouter.ai/api/v1/models"

var dated = regexp.MustCompile(`-20\d\d-?\d\d-?\d\d$`)

// bare is a model's name without what differs between clouds: the maker before it, a date after it, dots and case.
func bare(id string) string {
	id = strings.ToLower(id[strings.LastIndexByte(id, '/')+1:])
	return strings.ReplaceAll(dated.ReplaceAllString(id, ""), ".", "-")
}

// publicPrices looks up what the makers of the models at clouds ask for them. A model that anyone may run has no one price,
// so it is left out.
func (g *Gateway) publicPrices(w http.ResponseWriter, r *http.Request) {
	client := http.Client{Timeout: 20 * time.Second}
	res, err := client.Get(first(g.publicList, publicList))
	if err != nil {
		http.Error(w, "openrouter.ai can't be reached from the gateway", 502)
		return
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 32<<20))
	list := detect.PricesIn(data)
	if err != nil || res.StatusCode != 200 || len(list) == 0 {
		http.Error(w, "openrouter.ai gave no list of prices", 502)
		return
	}
	known, twice := map[string]detect.Price{}, map[string]bool{}
	for _, m := range list {
		k := bare(m.ID)
		if m.Open || strings.Contains(m.ID, ":") || strings.HasPrefix(m.ID, "~") { // a variant, or a name that moves on
			continue
		}
		if had, ok := known[k]; ok && had.Read != m.Price.Read {
			twice[k] = true
		}
		known[k] = m.Price
	}
	out := map[string]detect.Price{}
	for _, b := range g.fleet.backends() {
		if p, ok := known[bare(b.model.ID)]; b.cloud() && ok && !twice[bare(b.model.ID)] {
			out[b.model.ID] = p
		}
	}
	reply(w, map[string]any{"prices": out})
}

// setPrices changes some prices; null takes one away.
func (g *Gateway) setPrices(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Prices map[string]*detect.Price
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
		http.Error(w, "those prices can't be read: "+err.Error(), 400)
		return
	}
	done(w, g.store.SetPrices(in.Prices))
}

// Priced is a price as it is kept: with the model's name as it is written.
type Priced struct {
	Name string `json:"name"`
	detect.Price
}

func (st *Store) Price(model string) (detect.Price, bool) {
	st.mu.RLock()
	defer st.mu.RUnlock()
	p, ok := st.s.Prices[strings.ToLower(model)]
	return p.Price, ok
}

func (st *Store) Prices() map[string]Priced {
	st.mu.RLock()
	defer st.mu.RUnlock()
	return maps.Clone(st.s.Prices)
}

func (st *Store) SetPrices(all map[string]*detect.Price) error {
	for id, p := range all {
		if id == "" || len(id) > 200 || p != nil && !p.Fine() {
			return fmt.Errorf("that is no price for %q", id)
		}
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.s.Prices == nil {
		st.s.Prices = map[string]Priced{}
	}
	for id, p := range all {
		if p == nil {
			delete(st.s.Prices, strings.ToLower(id))
		} else {
			st.s.Prices[strings.ToLower(id)] = Priced{id, *p}
		}
	}
	return st.save()
}
