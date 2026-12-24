package gateway

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hfeixas/inferyard/internal/detect"
)

const (
	claudeCode = `"max_tokens":32000,"thinking":{"type":"adaptive"},"system":[{"type":"text","text":"You are Claude Code, Anthropic's official CLI for Claude."}],"tools":[{"name":"Task","description":"Launch an agent","input_schema":{"type":"object","properties":{"name":{"type":"string"}}}},{"name":"Bash","description":"Runs a command","input_schema":{"type":"object"}},{"name":"Edit","input_schema":{"type":"object"}}]`
	codex      = `"instructions":"You are Codex, a coding agent.","tools":[{"type":"function","name":"exec_command","parameters":{"type":"object"}},{"type":"custom","name":"apply_patch"}],"reasoning":{"effort":"high"}`
	weather    = `"tools":[{"type":"function","function":{"name":"get_weather","parameters":{"type":"object","properties":{"city":{"type":"string"}}}}}]`
	picture    = `{"type":"image_url","image_url":{"url":"data:image/png;base64,iVBORw0KGgo="}}`
)

func user(text string) string {
	t, _ := json.Marshal(text)
	return `"messages":[{"role":"user","content":` + string(t) + `}]`
}

// The shapes real clients send: Claude Code, Codex, opencode, Cline, Open WebUI, SDKs, scripts and chat pages.
var shapes = []struct{ name, kind, body string }{
	{"Claude Code, a small request", "code", claudeCode + `,"messages":[{"role":"user","content":[{"type":"text","text":"<system-reminder>\nToday is Monday.\n</system-reminder>"},{"type":"text","text":"hello"}]}]`},
	{"Claude Code, reading a result", "code", claudeCode + `,"messages":[{"role":"user","content":"look"},{"role":"assistant","content":[{"type":"tool_use","id":"a","name":"Bash","input":{}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"a","content":"a title"}]}]`},
	{"Claude Code, naming the conversation", "quick", `"max_tokens":32000,"system":[{"type":"text","text":"Generate a concise, sentence-case title (3-7 words) that captures the main topic or goal of this coding session."}],` + user("fix the login function in auth.py")},
	{"Claude Code, checking its quota", "quick", `"max_tokens":1,` + user("quota")},
	{"Claude Code, a screenshot", "vision", claudeCode + `,"messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"iVBORw0KGgo="}},{"type":"text","text":"why is this off?"}]}]`},
	{"Claude Code, an image in a tool's result", "vision", claudeCode + `,"messages":[{"role":"user","content":[{"type":"tool_result","tool_use_id":"a","content":[{"type":"image","source":{"type":"base64","data":"iVBORw0KGgo="}}]}]}]`},
	{"Codex", "code", codex + `,"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"make it faster"}]}]`},
	{"Codex, with a picture", "vision", codex + `,"input":[{"type":"message","role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64,iVBORw0KGgo="}]}]`},
	{"Codex, its own shell tool", "code", `"tools":[{"type":"local_shell"}],"input":"go on"`},
	{"opencode", "code", `"tools":[{"type":"function","function":{"name":"bash"}},{"type":"function","function":{"name":"webfetch"}}],` + user("hi")},
	{"opencode, naming the conversation", "quick", `"messages":[{"role":"system","content":"You are a title generator. You output ONLY a thread title. Nothing else."},{"role":"user","content":"Generate a title for this conversation:\n"},{"role":"user","content":"debug the parser"}]`},
	{"Cline, tools in its prompt", "code", `"messages":[{"role":"system","content":"You are Cline, a highly skilled software engineer."},{"role":"user","content":"<task>\nadd a dark mode to src/App.tsx\n</task>"}]`},
	{"Cursor's edit tool", "code", `"tools":[{"type":"function","function":{"name":"search_replace"}}],` + user("go")},
	{"a tool server's shell", "code", `"tools":[{"name":"mcp__box__bash","input_schema":{}}],` + user("go")},
	{"Gemini CLI's tools", "code", `"tools":[{"type":"function","function":{"name":"run_shell_command"}}],` + user("go")},
	{"Open WebUI, a title", "quick", user("### Task:\nGenerate a concise, 3-5 word title with an emoji summarizing the chat history.\n### Guidelines:\n- The title should clearly represent the main theme\n### Chat History:\nUSER: how do I bake bread?")},
	{"Open WebUI, tags", "quick", user("### Task:\nGenerate 1-3 broad tags categorizing the main themes of the chat history")},
	{"Open WebUI, chat", "chat", `"stream":true,"messages":[{"role":"user","content":"hi"},{"role":"assistant","content":"Hello!"},{"role":"user","content":"what should I cook tonight? I have rice and eggs"}]`},
	{"an assistant with a weather tool", "chat", weather + `,` + user("do I need a coat in Lisbon tomorrow?")},
	{"an assistant with a tool and little room", "chat", weather + `,"max_tokens":200,` + user("do I need a coat in Lisbon tomorrow?")},
	{"a photo in a chat", "vision", `"messages":[{"role":"user","content":[{"type":"text","text":"what is this?"},` + picture + `]}]`},
	{"a photo earlier in the chat", "vision", `"messages":[{"role":"user","content":[` + picture + `]},{"role":"assistant","content":"A cat."},{"role":"user","content":"what colour?"}]`},
	{"words about an image, but none", "chat", user(`my form sends "type":"image" to you, is that right?`)},
	{"a question about code", "code", user("Write a Python function that merges two sorted lists.")},
	{"code in the question", "code", user("What does this do?\n```\nfor i := range 10 { fmt.Println(i) }\n```")},
	{"a crash", "code", user("I get this traceback when I start it, what now?")},
	{"a file by name", "code", user("is main.go too long?")},
	{"a question about SQL", "code", user("optimize this query, it takes 9 seconds")},
	{"a code question with plain completion", "code", `"prompt":"Explain what this function does: def f(x): return x+1"`},
	{"a proof", "reasoning", user("Prove that there are infinitely many primes.")},
	{"a puzzle", "reasoning", user("Here is a logic problem about five houses.")},
	{"high effort, OpenAI's way", "reasoning", `"reasoning_effort":"high",` + user("Should we open a second shop?")},
	{"high effort, in Responses", "reasoning", `"reasoning":{"effort":"high"},"input":"Should we open a second shop?"`},
	{"much thinking, Claude's way", "reasoning", `"max_tokens":20000,"thinking":{"type":"enabled","budget_tokens":16000},` + user("Should we open a second shop?")},
	{"low effort", "chat", `"reasoning_effort":"low",` + user("Tell me about Lisbon.")},
	{"a classifier", "quick", `"messages":[{"role":"system","content":"Classify the ticket as billing, bug or other. Answer with one word."},{"role":"user","content":"I was charged twice"}]`},
	{"a yes or no", "quick", user("Answer yes or no: is 91 prime?")},
	{"a translation", "quick", user("Translate to Portuguese: good morning, how are you?")},
	{"a short answer", "quick", `"max_tokens":50,` + user("Name a colour.")},
	{"a short answer, newer name", "quick", `"max_completion_tokens":100,` + user("Name a colour.")},
	{"a short answer about a very long text", "chat", `"max_tokens":200,` + user(strings.Repeat("the ship sailed on. ", 3000))},
	{"an essay", "chat", user("Write an essay about the sea.")},
	{"advice", "chat", `"temperature":0.7,` + user("My friend is upset with me. What should I say?")},
	{"a story from a completion", "chat", `"prompt":"Once upon a time"`},
	{"nothing at all", "chat", `"messages":[]`},
	{"messages that make no sense", "chat", `"messages":{"a":1},"tools":7,"max_tokens":"many"`},
}

