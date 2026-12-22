package detect

import (
	"math"
	"regexp"
	"strings"
)

// Azure publishes what it asks for every model, one line for each kind of token, under names such as "V4.1 Flash1017 Opt Glbl
// 1M Tokens". Only names that are exactly a model's are used, and only prices that can be right: the list has mistakes.

// AzureMeter is one line of that list.
type AzureMeter struct {
	Product string  `json:"productName"`
	Name    string  `json:"meterName"`
	Unit    string  `json:"unitOfMeasure"`
	Price   float64 `json:"retailPrice"`
}

// AzurePrice is what Azure asks for a model.
type AzurePrice struct {
	Rates
	Long *Rates // for long prompts. The list doesn't say from which length
	Zone bool   // for a data zone, as there is none for global use
}

var (
	meterWords = strings.NewReplacer("data zone", "dz", "-", " ", "_", " ")
	// Words that say what a line is for. The rest is the model.
	meterSays = map[string]string{
		"inp": "in", "in": "in", "input": "in", "inpt": "in", "outp": "out", "out": "out", "opt": "out", "output": "out", "outpt": "out",
		"cd": "cached", "cached": "cached", "cache": "cached", "cchd": "cached", "ch": "cached", "wr": "saved",
		"gl": "global", "glb": "global", "glbl": "global", "global": "global", "dz": "zone", "dzone": "zone", "datazone": "zone",
		"l": "long", "longco": "long", "loco": "long", "shortco": "", "shco": "", "std": "", "new": "", "us": "", "usa": "",
	}
	// Words of lines that aren't for asking a model in the usual way: in bulk, sooner, later, trained, or by sound.
	meterNot = map[string]bool{}
	families = []string{"deepseek", "kimi", "grok", "mistral", "llama", "phi", "mai", "gpt", "glm", "minimax"}
	kimiK    = regexp.MustCompile(`^k(\d)`)
)

func init() {
	for _, w := range strings.Fields("batch flex pp priority ft sft rft finetuned dev prefill sample train training grader hosting regnl rgnl regional txt text img image aud audio rt 12hr") {
		meterNot[w] = true
	}
}

// AzureName is what a model's name and Azure's names for its prices have in common. hint is the family that a product is of.
func AzureName(id, hint string) string {
	s := strings.NewReplacer(".", "", "-", "", "_", "", " ", "").Replace(strings.ToLower(id))
	if strings.Contains(s, "embedding") {
		return s
	}
	seller := ""
	if rest, ok := strings.CutPrefix(s, "fw"); ok { // sold there by Fireworks, at its own price
		seller, s = "fw ", rest
		if rest, ok := strings.CutPrefix(s, "ds"); ok {
			s = "deepseek" + rest
		}
	}
	for _, f := range families {
		if strings.Contains(s, f) {
			hint, s = f, strings.ReplaceAll(s, f, "")
			break
		}
	}
	s = strings.TrimSuffix(s, "instruct")
	if hint == "kimi" {
		s = kimiK.ReplaceAllString(strings.TrimSuffix(s, "thinking"), "$1")
	}
	return seller + hint + " " + s
}

// AzurePrices reads the list. The prices are by AzureName.
func AzurePrices(list []AzureMeter) map[string]AzurePrice {
	type slot struct {
		what       string
		long, zone bool
	}
	found := map[string]map[slot]float64{}
	for _, m := range list {
		family, product := "", strings.ToLower(m.Product)
		for _, f := range families {
			if strings.Contains(product, f) {
				family = f
			}
		}
		if strings.Contains(product, "openai") {
			family = "gpt"
		}
		if strings.Contains(product, "baseten") { // the same models by another seller, under the same names
			continue
		}
		words := strings.Fields(meterWords.Replace(strings.ToLower(m.Name)))
		if len(words) < 2 || words[len(words)-1] != "tokens" {
			continue
		}
		words = words[:len(words)-1]
		if words[len(words)-1] == "1m" {
			words = words[:len(words)-1]
		}
		price := m.Price
		switch m.Unit {
		case "1K":
			price *= 1000
		case "1M":
		default:
			continue
		}
		price = math.Round(price*1e6) / 1e6
		at, name, usual := slot{}, "", true
		for _, w := range words {
			says, known := meterSays[w]
			switch {
			case w == "sp":
				name += "speciale"
			case meterNot[w] && !(w == "text" && strings.Contains(m.Name, "embedding")):
				usual = false
			case !known:
				name += w
			case says == "zone":
				at.zone = true
			case says == "long":
				at.long = true
			case says == "saved", says == "cached" && at.what != "saved", says == "in" && at.what == "", says == "out" && at.what == "":
				at.what = says
			}
		}
		if at.what == "" && strings.Contains(name, "embedding") {
			at.what = "in"
		}
		if !usual || name == "" || at.what == "" || price < 0 {
			continue
		}
		if strings.Contains(product, "fireworks") && !strings.HasPrefix(name, "fw") {
			name = "fw" + name
		}
		k := AzureName(name, family)
		if found[k] == nil {
			found[k] = map[slot]float64{}
		}
		if had, ok := found[k][at]; ok && had != price {
			price = math.NaN() // it says two things
		}
		found[k][at] = price
	}
	out := map[string]AzurePrice{}
	for k, all := range found {
		zone, fine := false, true
		get := func(what string, long bool) *float64 {
			n, ok := all[slot{what, long, false}]
			if !ok {
				if n, ok = all[slot{what, long, true}]; !ok {
					return nil
				}
				zone = zone || what == "in" || what == "out"
			}
			return &n
		}
		rates := func(long bool) *Rates {
			in, written := get("in", long), get("out", long)
			if in != nil && written == nil && strings.Contains(k, "embedding") {
				written = new(float64)
			}
			if in == nil || written == nil {
				return nil
			}
			r := &Rates{Read: *in, Written: *written, Cached: get("cached", long), Saved: get("saved", long)}
			// Writing never costs less than reading, nor a cache more. NaN is neither.
			fine = fine && r.Read > 0 && (r.Written >= r.Read || strings.Contains(k, "embedding") && r.Written == 0) &&
				(r.Cached == nil || *r.Cached <= r.Read) && (r.Saved == nil || *r.Saved >= 0)
			return r
		}
		if short, long := rates(false), rates(true); short != nil && fine {
			out[k] = AzurePrice{Rates: *short, Long: long, Zone: zone}
		}
	}
	return out
}
