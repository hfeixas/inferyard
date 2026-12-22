package gateway

import (
	"container/list"
	"sync"
	"time"
)

// recalls keeps, for a while and only in memory, what models that think in secret wrote, so that it can be handed back
// to them word for word when their conversation goes on. The thoughts in it are sealed: only the model can read them.
type recalls struct {
	mu   sync.Mutex
	by   map[string]*list.Element
	old  *list.List // the oldest first
	size int
}

type memo struct {
	key   string
	items []byte
	at    time.Time
}

const (
	mostKept = 64 << 20 // bytes, of all conversations together
	keptFor  = 24 * time.Hour
)

func newRecalls() *recalls { return &recalls{by: map[string]*list.Element{}, old: list.New()} }

func (r *recalls) drop(e *list.Element) {
	k := r.old.Remove(e).(*memo)
	delete(r.by, k.key)
	r.size -= len(k.key) + len(k.items)
}

func (r *recalls) keep(key string, items []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if e := r.by[key]; e != nil {
		r.drop(e)
	}
	if len(items) > mostKept/16 {
		return
	}
	r.by[key] = r.old.PushBack(&memo{key, items, time.Now()})
	r.size += len(key) + len(items)
	for e := r.old.Front(); e != nil && (r.size > mostKept || time.Since(e.Value.(*memo).at) > keptFor); e = r.old.Front() {
		r.drop(e)
	}
}

func (r *recalls) kept(key string) []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	e := r.by[key]
	if e == nil {
		return nil
	}
	if time.Since(e.Value.(*memo).at) > keptFor {
		r.drop(e)
		return nil
	}
	return e.Value.(*memo).items
}

// memory is the part of it that one client has of one model at one server. No other can have its thoughts back.
type memory struct {
	of  *recalls
	who string
}

func (m memory) Keep(key string, items []byte) { m.of.keep(m.who+" "+key, items) }
func (m memory) Kept(key string) []byte        { return m.of.kept(m.who + " " + key) }