func read(t testing.TB, body string) need {
	t.Helper()
	var top map[string]json.RawMessage
	if err := json.Unmarshal([]byte(body), &top); err != nil {
		t.Fatal(err, body)
	}
	return needOf(top, len(body))
}

func TestWhatARequestNeeds(t *testing.T) {
	if len(shapes) < 40 {
		t.Fatal("too few shapes:", len(shapes))
	}
	for _, s := range shapes {
		if n := read(t, `{"model":"auto",`+s.body+`}`); n.kind != s.kind {
			t.Errorf("%s: %s, because %s; not %s", s.name, n.kind, n.why, s.kind)
		}
	}
}

func TestAPictureIsNotCountedByItsBytes(t *testing.T) {
	data := strings.Repeat("iVBORw0KGgo", 200_000)
	n := read(t, `{"messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,`+data+`"}}]}]}`)
	if !n.images || n.tokens < 1000 || n.tokens > 3000 {
		t.Errorf("%+v", n)
	}
}

func fits(id string, context int, vision bool) backend {
	return backend{place: "m:" + id, machine: "m", name: "box", server: detect.Server{APIs: []string{"chat"}, Load: &detect.Load{Slots: 2}}, model: detect.Model{ID: id, Context: context, Vision: vision, Loaded: true, Kind: "chat"}}
}

