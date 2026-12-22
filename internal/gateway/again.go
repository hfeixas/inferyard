package gateway

import (
	"encoding/json"
	"fmt"
	"hash/maphash"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hfeixas/inferyard/internal/translate"
)

// A server keeps the prompt it has read, and the next turn of a conversation reads only what is new. When that goes wrong
// a coding tool is suddenly slow, and at a cloud it costs money. again finds the turns where it did, and says why. It
// keeps hashes of the parts of each prompt, in memory only, and what of it the next prompt repeats.
type again struct {
	mu      sync.Mutex
	seed    maphash.Seed
	talks   map[string]*readings // by conversation
	parts   int                  // kept in all
	reports map[string]bool      // servers that say what they had in their cache
}

type readings struct {
	all  []pastRead
	last time.Time
}

// pastRead is one prompt that a server has read.
type pastRead struct {
	prompt
	where, name string // the server and its model, and how to say it
	in          int    // tokens
	at          time.Time
}

// prompt is what a request says, as hashes. A cache holds it from the start to the first difference.
type prompt struct {
	tools, orders part // its tools and its instructions
	said          []part
}

type part struct {
	sum  uint64
	size int
}

// Again is what a request read once more, though a server had it in its cache.
type Again struct {
	Tokens int    `json:"tokens"` // about
	Why    string `json:"why"`
	What   string `json:"what,omitempty"`  // what changed, or who had it
	After  int    `json:"after,omitempty"` // seconds since the server had last read it
}

const (
	againChanged = "changed" // the tool changed something it had said before
	againMoved   = "moved"   // another model or machine answered
	againGone    = "gone"    // the server had let go of it

	leastAgain   = 2048    // tokens: fewer are read in no time, and clouds keep none of so few
	mostParts    = 1 << 20 // 16 MB
	mostReadings = 16      // of one conversation: a session has helpers with prompts of their own
	deepest      = 6       // a text in a list in the result of a tool in a list in a message
	pictureSize  = 6000    // what a picture counts for, in letters: it is long as text, and few tokens
)

func newAgain() *again {
	return &again{seed: maphash.MakeSeed(), talks: map[string]*readings{}, reports: map[string]bool{}}
}

func whereOf(r *Record) string { return r.Place + " " + r.Model }

// remember takes a request from the log: whether a server reports its cache is known from before.
func (a *again) remember(r Record) {
	if r.Cached > 0 {
		a.mu.Lock()
		a.reports[whereOf(&r)] = true
		a.mu.Unlock()
	}
}

// look takes a prompt apart. It takes a moment for a long one, so it is done while the model works.
func (a *again) look(body []byte) prompt {
	var top struct {
		Tools, System, Instructions, Messages, Input json.RawMessage
	}
	json.Unmarshal(translate.Unbilled(body), &top)
	p := prompt{tools: a.part(top.Tools), orders: a.part(first2(top.System, top.Instructions))}
	var said []json.RawMessage
	raw := first2(top.Messages, top.Input)
	if json.Unmarshal(raw, &said) != nil {
		said = []json.RawMessage{raw} // all of it in one piece of text
	}
	for i, m := range said {
		var who struct{ Role string }
		if i == 0 && p.orders.size == 0 {
			if json.Unmarshal(m, &who); who.Role == "system" || who.Role == "developer" {
				p.orders = a.part(m)
				continue
			}
		}
		p.said = append(p.said, a.part(m))
	}
	return p
}

// part is the hash of something said, whatever marks for a cache are on it, and whether it is one text or a list of one.
func (a *again) part(raw json.RawMessage) part {
	var h maphash.Hash
	h.SetSeed(a.seed)
	n := digest(&h, raw, 0)
	return part{h.Sum64(), n}
}

func digest(h *maphash.Hash, raw json.RawMessage, depth int) (size int) {
	if len(raw) == 0 || string(raw) == "null" {
		return 0
	}
	var list []json.RawMessage
	var fields map[string]json.RawMessage
	switch {
	case depth < deepest && raw[0] == '[' && json.Unmarshal(raw, &list) == nil:
		for _, one := range list {
			size += digest(h, one, depth+1)
		}
	case depth < deepest && raw[0] == '{' && json.Unmarshal(raw, &fields) == nil:
		delete(fields, "cache_control") // it moves on with each turn
		if kind := string(fields["type"]); kind == `"text"` || kind == `"input_text"` || kind == `"output_text"` {
			return digest(h, fields["text"], depth+1)
		} else if strings.Contains(kind, "image") {
			h.Write(raw)
			return pictureSize
		}
		for _, k := range slices.Sorted(maps.Keys(fields)) {
			h.WriteString(k)
			size += digest(h, fields[k], depth+1)
		}
	default:
		h.Write(raw)
		h.WriteByte(0)
		size = len(raw)
	}
	return size
}

