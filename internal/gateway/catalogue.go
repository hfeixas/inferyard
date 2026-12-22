package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hfeixas/inferyard/internal/detect"
)

// A proxy to a cloud lists everything the cloud has, and much of it answers only once somebody has set it up there:
// Azure lists some 600 models to an account with a hundred. A question with no messages shows which are there. One that
// isn't is refused the way a made up name is, and the others say what is wrong with the question. Nothing is written,
// so there is nothing to pay for.
type catalogue struct {
	path string
	mu   sync.Mutex
	at   map[string]*shelf // by place
}

// shelf is what is known of one proxy's list.
type shelf struct {
	At time.Time `json:"at,omitzero"` // of the last look at all of it
	// Gone has each model that was asked about, and whether it isn't there.
	Gone map[string]bool `json:"gone"`
	// Only has those that answer in one API and refuse chat.
	Only map[string]string `json:"only,omitempty"`
	// Rules are the ones it was looked at by. After a change of them it is looked at again.
	Rules int `json:"rules"`

	busy bool
	left int       // still to ask
	next time.Time // not to be asked before
}

const (
	manyModels = 25 // a shorter list is what somebody chose
	lookEvery  = 24 * time.Hour
	askAtOnce  = 6
	rules      = 2
	madeUp     = detect.MadeUp
)

func newCatalogue(dir string) *catalogue {
	c := &catalogue{path: filepath.Join(dir, "clouds.json"), at: map[string]*shelf{}}
	if data, err := os.ReadFile(c.path); err == nil {
		if json.Unmarshal(data, &c.at) != nil || c.at == nil {
			c.at = map[string]*shelf{}
		}
		maps.DeleteFunc(c.at, func(_ string, s *shelf) bool { return s == nil })
	}
	return c
}

// there lists a server's models without those that are only in its cloud's catalogue, and says which refuse chat.
func (c *catalogue) there(at string, s detect.Server) []detect.Model {
	if !s.Cloud {
		return s.Models
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	sh := c.at[at]
	if sh == nil {
		return s.Models
	}
	out := slices.DeleteFunc(slices.Clone(s.Models), func(m detect.Model) bool { return sh.Gone[m.ID] })
	for i, m := range out {
		if api := sh.Only[m.ID]; api != "" { // it writes all the same, whatever its cloud's list makes of it
			out[i].Only, out[i].Kind = api, "chat"
		}
	}
	return out
}

func (c *catalogue) gone(at, model string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at[at] != nil && c.at[at].Gone[model]
}

// looking says how far a look at a proxy's list is: how many are still to ask, and when all of it was last looked at.
func (c *catalogue) looking(at string) (left int, last time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if sh := c.at[at]; sh != nil {
		return sh.left, sh.At
	}
	return 0, time.Time{}
}

// again has all of a proxy's list looked at soon.
func (c *catalogue) again(at string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if sh := c.at[at]; sh != nil {
		sh.At, sh.next = time.Time{}, time.Time{}
	}
}

// due says which models to ask about now, and takes the job.
func (c *catalogue) due(at string, models []detect.Model) (ask []string, all bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	sh := c.at[at]
	if sh == nil {
		sh = &shelf{}
		c.at[at] = sh
	}
	if sh.busy || time.Now().Before(sh.next) {
		return nil, false
	}
	all = time.Since(sh.At) > lookEvery || sh.Rules != rules
	for _, m := range models {
		if _, asked := sh.Gone[m.ID]; all || !asked {
			ask = append(ask, m.ID)
		}
	}
	sh.busy, sh.left = len(ask) > 0, len(ask)
	return ask, all
}

// stock looks at the lists of the proxies in use, each once a day, and at what is new on them soon.
func (g *Gateway) stock(ctx context.Context) {
	for {
		for _, b := range g.fleet.clouds() {
			if ask, all := g.catalogue.due(b.place, b.server.Models); len(ask) > 0 {
				go g.look(ctx, b, ask, all)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(lookAgain):
		}
	}
}

// clouds lists the proxies in use whose list is long enough to be a whole catalogue.
func (f *fleet) clouds() (out []backend) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	for id, m := range f.machines {
		if m.away() {
			continue
		}
		for _, s := range m.Servers {
			if p := detect.ProviderOf(s.Engine); m.door != nil && p != nil && p.Whole {
				continue // its list holds only what can be asked for
			}
			if at := place(id, s.Port); s.Cloud && s.Front == 0 && s.State == detect.Ready && len(s.Models) >= manyModels && f.store.shared(at, false) {
				out = append(out, backend{place: at, machine: id, name: m.Name, port: s.Port, server: s, transport: m.way()})
			}
		}
	}
	return out
}

// look asks a proxy about models of its list.
func (g *Gateway) look(ctx context.Context, b backend, ask []string, all bool) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	g.fleet.changed()
	gone, only, later := map[string]bool{}, map[string]string{}, time.Duration(0)
	no, err := g.askNothing(ctx, b, madeUp, b.nearest())
	switch {
	case err != nil || no.status == 401 || no.status == 403 || no.status == 408 || no.status == 429 || no.status >= 500:
		later = 10 * time.Minute // it can't say now
	case no.status < 300: // it answers to any name
		for _, id := range ask {
			gone[id] = false
		}
	default:
		var mu sync.Mutex
		var wg sync.WaitGroup
		todo, lost := make(chan string), 0
		for range askAtOnce {
			wg.Go(func() {
				for id := range todo {
					r, err := g.askNothing(ctx, b, id, b.nearest())
					way := ""
					if err == nil && r.notChat() && detect.KindOf(id) == "chat" {
						if other, err := g.askNothing(ctx, b, id, "responses"); err == nil && (other.status == 400 || other.status == 422) && !other.like(r) {
							way = "responses" // it asks what the question is, so it would answer one
						}
					}
					mu.Lock()
					if err != nil {
						lost++
					} else if r.status != 429 && r.status < 500 {
						gone[id] = r.status == 410 || r.like(no)
						if way != "" && !gone[id] {
							only[id] = way
						}
					}
					n := g.catalogue.step(b.place)
					mu.Unlock()
					if n%50 == 0 {
						g.fleet.changed()
					}
				}
			})
		}
		for _, id := range ask {
			mu.Lock()
			enough := lost > 10
			mu.Unlock()
			if enough || ctx.Err() != nil {
				later = 10 * time.Minute
				break
			}
			todo <- id
		}
		close(todo)
		wg.Wait()
		if all && later == 0 && !slices.Contains(slices.Collect(maps.Values(gone)), false) { // it refuses everything alike, which says nothing
			for id := range gone {
				gone[id] = false
			}
		}
	}
	there, away := g.catalogue.done(b, gone, only, all, later)
	g.log.Info("looked at a cloud's list", "machine", b.name, "port", b.port, "asked", len(ask), "there", there, "not set up", away, "again", later)
	g.fleet.changed()
}