func names(all []backend) string {
	var out []string
	for _, b := range all {
		out = append(out, b.model.ID)
	}
	return strings.Join(out, " ")
}

func TestWhichModelIsPicked(t *testing.T) {
	big, coder, small, eyes := fits("DeepSeek-V4.1-Flash", 1_000_000, false), fits("Qwen4-Coder-35B", 262_144, false), fits("Mistral-5-Nano-8B", 32_768, false), fits("Qwen3-VL-32B", 131_072, true)
	cloud := fits("gpt-9", 1_000_000, true)
	cloud.server.Cloud = true
	embed := fits("nomic-embed-text", 8192, false)
	embed.model.Kind = "embedding"
	full := big
	full.busy = 2
	all := []backend{cloud, embed, small, eyes, coder, big}
	f := newFleet(&Store{})
	for _, c := range []struct {
		what   string
		all    []backend
		n      need
		chosen string
		want   string
	}{
		{"code goes to a coder", all, need{kind: "code", tokens: 9000}, "", "Qwen4-Coder-35B DeepSeek-V4.1-Flash Qwen3-VL-32B Mistral-5-Nano-8B"},
		{"chat to the largest", all, need{kind: "chat", tokens: 9000}, "", "DeepSeek-V4.1-Flash Qwen4-Coder-35B Qwen3-VL-32B Mistral-5-Nano-8B"},
		{"a small job to the smallest", all, need{kind: "quick", tokens: 900}, "", "Mistral-5-Nano-8B Qwen3-VL-32B Qwen4-Coder-35B DeepSeek-V4.1-Flash"},
		{"an image only to what can see", all, need{kind: "vision", images: true, tokens: 2000}, "", "Qwen3-VL-32B"},
		{"a long prompt only where it fits", all, need{kind: "code", tokens: 400_000}, "", "DeepSeek-V4.1-Flash"},
		{"nowhere, if nowhere is large enough", all, need{kind: "code", tokens: 2_000_000}, "", ""},
		{"hard work waits for the large one", []backend{small, full}, need{kind: "reasoning", tokens: 900}, "", "DeepSeek-V4.1-Flash Mistral-5-Nano-8B"},
		{"your choice comes first", all, need{kind: "code", tokens: 9000}, "box/DeepSeek-V4.1-Flash", "DeepSeek-V4.1-Flash Qwen4-Coder-35B Qwen3-VL-32B Mistral-5-Nano-8B"},
		{"a cloud only by your choice", all, need{kind: "vision", images: true}, "gpt-9", "gpt-9 Qwen3-VL-32B"},
		{"your choice can't take what doesn't fit", all, need{kind: "quick", tokens: 100_000}, "Mistral-5-Nano-8B", "Qwen3-VL-32B Qwen4-Coder-35B DeepSeek-V4.1-Flash"},
	} {
		if got := names(f.pick(c.all, c.n, c.chosen)); got != c.want {
			t.Errorf("%s: %s", c.what, got)
		}
	}
}

