package gateway

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// keeper is a model server with a real cache: it keeps every prompt it has read, and reads only what differs from them.
type keeper struct {
	mu     sync.Mutex
	had    []string
	silent bool // it says that nothing comes from its cache, always
	takes  time.Duration
}

func (k *keeper) forget() { k.mu.Lock(); k.had = nil; k.mu.Unlock() }

func (k *keeper) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var ask struct {
		Tools    []any
		Messages []struct {
			Role    string
			Content any
		}
	}
	json.Unmarshal([]byte(body(r)), &ask)
	tools, _ := json.Marshal(ask.Tools)
	text := string(tools)
	for _, m := range ask.Messages {
		text += "\n" + m.Role + ": "
		if list, ok := m.Content.([]any); ok {
			for _, one := range list {
				text += fmt.Sprint(one.(map[string]any)["text"])
			}
		} else {
			text += fmt.Sprint(m.Content)
		}
	}
	k.mu.Lock()
	most := 0
	for _, was := range k.had {
		n := 0
		for n < min(len(was), len(text)) && was[n] == text[n] {
			n++
		}
		most = max(most, n)
	}
	k.mu.Unlock()
	time.Sleep(k.takes)
	k.mu.Lock()
	k.had = append(k.had, text)
	k.mu.Unlock()
	if k.silent {
		most = 0
	}
	spends(len(text)/4, most/4, 5, 0)(w, r)
}

// task is a coding tool's conversation, sent the way Claude Code does it: the mark for a cache is on the last message only,
// which is a list with one text, and is plain text a turn later.
type task struct {
	y       *yard
	name    string // of the session
	system  string
	tools   string
	said    []string
	replies int
}

// long is a text of so many times what, no two the same.
func long(what string, times int) string {
	var out strings.Builder
	for i := range times {
		fmt.Fprintf(&out, "%s %d\n", what, i)
	}
	return out.String()
}

func (c *task) body(model string) string {
	var all []string
	for i, text := range c.said {
		role := []string{"user", "assistant"}[i%2]
		if i == len(c.said)-1 {
			all = append(all, fmt.Sprintf(`{"role":%q,"content":[{"type":"text","text":%q,"cache_control":{"type":"ephemeral"}}]}`, role, text))
		} else {
			all = append(all, fmt.Sprintf(`{"role":%q,"content":%q}`, role, text))
		}
	}
	return fmt.Sprintf(`{"model":%q,"max_tokens":50,"system":[{"type":"text","text":"x-anthropic-billing-header: %d"},{"type":"text","text":%q,"cache_control":{"type":"ephemeral"}}],"tools":[{"name":"read","description":%q,"input_schema":{"type":"object"}}],"messages":[%s]}`,
		model, len(c.said), c.system, c.tools, strings.Join(all, ","))
}

// ask sends the conversation as it is, and gives what the log says was read again. The tool then has something new to say.
func (c *task) ask(model string) *Again {
	c.y.t.Helper()
	if res, text := c.y.post("/v1/messages", c.body(model), "X-Claude-Code-Session-Id", c.name); res.StatusCode != 200 {
		c.y.t.Fatalf("%d %s", res.StatusCode, text)
	}
	c.y.settled(c.y.g.store.Keys()[0].ID)
	r := c.y.last()
	c.replies++
	c.said = append(c.said, "Hi", long(fmt.Sprintf("result%d", c.replies), 600))
	return r.Again
}