// step counts one model as asked, and says how many are left.
func (c *catalogue) step(at string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at[at].left--
	return c.at[at].left
}

// done keeps what a look has shown. What it couldn't tell stays as it was.
func (c *catalogue) done(b backend, gone map[string]bool, only map[string]string, all bool, later time.Duration) (there, away int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	sh, now, ways := c.at[b.place], map[string]bool{}, map[string]string{}
	for _, m := range b.server.Models { // and what is no longer on the list is forgotten
		if was, known := sh.Gone[m.ID]; known {
			now[m.ID], ways[m.ID] = was, sh.Only[m.ID]
		}
		if is, known := gone[m.ID]; known {
			now[m.ID], ways[m.ID] = is, only[m.ID]
		}
		if ways[m.ID] == "" {
			delete(ways, m.ID)
		}
		if now[m.ID] {
			away++
		} else {
			there++
		}
	}
	sh.Gone, sh.Only, sh.busy, sh.left, sh.next = now, ways, false, 0, time.Now().Add(max(later, time.Minute))
	if all && later == 0 {
		sh.At, sh.Rules = time.Now(), rules
	}
	if data, err := json.Marshal(c.at); err == nil {
		replace(c.path, data)
	}
	return there, away
}

// refused is how a server turned a question down.
type refused struct {
	status     int
	code, text string // the text without the model's name
}

// like says that two were turned down for the same reason.
func (r refused) like(no refused) bool {
	return r.status == no.status && (r.text == no.text || r.code != "" && r.code == no.code && r.status == 404)
}

var (
	refusesChat = regexp.MustCompile(`(?i)unsupported|not supported|only supported|not a chat model|does( not|n't) (work|support)`)
	aboutAsking = regexp.MustCompile(`(?i)param|max_tokens|messages`) // what was wrong with the question, not with asking
)

// notChat says that a model was there and turned the chat API itself down.
func (r refused) notChat() bool {
	return r.status >= 400 && r.status < 500 && refusesChat.MatchString(r.text) && !aboutAsking.MatchString(r.text)
}

// askNothing asks a model a question that has nothing in it. Should it answer all the same, it may write one token.
func (g *Gateway) askNothing(ctx context.Context, b backend, model, api string) (r refused, err error) {
	path, ask := jobs[api].paths[0], map[string]any{"model": model, "max_tokens": 1, "messages": []any{}}
	if api == "responses" {
		ask = map[string]any{"model": model, "store": false}
	}
	body, _ := json.Marshal(ask)
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "POST", fmt.Sprintf("http://machine/s/%d%s", b.port, path), bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Anthropic-Version", "2023-06-01")
	res, err := b.transport.RoundTrip(req)
	if err != nil {
		return r, err
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(res.Body, 1<<16))
	r.status, r.text = res.StatusCode, string(data)
	var said struct {
		Error struct {
			Code    any    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(data, &said) == nil && said.Error.Message != "" {
		r.text = said.Error.Message
		if said.Error.Code != nil {
			r.code = fmt.Sprint(said.Error.Code)
		}
	}
	r.text = strings.ReplaceAll(r.text, model, "")
	return r, nil
}

// checkCloud has a proxy's list looked at again, because someone has just set a model up there.
func (g *Gateway) checkCloud(w http.ResponseWriter, r *http.Request) {
	var in struct{ Place string }
	if json.NewDecoder(r.Body).Decode(&in) != nil || in.Place == "" {
		http.Error(w, "say which server", 400)
		return
	}
	g.catalogue.again(in.Place)
	if name, is := strings.CutPrefix(machineAt(in.Place), accountID); is {
		g.accounts.hurry(name)
	}
	w.WriteHeader(204)
}

// inClouds lists the models of the proxies in use, which are too many to go with the fleet.
func (g *Gateway) inClouds(w http.ResponseWriter, r *http.Request) {
	type model struct {
		ID      string        `json:"id"`
		Kind    string        `json:"kind"`
		Context int           `json:"context,omitempty"`
		Vision  bool          `json:"vision,omitempty"`
		Place   string        `json:"place"`
		Machine string        `json:"machine"`
		Price   *detect.Price `json:"price,omitempty"`
		Made    int64         `json:"made,omitempty"`
		Ends    int64         `json:"ends,omitempty"`
	}
	out := []model{}
	for _, b := range g.fleet.backends() {
		if b.cloud() {
			out = append(out, model{b.model.ID, b.model.Kind, b.model.Context, b.model.Vision, b.place, b.name, g.price(b), b.model.Made, b.model.Ends})
		}
	}
	reply(w, out)
}