// repeats is how much of an earlier prompt this one says again, and how much of that comes before the first change, both
// as shares of the earlier one. what is that change.
func (p prompt) repeats(was prompt) (share, untouched float64, what string) {
	first := 0
	for first < min(len(p.said), len(was.said)) && p.said[first] == was.said[first] {
		first++
	}
	had, all, again, start := map[uint64]int{}, 0, 0, 0
	for _, m := range p.said {
		had[m.sum]++
	}
	for i, m := range was.said {
		if all += m.size; i < first {
			start += m.size
		}
		if had[m.sum] > 0 {
			had[m.sum]--
			again += m.size
		}
	}
	if again == 0 || again*2 < all {
		return 0, 0, "" // another thread of the session, or one that was summed up to begin afresh
	}
	if first < len(was.said) {
		what = fmt.Sprintf("message %d of %d", first+1, len(was.said))
	}
	head := was.tools.size + was.orders.size
	if p.orders == was.orders {
		again += was.orders.size
	} else {
		what = "instructions"
	}
	if p.tools == was.tools {
		again += was.tools.size
	} else {
		what = "tools"
	}
	if start += head; p.orders != was.orders || p.tools != was.tools {
		start = 0
	}
	return float64(again) / float64(head+all), float64(start) / float64(head+all), what
}

// reads looks at what a request says while a model works on it, and gives what of it was read again once that is done.
func (a *again) reads(r *Record, body []byte) func(tells bool) *Again {
	if r.Talk == "" || len(body) < 2*leastAgain {
		return func(bool) *Again { return nil }
	}
	looked := make(chan prompt, 1)
	go func() { looked <- a.look(body) }()
	return func(tells bool) *Again { return a.of(r, <-looked, tells) }
}

// of says what a request that has been answered read again, and keeps its prompt for the next one. tells is whether the
// server said what came from its cache. Some always say nothing did, so one is only taken to have lost what it had when it
// has been seen to use its cache. What went to another server wasn't there, whatever that one says later.
func (a *again) of(r *Record, p prompt, tells bool) *Again {
	if r.In == 0 { // nobody read it, or nobody counted
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	now := pastRead{prompt: p, where: whereOf(r), name: r.Model + " on " + r.Machine, in: r.In, at: r.At.Add(time.Duration(r.waited()) * time.Millisecond)}
	if r.Cached > 0 {
		a.reports[now.where] = true
	}
	t := a.talks[r.Talk]
	if t == nil {
		t = &readings{}
		a.talks[r.Talk] = t
	}
	var out *Again
	if r.Status == 200 && (tells || a.reports[now.where]) {
		out = t.lost(r, now)
	}
	if out != nil && out.Why != againMoved && !a.reports[now.where] {
		out = nil
	}
	a.keep(t, now)
	return out
}

func (t *readings) lost(r *Record, now pastRead) *Again {
	var best *pastRead
	var had, untouched int
	var what string
	for i := range t.all {
		was := &t.all[i]
		if was.at.After(r.At) { // it was still being read
			continue
		}
		share, start, change := now.repeats(was.prompt)
		if n := int(share * float64(was.in)); n > had || n == had && n > 0 && was.at.After(best.at) {
			best, had, untouched, what = was, n, int(start*float64(was.in)), change
		}
	}
	lost := had - r.Cached
	if best == nil || lost < leastAgain || lost*5 < had {
		return nil
	}
	if untouched-r.Cached < lost/2 {
		return &Again{Tokens: lost, Why: againChanged, What: what}
	}
	var here *pastRead
	for i := range t.all {
		if was := &t.all[i]; was.where == now.where && !was.at.After(r.At) {
			if _, start, _ := now.repeats(was.prompt); int(start*float64(was.in))-r.Cached >= lost/2 && (here == nil || was.at.After(here.at)) {
				here = was
			}
		}
	}
	if here != nil {
		return &Again{Tokens: lost, Why: againGone, What: here.name, After: int(r.At.Sub(here.at).Seconds())}
	}
	return &Again{Tokens: lost, Why: againMoved, What: best.name}
}

// keep puts a prompt with the others of its conversation, in place of those it goes on from at the same server.
func (a *again) keep(t *readings, now pastRead) {
	before := t.size()
	t.all = slices.DeleteFunc(t.all, func(was pastRead) bool {
		return was.where == now.where && was.tools == now.tools && was.orders == now.orders && len(was.said) <= len(now.said) && slices.Equal(was.said, now.said[:len(was.said)])
	})
	if len(t.all) >= mostReadings {
		t.all = slices.Delete(t.all, 0, 1)
	}
	t.all, t.last = append(t.all, now), now.at
	if a.parts += t.size() - before; a.parts <= mostParts {
		return
	}
	for _, id := range slices.SortedFunc(maps.Keys(a.talks), func(x, y string) int { return a.talks[x].last.Compare(a.talks[y].last) }) {
		if a.parts <= mostParts/2 || a.talks[id] == t {
			break
		}
		a.parts -= a.talks[id].size()
		delete(a.talks, id)
	}
}

func (t *readings) size() (n int) {
	for _, r := range t.all {
		n += len(r.said) + 8
	}
	return n
}
