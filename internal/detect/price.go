package detect

import (
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strconv"
)

// Rates are dollars for a million tokens. What comes from a cache, or is kept in one, costs what reading does unless it says
// otherwise.
type Rates struct {
	Read    float64  `json:"read"`
	Cached  *float64 `json:"cached,omitempty"`
	Saved   *float64 `json:"saved,omitempty"`
	Written float64  `json:"written"`
}

// Price is what a cloud asks for a model.
type Price struct {
	Rates
	// Each is dollars for a request, whatever its size: a picture, for one.
	Each float64 `json:"each,omitempty"`
	// Long are the rates of a request that reads more than Above tokens.
	Above int    `json:"above,omitempty"`
	Long  *Rates `json:"long,omitempty"`
}

// Fine says whether a price can be one.
func (p Price) Fine() bool {
	fine := func(n float64) bool { return n >= 0 && n <= 1e5 && !math.IsNaN(n) }
	all := func(r Rates) bool {
		return fine(r.Read) && fine(r.Written) && (r.Cached == nil || fine(*r.Cached)) && (r.Saved == nil || fine(*r.Saved))
	}
	return all(p.Rates) && fine(p.Each) && p.Above >= 0 && (p.Long == nil) == (p.Above == 0) && (p.Long == nil || all(*p.Long))
}

// said are the prices in a list of models, as OpenRouter writes them: dollars for one token, as text.
type said struct {
	Prompt     dollars `json:"prompt"`
	Completion dollars `json:"completion"`
	Cached     dollars `json:"input_cache_read"`
	Saved      dollars `json:"input_cache_write"`
	Request    dollars `json:"request"`
	Overrides  []struct {
		said
		Above int             `json:"min_prompt_tokens"`
		From  json.RawMessage `json:"utc_start"` // these hold for some hours or days only
		Days  json.RawMessage `json:"utc_days"`
	} `json:"overrides"`
}

// dollars is a number, or text with one in it; nil when there is neither.
type dollars struct{ n *float64 }

func (d *dollars) UnmarshalJSON(data []byte) error {
	var text string
	if json.Unmarshal(data, &text) != nil {
		text = string(data)
	}
	if n, err := strconv.ParseFloat(text, 64); err == nil {
		d.n = &n
	}
	return nil // an odd one says nothing
}

// million turns the price of one token into that of a million, without the crumbs that dividing leaves.
func (d dollars) million() *float64 {
	if d.n == nil {
		return nil
	}
	n := math.Round(*d.n*1e12) / 1e6
	return &n
}

func (s *said) rates() (r Rates, ok bool) {
	in, out := s.Prompt.million(), s.Completion.million()
	if in == nil || out == nil {
		return r, false
	}
	return Rates{Read: *in, Written: *out, Cached: s.Cached.million(), Saved: s.Saved.million()}, true
}

func (s *said) price() *Price {
	if s == nil {
		return nil
	}
	rates, ok := s.rates()
	if !ok {
		return nil
	}
	p := Price{Rates: rates}
	if s.Request.n != nil {
		p.Each = *s.Request.n
	}
	for _, o := range s.Overrides {
		if o.Above > 0 && len(o.From)+len(o.Days) == 0 && (p.Long == nil || o.Above < p.Above) {
			long, ok := o.said.rates()
			if ok {
				p.Above, p.Long = o.Above, &long
			}
		}
	}
	if !p.Fine() { // a router says -1: it depends on where it sends you
		return nil
	}
	return &p
}

// Listed is a model in a public list of prices.
type Listed struct {
	ID    string
	Open  bool // its weights are public, so each cloud asks its own price
	Price Price
}

// PricesIn reads such a list, in the form that OpenRouter gives its own.
func PricesIn(data []byte) (out []Listed) {
	var list struct {
		Data []struct {
			ID      string `json:"id"`
			Open    *bool  `json:"is_open_weight"`
			Pricing *said  `json:"pricing"`
		} `json:"data"`
	}
	var odd *json.UnmarshalTypeError // a field that isn't as expected is left out, not the list with it
	if err := json.Unmarshal(data, &list); err != nil && !errors.As(err, &odd) {
		return nil
	}
	for _, m := range list.Data {
		if p := m.Pricing.price(); p != nil {
			out = append(out, Listed{m.ID, m.Open == nil || *m.Open, *p})
		}
	}
	return slices.Clip(out)
}