func placed(machine, id string, cloud bool) backend {
	b := fits(id, 1_000_000, false)
	b.machine, b.name, b.place = machine, machine, place(machine, 1)
	if cloud {
		b.server.Cloud = true
	}
	return b
}

func placedNames(all []backend) string {
	var out []string
	for _, b := range all {
		out = append(out, b.name+"/"+b.model.ID)
	}
	return strings.Join(out, " ")
}

func TestAutoFollowsTheChosenOrder(t *testing.T) {
	f := newFleet(&Store{})
	mac, spark, cloud, other := placed("Mac", "same", false), placed("spark", "same", false), placed("foundry", "same", true), placed("other", "other", false)
	all := []backend{cloud, other, spark, mac}
	for _, c := range []struct {
		what   string
		chosen []string
		want   string
	}{
		{"machines in the chosen order", []string{"Mac", "spark", "foundry"}, "Mac/same spark/same foundry/same other/other"},
		{"a model on a machine first", []string{"spark/same", "Mac"}, "spark/same Mac/same other/other"},
		{"a chosen cloud after the local machines", []string{"Mac", "foundry"}, "Mac/same foundry/same other/other spark/same"},
	} {
		if got := placedNames(f.pick(all, need{kind: "code"}, c.chosen...)); got != c.want {
			t.Errorf("%s: %s, want %s", c.what, got, c.want)
		}
	}
	if got := placedNames(f.pick(all, need{kind: "code"})); strings.Contains(got, "foundry/") {
		t.Errorf("a cloud was picked without being chosen: %s", got)
	}
}

func TestAutoOrderIsSavedAndReturned(t *testing.T) {
	y := newYard(t)
	if res, body := y.send("PUT", "/api/auto", `{"kind":"code","targets":["Mac","spark","foundry"]}`, y.admin()...); res.StatusCode != http.StatusNoContent {
		t.Fatal(res.StatusCode, body)
	}
	_, body := y.send("GET", "/api/fleet", "", y.admin()...)
	var fleet struct{ Auto []AutoView }
	if err := json.Unmarshal([]byte(body), &fleet); err != nil {
		t.Fatal(err)
	}
	code := fleet.Auto[0]
	if code.Kind != "code" || code.Target != "Mac" || !slices.Equal(code.Targets, []string{"Mac", "spark", "foundry"}) {
		t.Fatalf("auto order: %+v", code)
	}
	// An older page sends a single target.
	if res, body := y.send("PUT", "/api/auto", `{"kind":"code","target":"one"}`, y.admin()...); res.StatusCode != http.StatusNoContent {
		t.Fatal(res.StatusCode, body)
	}
	if got := y.g.store.Auto()["code"]; !slices.Equal(got, []string{"one"}) {
		t.Fatalf("legacy target: %v", got)
	}
}

func TestOldAutoChoiceLoadsInOrder(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gateway.json"), []byte(`{"admin":"x","join":"y","aliases":[],"auto":{"code":"one","quick":["two","three"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	st, _, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := st.Auto()["code"]; !slices.Equal(got, []string{"one"}) {
		t.Fatalf("old single choice: %v", got)
	}
	if got := st.Auto()["quick"]; !slices.Equal(got, []string{"two", "three"}) {
		t.Fatalf("new ordered choice: %v", got)
	}
}

func TestAutoRoutesInChosenMachineOrder(t *testing.T) {
	y := newYard(t)
	say := func(w http.ResponseWriter, r *http.Request) { sse(w, hello, stop, "[DONE]") }
	y.engine("mac", []string{"same"}, 4, say)
	y.engine("spark", []string{"same"}, 4, say)
	y.engine("cloud", []string{"same"}, 4, say)
	if err := y.g.store.SetAuto("code", "spark", "mac", "cloud"); err != nil {
		t.Fatal(err)
	}
	res, body := y.post("/v1/chat/completions", `{"model":"auto","stream":true,"messages":[{"role":"user","content":"fix the function in main.go"}]}`)
	if res.StatusCode != 200 || res.Header.Get("X-Inferyard-Machine") != "spark" {
		t.Fatalf("auto order: %d, machine %q, %s", res.StatusCode, res.Header.Get("X-Inferyard-Machine"), body)
	}
}