func TestWhatWasReadAgain(t *testing.T) {
	t.Parallel()
	y, one, two, mute := newYard(t), &keeper{}, &keeper{}, &keeper{silent: true}
	y.engine("one", []string{"m"}, 4, one.ServeHTTP)
	y.engine("two", []string{"n"}, 4, two.ServeHTTP)
	y.engine("mute", []string{"q"}, 4, mute.ServeHTTP)
	begin := func(name string) *task {
		return &task{y: y, name: name, system: long("You are a coding tool. "+name, 600), tools: long("Reads a file.", 500), said: []string{"Fix it"}}
	}
	nothing := func(what string, got *Again) {
		t.Helper()
		if got != nil {
			t.Errorf("%s: %+v", what, *got)
		}
	}
	is := func(what string, got *Again, why, thing string, least, most int) {
		t.Helper()
		if got == nil {
			t.Errorf("%s isn't noticed", what)
		} else if got.Why != why || got.What != thing || got.Tokens < least || got.Tokens > most {
			t.Errorf("%s: %+v, not %s %s, %d to %d", what, *got, why, thing, least, most)
		}
	}
	// grown is a conversation of some turns, none of which lost anything.
	grown := func(name, model string) *task {
		t.Helper()
		c := begin(name)
		for i := range 4 {
			nothing(fmt.Sprintf("%s, turn %d", name, i+1), c.ask(model))
		}
		return c
	}

	c := grown("instructions", "m")
	c.system = "It is 14:05. " + c.system
	is("a clock at the start", c.ask("m"), againChanged, "instructions", 9000, 15000)
	nothing("the turn after it", c.ask("m"))

	c = begin("early")
	c.ask("m")
	c.system = "It is 14:05. " + c.system
	is("a clock at the start of a short conversation", c.ask("m"), againChanged, "instructions", 4000, 5500) // the tools come first at this server, and are still there

	c = grown("tools", "m")
	c.tools += " And a picture."
	is("another tool", c.ask("m"), againChanged, "tools", 6000, 11000)

	c = grown("pruned", "m")
	c.said[2] = "(removed)"
	is("an old result taken out", c.ask("m"), againChanged, "message 3 of 7", 3000, 5500)
	nothing("the turn after that", c.ask("m"))

	c = grown("evicted", "m")
	one.forget()
	is("a server that let go", c.ask("m"), againGone, "m on one", 9000, 16000)
	nothing("and has it again", c.ask("m"))

	c = grown("switched", "m")
	is("another model", c.ask("n"), againMoved, "m on one", 9000, 17000)
	nothing("which goes on with it", c.ask("n"))
	is("and back, where two turns are missing", c.ask("m"), againMoved, "n on two", 3500, 5600)

	// None of these lost anything, or nobody can know.
	c = grown("helpers", "m")
	helper := begin("helpers")
	helper.system, helper.said = long("You look things up.", 1200), []string{"Where is it?"}
	nothing("a helper in the same session", helper.ask("m"))
	nothing("the session after its helper", c.ask("m"))
	nothing("the helper, further on", helper.ask("m"))
	c.said = []string{"In short: " + long("it was fixed", 900)}
	nothing("a conversation that was summed up", c.ask("m"))
	c = begin("title")
	c.said[0] = long("pasted", 800)
	for range 4 {
		c.ask("m")
	}
	helper = begin("title")
	helper.system, helper.said = "Give this a title.", c.said[:1:1]
	nothing("a helper that is given the first message", helper.ask("m"))
	c = grown("a server that always says nothing came from its cache", "q")
	mute.forget()
	nothing("what it can't say", c.ask("q"))
	c = begin("small")
	c.system, c.tools = "You are a coding tool.", "Reads."
	c.ask("m")
	c.ask("m") // 1,800 tokens by now
	one.forget()
	nothing("a small prompt", c.ask("m"))

	// The same at once: the second can't have what the first is still reading.
	one.takes = 150 * time.Millisecond
	c = begin("at once")
	var all sync.WaitGroup
	for range 3 {
		all.Go(func() { y.post("/v1/messages", c.body("m"), "X-Claude-Code-Session-Id", c.name) })
	}
	all.Wait()
	for _, r := range y.g.ledger.latest(3, func(Record) bool { return true }) {
		nothing("one of three at once", r.Again)
	}

	// The conversation, the log and the metrics say it too.
	_, text := y.send("GET", "/api/conversations?limit=200", "", y.admin()...)
	var got struct{ Conversations []Talk }
	json.Unmarshal([]byte(text), &got)
	sums := map[int]int{}
	for _, talk := range got.Conversations {
		if sums[talk.Losses]++; (talk.Losses > 0) != (talk.Again > leastAgain) {
			t.Errorf("a conversation that lost its cache %d times read %d tokens again", talk.Losses, talk.Again)
		}
	}
	if sums[1] != 5 || sums[2] != 1 || len(sums) != 3 {
		t.Errorf("conversations by how often they lost it: %v", sums)
	}
	for path, want := range map[string]int{"/api/requests?again=1": 7, "/api/conversations?again=1": 6} {
		var some struct{ Total int }
		if _, text = y.send("GET", path, "", y.admin()...); json.Unmarshal([]byte(text), &some) != nil || some.Total != want {
			t.Errorf("%s finds %d, not %d", path, some.Total, want)
		}
	}
	if _, text = y.send("GET", "/metrics", "", y.admin()...); !strings.Contains(text, `inferyard_read_again_tokens_total{tool="tests",model="m",machine="one",why="gone"} `) {
		t.Errorf("the metrics don't say it:\n%s", text)
	}
}

