package gateway

import (
	"bytes"
	"encoding/json"
	"fmt"
	"hash/maphash"
	"io"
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
	tools, orders, said []part // its tools, its instructions in pieces, and its messages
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
	p := prompt{tools: a.each(top.Tools), orders: a.pieces(first2(top.System, top.Instructions))}
	said := first2(top.Messages, top.Input)
	var list []json.RawMessage
	var first struct{ Role string }
	if len(p.orders) == 0 && json.Unmarshal(said, &list) == nil && len(list) > 1 && json.Unmarshal(list[0], &first) == nil && (first.Role == "system" || first.Role == "developer") {
		p.orders = a.pieces(list[0])
		said, _ = json.Marshal(list[1:])
	}
	p.said = a.each(said)
	return p
}

// each is a part for every member of a list. What isn't a list is one part.
func (a *again) each(raw json.RawMessage) (out []part) {
	var list []json.RawMessage
	if len(raw) == 0 {
		return nil
	} else if json.Unmarshal(raw, &list) != nil {
		list = []json.RawMessage{raw}
	}
	for _, one := range list {
		var h maphash.Hash
		h.SetSeed(a.seed)
		size := digest(&h, one, 0)
		out = append(out, part{h.Sum64(), size})
	}
	return out
}

// pieces cuts a long text after certain words, about every thirty. A change in one place, such as the time of day, then
// leaves the other pieces as they were, wherever they have moved to.
func (a *again) pieces(raw json.RawMessage) (out []part) {
	var text bytes.Buffer
	digest(&text, raw, 0)
	all, from, word := text.Bytes(), 0, 0
	for i, c := range all {
		if c != ' ' && c != '\\' && i < len(all)-1 { // a new line is \n in JSON
			continue
		}
		if i == len(all)-1 || i > word && maphash.Bytes(a.seed, all[word:i])%30 == 0 {
			out = append(out, part{maphash.Bytes(a.seed, all[from:i+1]), i + 1 - from})
			from = i + 1
		}
		word = i + 1
	}
	return out
}

// digest writes down something said, without the marks for a cache on it, and the same whether it is one text or a list of one.
func digest(h io.Writer, raw json.RawMessage, depth int) (size int) {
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
			io.WriteString(h, k)
			size += digest(h, fields[k], depth+1)
		}
	default:
		h.Write(raw)
		h.Write([]byte{0})
		size = len(raw)
	}
	return size
}

// repeats is how much of an earlier prompt this one says again, and how much of that comes before the first change, both
// as shares of the earlier one. what is that change.
func (p prompt) repeats(was prompt) (share, untouched float64, what string) {
	tools, orders, said := compare(p.tools, was.tools), compare(p.orders, was.orders), compare(p.said, was.said)
	if said.again == 0 || said.again*2 < said.all {
		return 0, 0, "" // another thread of the session, or one that was summed up to begin afresh
	}
	start := tools.all + orders.all + said.start
	switch { // whichever of tools and instructions a model is given first, nothing after a change in them is kept
	case !slices.Equal(p.tools, was.tools):
		what, start = "tools", 0
	case !slices.Equal(p.orders, was.orders):
		what, start = "instructions", orders.start
	case said.first < len(was.said):
		what = fmt.Sprintf("message %d of %d", said.first+1, len(was.said))
	}
	all := float64(tools.all + orders.all + said.all)
	return float64(tools.again+orders.again+said.again) / all, float64(start) / all, what
}

// shared is what two lists of parts have in common, by size: in all, and before the first that differs.
type shared struct{ first, all, again, start int }

func compare(now, was []part) (out shared) {
	for out.first < min(len(now), len(was)) && now[out.first] == was[out.first] {
		out.start += was[out.first].size
		out.first++
	}
	had := make(map[uint64]int, len(now))
	for _, m := range now {
		had[m.sum]++
	}
	for _, m := range was {
		if out.all += m.size; had[m.sum] > 0 {
			had[m.sum]--
			out.again += m.size
		}
	}
	return out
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
		return was.where == now.where && slices.Equal(was.tools, now.tools) && slices.Equal(was.orders, now.orders) && len(was.said) <= len(now.said) && slices.Equal(was.said, now.said[:len(was.said)])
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
		n += len(r.tools) + len(r.orders) + len(r.said) + 8
	}
	return n
}