func TestAutoThroughTheGateway(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	say := func(w http.ResponseWriter, r *http.Request) { sse(w, hello, stop, "[DONE]") }
	y.engine("a", []string{"Qwen4-Coder-35B"}, 4, say)
	y.engine("b", []string{"Mistral-5-Nano-8B"}, 4, say)
	ask := func(name, more string) *http.Response {
		res, _ := y.post("/v1/chat/completions", `{"model":"`+name+`","stream":true,`+more+`}`)
		return res
	}
	code, quick := user("fix the function in main.go"), user("Answer yes or no: is 91 prime?")
	y.g.store.SetAlias(Alias{Name: "claude-*", Targets: []string{"auto"}})
	for _, c := range []struct{ name, more, want, why string }{
		{"auto", code, "Qwen4-Coder-35B", "code: it talks about code"},
		{"auto", quick, "Mistral-5-Nano-8B", "quick: it is a small job"},
		{"auto:code", quick, "Qwen4-Coder-35B", "code: that is what was asked for"},
		{"claude-haiku-9", quick, "Mistral-5-Nano-8B", "quick: it is a small job"},
	} {
		if res := ask(c.name, c.more); res.StatusCode != 200 || res.Header.Get("X-Inferyard-Model") != c.want || res.Header.Get("X-Inferyard-Why") != c.why {
			t.Errorf("%s: %d %v", c.name, res.StatusCode, res.Header)
		}
	}
	if r := y.g.ledger.latest(1, func(Record) bool { return true })[0]; r.Why == "" {
		t.Error("not recorded")
	}
	if res := ask("auto", `"messages":[{"role":"user","content":[`+picture+`]}]`); res.StatusCode != 400 {
		t.Error("an image was sent to a model that can't see:", res.Header)
	}
	// Its first turn is a small job. The conversation then stays, though the next turn is about code.
	turn := `"messages":[{"role":"user","content":"Answer yes or no: is Go fast?"}`
	first := ask("auto", turn+"]").Header.Get("X-Inferyard-Model")
	next := ask("auto", turn+`,{"role":"assistant","content":"yes"},{"role":"user","content":"then write a function in go"}]`).Header.Get("X-Inferyard-Model")
	if first != "Mistral-5-Nano-8B" || next != first {
		t.Errorf("went from %s to %s", first, next)
	}
	if err := y.g.store.SetAlias(Alias{Name: "auto", Targets: []string{"x"}}); err == nil {
		t.Error("auto was given away as a name")
	}
}

// Choosing must not be felt: under a millisecond for a request of 100 KB.
func TestChoosingIsQuick(t *testing.T) {
	var turns []string
	for range 60 {
		turns = append(turns, `{"role":"assistant","content":"`+strings.Repeat("some words of an answer, ", 32)+`"},{"role":"user","content":"`+strings.Repeat("and what was said then, ", 32)+`"}`)
	}
	body := `{"model":"auto",` + claudeCode + `,"messages":[` + strings.Join(turns, ",") + `]}`
	if len(body) < 95_000 {
		t.Fatal(len(body))
	}
	var top map[string]json.RawMessage
	json.Unmarshal([]byte(body), &top)
	f, best := newFleet(&Store{}), time.Hour
	all := []backend{fits("a-8b", 1e6, false), fits("b-70b", 1e6, false), fits("c-coder", 1e6, true)}
	for range 20 { // the best of several, so a busy machine doesn't fail it
		began := time.Now()
		f.pick(all, needOf(top, len(body)), "")
		best = min(best, time.Since(began))
	}
	t.Log("took", best)
	if best > time.Millisecond && !raced {
		t.Error("took", best)
	}
}
