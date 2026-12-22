package gateway

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hfeixas/inferyard/internal/detect"
)

// sky is a pretend cloud behind a proxy: it lists more than it answers for.
type sky struct {
	mu     sync.Mutex
	there  []string
	asked  map[string]int
	refuse func(w http.ResponseWriter, model string) bool                        // its way of turning names down, when it isn't Azure's
	first  func(w http.ResponseWriter, r *http.Request, model, body string) bool // what goes before all of this
	wrote  int
}

func (c *sky) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var ask struct {
		Model    string
		Messages []any
	}
	body, _ := io.ReadAll(r.Body)
	json.Unmarshal(body, &ask)
	if c.first != nil && c.first(w, r, ask.Model, string(body)) {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(ask.Messages) == 0 && ask.Model != "" { // the agent sends {} to see which APIs there are
		c.asked[ask.Model]++
	}
	switch {
	case c.refuse != nil && c.refuse(w, ask.Model):
	case !slices.Contains(c.there, ask.Model):
		w.WriteHeader(404)
		fmt.Fprint(w, `{"error":{"code":"DeploymentNotFound","message":"The API deployment for this resource does not exist."}}`)
	case len(ask.Messages) == 0:
		w.WriteHeader(400)
		fmt.Fprint(w, `{"error":{"code":"empty_array","message":"Invalid 'messages': empty array."}}`)
	default:
		c.wrote++
		fmt.Fprint(w, `{"choices":[{"index":0,"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":1}}`)
	}
}

// under puts a sky with n models listed into a yard.
func (y *yard) under(c *sky, n int) (at string) {
	y.t.Helper()
	c.asked = map[string]int{}
	srv := httptest.NewServer(c)
	y.t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	at = place("proxy", port)
	y.g.store.Share(at, true)
	y.shape = func(s *detect.Server) {
		*s = detect.Server{Port: port, Engine: "azure", State: detect.Ready, Base: srv.URL, APIs: []string{"chat"}, Cloud: true}
		for i := range n {
			s.Models = append(s.Models, detect.Model{ID: "m" + strconv.Itoa(i), Loaded: true, Kind: "chat"})
		}
	}
	y.engine("proxy", nil, 0, nil)
	y.shape = nil
	return at
}

func (y *yard) offers() (ids []string) {
	for _, b := range y.g.fleet.backends() {
		ids = append(ids, b.model.ID)
	}
	return ids
}

func (y *yard) looked(at string) {
	y.t.Helper()
	within(y.t, 15*time.Second, "the cloud's list was never looked at", func() bool { left, last := y.g.catalogue.looking(at); return left == 0 && !last.IsZero() })
}

func TestOnlyWhatIsSetUpAtACloudIsOffered(t *testing.T) {
	t.Parallel()
	y, c := newYard(t), &sky{there: []string{"m3", "m17", "m29"}}
	at := y.under(c, 40)
	y.looked(at)
	if got := y.offers(); !slices.Equal(got, []string{"m17", "m29", "m3"}) {
		t.Fatalf("offers %v", got)
	}
	if c.wrote != 0 {
		t.Errorf("%d answers were written, and could have to be paid for", c.wrote)
	}
	s := y.g.fleet.view()[0].Servers[0]
	if s.Count != 3 || s.Unset != 37 || len(s.Models) != 3 || s.Checked == nil {
		t.Errorf("the page is told of %d models, %d not set up, %d shown, checked %v", s.Count, s.Unset, len(s.Models), s.Checked)
	}
	if res, body := y.post("/v1/chat/completions", model("m17")); res.StatusCode != 200 || !strings.Contains(body, "hello") {
		t.Errorf("one that is there: %d %s", res.StatusCode, body)
	}
	if res, body := y.post("/v1/chat/completions", model("m4")); res.StatusCode == 200 || !strings.Contains(body, "isn't set up there") {
		t.Errorf("one that isn't there: %d %s", res.StatusCode, body)
	}
	if res, body := y.send("GET", "/api/clouds", "", y.admin()...); res.StatusCode != 200 || strings.Count(body, `"id"`) != 3 || !strings.Contains(body, `"machine":"proxy"`) {
		t.Errorf("the page's list: %d %s", res.StatusCode, body)
	}

	// Set up since: found when somebody asks for another look.
	c.mu.Lock()
	c.there = append(c.there, "m4")
	c.mu.Unlock()
	if res, _ := y.send("POST", "/api/clouds", fmt.Sprintf(`{"place":%q}`, at)); res.StatusCode != 401 && res.StatusCode != 403 {
		t.Errorf("a tool's key had the list looked at again: %d", res.StatusCode)
	}
	if res, body := y.send("POST", "/api/clouds", fmt.Sprintf(`{"place":%q}`, at), y.admin()...); res.StatusCode != 204 {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	within(t, 15*time.Second, "m4 was never found", func() bool { return slices.Contains(y.offers(), "m4") })

	// It is remembered, so a gateway that restarts asks nothing.
	if again := newCatalogue(y.g.catalogue.path[:len(y.g.catalogue.path)-len("/clouds.json")]); !again.gone(at, "m5") || again.gone(at, "m4") {
		t.Error("what was found is forgotten when the gateway restarts")
	}
}

// A cloud that can't tell, or won't now, loses nothing.
func TestACloudThatCannotTellKeepsItsModels(t *testing.T) {
	for name, c := range map[string]*sky{
		"answers to any name": {refuse: func(w http.ResponseWriter, _ string) bool { fmt.Fprint(w, `{"choices":[]}`); return true }},
		"looks at the question first": {refuse: func(w http.ResponseWriter, _ string) bool {
			w.WriteHeader(400)
			fmt.Fprint(w, `{"error":{"message":"messages must not be empty"}}`)
			return true
		}},
		"is too busy": {refuse: func(w http.ResponseWriter, _ string) bool { w.WriteHeader(429); return true }},
		"is down":     {refuse: func(w http.ResponseWriter, _ string) bool { w.WriteHeader(502); return true }},
		"names the model in its refusal": {there: []string{"m1"}, refuse: func(w http.ResponseWriter, m string) bool {
			if m == "m1" {
				return false
			}
			w.WriteHeader(400)
			fmt.Fprintf(w, `{"error":{"code":"invalid_request_error","message":"The model %s does not exist"}}`, m)
			return true
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			y, want := newYard(t), 30
			if c.there != nil {
				want = 1
			}
			at := y.under(c, 30)
			within(t, 15*time.Second, "it was never asked", func() bool {
				c.mu.Lock()
				defer c.mu.Unlock()
				left, _ := y.g.catalogue.looking(at)
				return c.asked[madeUp] > 0 && left == 0
			})
			if got := len(y.offers()); got != want {
				t.Errorf("offers %d of its models, not %d", got, want)
			}
		})
	}
}

// One busy model among others isn't lost, and a short list isn't questioned.
func TestAShortListIsLeftAlone(t *testing.T) {
	t.Parallel()
	y, c := newYard(t), &sky{there: []string{"m1"}}
	y.under(c, 5)
	time.Sleep(lookAgain + 500*time.Millisecond)
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.asked) > 0 || len(y.offers()) != 5 {
		t.Errorf("asked %v, offers %v", c.asked, y.offers())
	}
}
