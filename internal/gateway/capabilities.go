package gateway

import (
	"encoding/json"
	"errors"
	"io"
	"maps"
	"math"
	"net/http"
	"slices"
	"strings"

	"github.com/hfeixas/inferyard/internal/detect"
	"github.com/hfeixas/inferyard/internal/translate"
)

// Zero limits and nil switches mean “inherit”. In particular a server can say no
// even if another deployment of the very same model accepts images or tools.
type capabilities struct {
	Context     int               `json:"context,omitempty"`
	Output      int               `json:"output,omitempty"`
	Vision      *bool             `json:"vision,omitempty"`
	ToolSupport *bool             `json:"toolSupport,omitempty"`
	Reasoning   *detect.Reasoning `json:"reasoning,omitempty"`
}

func capabilitiesOf(m detect.Model) capabilities {
	c := capabilities{Context: m.Context, Output: m.Output, ToolSupport: m.ToolSupport, Reasoning: m.Reasoning}
	if m.Vision || m.VisionKnown {
		c.Vision = new(m.Vision)
	}
	return c
}

func (c capabilities) check() error {
	if c.Context < 0 || c.Output < 0 || c.Context > math.MaxInt32 || c.Output > math.MaxInt32 {
		return errors.New("use whole token counts from 1 to 2,147,483,647, or leave them blank")
	}
	if c.Context != 0 && c.Output > c.Context {
		return errors.New("the output limit can't be larger than the context window")
	}
	r := c.Reasoning
	if r == nil {
		return nil
	}
	if !r.Supported && (len(r.Efforts) != 0 || r.Default != "" || r.Required || r.AdaptiveOnly) {
		return errors.New("a model without reasoning can't have effort settings")
	}
	for i, level := range r.Efforts {
		if translate.EffortRank(level) < 0 || slices.Contains(r.Efforts[:i], level) {
			return errors.New("choose each supported effort level only once")
		}
		if level == "none" && (r.Required || len(r.Efforts) == 1) {
			return errors.New("off is only available alongside an optional reasoning level")
		}
	}
	if r.Default != "" && !slices.Contains(r.Efforts, r.Default) {
		return errors.New("choose a default from the supported effort levels")
	}
	return nil
}

func (c capabilities) apply(m *detect.Model) {
	if c.Context != 0 {
		m.Context = c.Context
	}
	if c.Output != 0 {
		m.Output = c.Output
	}
	if c.Vision != nil {
		m.Vision, m.VisionKnown = *c.Vision, true
	}
	if c.ToolSupport != nil {
		m.ToolSupport = c.ToolSupport
	}
	if c.Reasoning != nil {
		m.Reasoning = c.Reasoning
	}
}

// Overrides are indexed first by place (empty for every server), then by exact
// model ID. Readers retain immutable snapshots for the duration of a fleet scan.
type overrides map[string]map[string]capabilities

func (st *Store) overrides() overrides {
	st.mu.RLock()
	defer st.mu.RUnlock()
	return st.s.Capabilities
}

func (st *Store) setCapabilities(at, id string, c capabilities) error {
	if err := c.check(); err != nil {
		return err
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	old := st.s.Capabilities
	next := maps.Clone(old)
	if next == nil {
		next = overrides{}
	}
	models := maps.Clone(old[at])
	if c == (capabilities{}) {
		delete(models, id)
	} else {
		if models == nil {
			models = map[string]capabilities{}
		}
		models[id] = c
	}
	if len(models) == 0 {
		delete(next, at)
	} else {
		next[at] = models
	}
	st.s.Capabilities = next
	if err := st.save(); err != nil {
		st.s.Capabilities = old
		return err
	}
	return nil
}

// Called under the store lock when a machine or cloud account is removed.
func (st *Store) forgetCapabilities(id string) {
	next := maps.Clone(st.s.Capabilities)
	maps.DeleteFunc(next, func(at string, _ map[string]capabilities) bool { return at != "" && machineAt(at) == id })
	st.s.Capabilities = next
}

func (o overrides) resolve(at string, m detect.Model) detect.Model {
	if len(o) != 0 {
		o[""][m.ID].apply(&m)
		if at != "" {
			o[at][m.ID].apply(&m)
		}
	}
	if m.Context > 0 && m.Output > m.Context {
		m.Output = m.Context
	}
	return m
}

// A successful tool call is evidence when the engine and registry said nothing.
func (f *fleet) detected(at string, m detect.Model) detect.Model {
	if m.ToolSupport == nil && m.Kind == "chat" && f.tools(at, m.ID) {
		m.ToolSupport = new(true)
	}
	return m
}

func (f *fleet) findModel(at, id string) (detect.Model, bool) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	for key, machine := range f.machines {
		for _, server := range machine.Servers {
			where := place(key, server.Port)
			if at != "" && where != at {
				continue
			}
			for _, m := range server.Models {
				if m.ID == id {
					return f.detected(where, m), true
				}
			}
		}
	}
	return detect.Model{}, false
}

func (g *Gateway) capabilities(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID    string `json:"id"`
		Place string `json:"place"`
		capabilities
	}
	if r.Method == http.MethodPut {
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
		dec.DisallowUnknownFields()
		if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF {
			http.Error(w, "those model capabilities can't be read", 400)
			return
		}
	} else {
		in.ID, in.Place = r.URL.Query().Get("id"), r.URL.Query().Get("place")
	}
	if strings.TrimSpace(in.ID) == "" {
		http.Error(w, "choose a model", 400)
		return
	}
	model, found := g.fleet.findModel(in.Place, in.ID)
	o := g.store.overrides()
	if !found && o[in.Place][in.ID] == (capabilities{}) {
		http.Error(w, "that model isn't listed there", 404)
		return
	}
	if r.Method == http.MethodPut {
		if bad(w, g.store.setCapabilities(in.Place, in.ID, in.capabilities)) {
			return
		}
		g.events.say("fleet", nil)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	model.ID = in.ID
	var server capabilities
	if in.Place != "" {
		server = o[in.Place][in.ID]
	}
	reply(w, map[string]capabilities{"detected": capabilitiesOf(model), "model": o[""][in.ID], "server": server, "effective": capabilitiesOf(o.resolve(in.Place, model))})
}
