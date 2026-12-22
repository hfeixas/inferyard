package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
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

// These lists are read only when the owner asks for it, and told nothing. The first has the prices that many model makers ask,
// the second what Azure does. Its prices for global use are the same everywhere, so one region will do.
const (
	publicList = "https://openrouter.ai/api/v1/models"
	azureList  = "https://prices.azure.com/api/retail/prices?%24filter=serviceName%20eq%20%27Foundry%20Models%27%20and%20armRegionName%20eq%20%27eastus2%27%20and%20priceType%20eq%20%27Consumption%27"
)

var dated = regexp.MustCompile(`-20\d\d-?\d\d-?\d\d$`)

// bare is a model's name without what differs between clouds: the maker before it, a date after it, dots and case.
func bare(id string) string {
	id = strings.ToLower(id[strings.LastIndexByte(id, '/')+1:])
	return strings.ReplaceAll(dated.ReplaceAllString(id, ""), ".", "-")
}

// makersPrices are what the makers of models ask. A model that anyone may run has no one price, so it is left out.
func makersPrices(ctx context.Context, from string) (map[string]detect.Price, error) {
	data, err := readList(ctx, from)
	if err != nil {
		return nil, err
	}
	known, twice := map[string]detect.Price{}, map[string]bool{}
	for _, m := range detect.PricesIn(data) {
		k := bare(m.ID)
		if m.Open || strings.Contains(m.ID, ":") || strings.HasPrefix(m.ID, "~") { // a variant, or a name that moves on
			continue
		}
		if had, ok := known[k]; ok && had.Read != m.Price.Read {
			twice[k] = true
		}
		known[k] = m.Price
	}
	maps.DeleteFunc(known, func(k string, _ detect.Price) bool { return twice[k] })
	if len(known) == 0 {
		return nil, errors.New("gave no list of prices")
	}
	return known, nil
}

// azurePrices are what Azure asks, for its own models and others'. The list comes in pages.
func azurePrices(ctx context.Context, from string) (map[string]detect.AzurePrice, error) {
	start, err := url.Parse(from)
	if err != nil {
		return nil, err
	}
	var all []detect.AzureMeter
	for range 20 {
		data, err := readList(ctx, from)
		if err != nil {
			return nil, err
		}
		var page struct {
			Items []detect.AzureMeter
			Next  string `json:"NextPageLink"`
		}
		if err := json.Unmarshal(data, &page); err != nil {
			return nil, errors.New("gave no list of prices")
		}
		all = append(all, page.Items...)
		next, err := url.Parse(page.Next)
		if page.Next == "" {
			break
		} else if err != nil || next.Scheme != start.Scheme || next.Hostname() != start.Hostname() {
			return nil, errors.New("gave half a list of prices")
		}
		from = page.Next
	}
	known := detect.AzurePrices(all)
	if len(known) == 0 {
		return nil, errors.New("gave no list of prices")
	}
	return known, nil
}

// readList gets a public list. Azure's asks for patience now and then.
func readList(ctx context.Context, from string) ([]byte, error) {
	for try := 0; ; try++ {
		req, err := http.NewRequestWithContext(ctx, "GET", from, nil)
		if err != nil {
			return nil, err
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil, errors.New("can't be reached from the gateway")
		}
		data, err := io.ReadAll(io.LimitReader(res.Body, 32<<20))
		res.Body.Close()
		switch {
		case res.StatusCode == 429 && try < 3:
			select {
			case <-time.After(time.Duration(try+1) * time.Second):
				continue
			case <-ctx.Done():
			}
			return nil, errors.New("is busy")
		case err != nil || res.StatusCode != 200:
			return nil, errors.New("gave no list of prices")
		}
		return data, nil
	}
}

// publicPrices looks up what the models at clouds cost. Azure's own list goes before what a model's maker asks, for models
// there. Where long prompts cost more, only the maker says from which length.
func (g *Gateway) publicPrices(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
	defer cancel()
	var clouds []backend
	azure := false
	for _, b := range g.fleet.backends() {
		if b.cloud() {
			clouds = append(clouds, b)
			azure = azure || b.server.Engine == "azure"
		}
	}
	var (
		makers    map[string]detect.Price
		atAzure   map[string]detect.AzurePrice
		err, err2 error
		wait      sync.WaitGroup
	)
	wait.Go(func() { makers, err = makersPrices(ctx, first(g.publicList, publicList)) })
	if azure {
		wait.Go(func() { atAzure, err2 = azurePrices(ctx, first(g.azureList, azureList)) })
	}
	wait.Wait()
	missing := []string{}
	if err != nil {
		missing = append(missing, "openrouter.ai "+err.Error())
	}
	if err2 != nil {
		missing = append(missing, "Azure's price list "+err2.Error())
	}
	if err != nil && atAzure == nil {
		http.Error(w, strings.Join(missing, ", and "), 502)
		return
	}
	prices, from := map[string]detect.Price{}, map[string]string{}
	for _, b := range clouds {
		id := b.model.ID
		p, ok := makers[bare(id)]
		if ok {
			prices[id], from[id] = p, "openrouter.ai"
		}
		a, sold := atAzure[detect.AzureName(id, "")]
		if b.server.Engine != "azure" || !sold || b.model.Kind != "chat" && b.model.Kind != "embedding" || a.Long != nil && p.Long == nil {
			continue
		}
		prices[id], from[id] = detect.Price{Rates: a.Rates, Long: a.Long}, "Azure"
		if a.Long != nil {
			prices[id] = detect.Price{Rates: a.Rates, Long: a.Long, Above: p.Above}
		}
		if a.Zone {
			from[id] = "Azure, for a data zone"
		}
	}
	reply(w, map[string]any{"prices": prices, "from": from, "missing": missing})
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