// What is the same to a server is the same here, however the tool writes it down.
func TestWhatIsTheSamePrompt(t *testing.T) {
	a := newAgain()
	said := func(m string) part {
		return a.look([]byte(`{"messages":[{"role":"user","content":"x"},` + m + `]}`)).said[1]
	}
	for _, c := range []struct {
		one, two string
		same     bool
	}{
		{`{"role":"user","content":"Go on"}`, `{"content":[{"type":"text","text":"Go on","cache_control":{"type":"ephemeral"}}],"role":"user"}`, true},
		{`{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"}]}`, `{"role":"user","content":[{"tool_use_id":"t1","type":"tool_result","content":[{"type":"text","text":"ok"}],"cache_control":{"type":"ephemeral"}}]}`, true},
		{`{"role":"user","content":[{"type":"input_text","text":"Go on"}]}`, `{"role":"user","content":"Go on"}`, true},
		{`{"role":"user","content":"Go on"}`, `{"role":"user","content":"Go on."}`, false},
		{`{"role":"user","content":"Go on"}`, `{"role":"assistant","content":"Go on"}`, false},
		{`{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"}]}`, `{"role":"user","content":[{"type":"tool_result","tool_use_id":"t2","content":"ok"}]}`, false},
		{`{"role":"user","content":[{"type":"text","text":"ab"},{"type":"text","text":"c"}]}`, `{"role":"user","content":[{"type":"text","text":"a"},{"type":"text","text":"bc"}]}`, false},
	} {
		if (said(c.one) == said(c.two)) != c.same {
			t.Errorf("the same is not %v: %s and %s", c.same, c.one, c.two)
		}
	}
	if n := said(`{"role":"user","content":[{"type":"image","source":{"type":"base64","data":"` + strings.Repeat("A", 1<<20) + `"}}]}`).size; n > 2*pictureSize {
		t.Errorf("a picture counts for %d", n)
	}
}

func TestOldPromptsAreForgotten(t *testing.T) {
	a, now := newAgain(), time.Now()
	said := make([]part, 20000)
	for i := range 200 {
		for turn := range 3 { // a conversation that goes on takes the place of what it was
			a.of(&Record{Talk: fmt.Sprint(i), Status: 200, In: 5, Model: "m", At: now.Add(time.Duration(i*10+turn) * time.Second)}, prompt{said: said[:19000+turn]}, true)
		}
		if n := len(a.talks[fmt.Sprint(i)].all); n != 1 {
			t.Fatalf("%d prompts of one conversation that went on", n)
		}
	}
	size := 0
	for _, talk := range a.talks {
		size += talk.size()
	}
	if size != a.parts || size > mostParts || a.talks["199"] == nil || a.talks["0"] != nil {
		t.Errorf("%d parts are kept, and %d counted, of %d conversations", size, a.parts, len(a.talks))
	}
}
