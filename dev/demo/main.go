// Demo runs a gateway with pretend machines and pretend traffic, to work on its pages and to take pictures of them.
// Nothing in it is a measurement. Run it with: go run ./dev/demo [address] [trouble] [market]
// With trouble, one machine starts to fail after a few seconds. With market, studio gets seeded Marketplace fixtures.
package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"log/slog"
	"math"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/hfeixas/inferyard/internal/agent"
	"github.com/hfeixas/inferyard/internal/detect"
	"github.com/hfeixas/inferyard/internal/gateway"
	"github.com/hfeixas/inferyard/internal/market"
)

type pretend struct {
	machine, os, engine, version, model string
	context, slots, write               int
	apis                                []string
}

var trouble atomic.Bool

// late starts a few seconds after the rest, as a model does that someone has just begun to try.
const late = "Gemma-5-27B-it-Q6_K"

// spent is what the pretend past of this month cost, for a limit that is nearly reached.
var spent float64

func seedDemoMarket(gatewayDir, dataDir string) string {
	var compatible []market.Engine
	for _, e := range market.Engines {
		if e.OS == runtime.GOOS && e.Arch == runtime.GOARCH && e.Image == "" {
			compatible = append(compatible, e)
		}
	}
	if len(compatible) == 0 {
		return ""
	}
	// Seed one sparse cached build archive on the gateway.
	cacheDir := filepath.Join(gatewayDir, "engines")
	if os.MkdirAll(cacheDir, 0o700) == nil {
		if f, err := os.Create(filepath.Join(cacheDir, compatible[0].SHA256)); err == nil {
			_ = f.Truncate(compatible[0].Size)
			_ = f.Close()
		}
	}
	deviceDir := filepath.Join(dataDir, "market-studio")
	if os.MkdirAll(deviceDir, 0o700) != nil {
		return ""
	}
	for i := range min(2, len(compatible)) {
		_ = os.MkdirAll(filepath.Join(deviceDir, compatible[i].ID), 0o700)
	}
	weights := []market.File{
		{Repo: "Qwen/Qwen3-30B-A3B-GGUF", Name: "Qwen3-30B-A3B-Q4_K_M.gguf", Revision: strings.Repeat("a", 40), SHA256: strings.Repeat("1", 64), Size: 18_420_000_000},
		{Repo: "bartowski/Mistral-Small-24B-Instruct-GGUF", Name: "Mistral-Small-24B-Instruct-Q5_K_M.gguf", Revision: strings.Repeat("b", 40), SHA256: strings.Repeat("2", 64), Size: 16_850_000_000},
	}
	for _, w := range weights {
		wDir := filepath.Join(deviceDir, w.SHA256)
		if os.MkdirAll(wDir, 0o700) == nil {
			raw, _ := json.Marshal(w)
			_ = os.WriteFile(filepath.Join(wDir, "source.json"), raw, 0o600)
		}
	}
	saved, _ := json.Marshal(market.Run{Engine: compatible[0].ID, Model: weights[0].SHA256, Name: "Qwen3-30B-A3B-Q4_K_M-11111111", Port: 8421, Context: 32768})
	_ = os.WriteFile(filepath.Join(deviceDir, "last-run.json"), saved, 0o600)
	return deviceDir
}

func main() {
	at := "127.0.0.1:4142"
	withMarket := false
	for _, arg := range os.Args[1:] {
		switch arg {
		case "trouble":
			time.AfterFunc(8*time.Second, func() { trouble.Store(true) })
		case "market":
			withMarket = true
		default:
			at = arg
		}
	}
	data, err := os.MkdirTemp("", "inferyard-demo")
	if err != nil {
		log.Fatal(err)
	}
	defer os.RemoveAll(data)
	dir := filepath.Join(data, "gateway")
	if err := os.Mkdir(dir, 0o700); err != nil {
		log.Fatal(err)
	}
	quiet := slog.New(slog.DiscardHandler)
	g, fresh, err := gateway.New(dir, "demo", quiet)
	if err != nil {
		log.Fatal(err)
	}
	tools := past(dir, g, fresh.Admin)
	var studioMarket string
	if withMarket {
		studioMarket = seedDemoMarket(dir, data)
	}
	if g, _, err = gateway.New(dir, "demo", quiet); err != nil { // again, now that it has a past
		log.Fatal(err)
	}
	l, err := net.Listen("tcp", at)
	if err != nil {
		log.Fatal(err)
	}
	gateway.SaveAddress(dir, at) // for "inferyard open"
	go g.Serve(context.Background(), l, nil)
	home := "http://" + at
	fmt.Printf("%s\nadmin key %s\nor open it signed in: INFERYARD_DATA=%s inferyard open\n", home, fresh.Admin, data)

	fleet := map[string][]pretend{
		"studio":   {{"studio", "darwin", "mlx-lm", "0.31.2", "Qwen4-35B-A3B-4bit", 262144, 4, 160, []string{"chat"}}, {"studio", "darwin", "ollama", "0.40.9", "nomic-embed-text:latest", 8192, 0, 0, []string{"chat"}}},
		"spark-01": {{"spark-01", "linux", "vllm", "0.21.0", "DeepSeek-V4.1-Flash", 1048576, 2, 70, []string{"chat", "messages", "responses"}}},
		"tower":    {{"tower", "linux", "llama.cpp", "b7340", "Mistral-5-Nano-Q4_K_M", 131072, 8, 40, []string{"chat"}}, {"tower", "linux", "llama.cpp", "b7340", late, 262144, 4, 55, []string{"chat"}}},
	}
	u, _ := url.Parse(home)
	began := time.Now()
	for name, servers := range fleet {
		var found []detect.Server
		var busy []*atomic.Int32
		for _, p := range servers {
			n := new(atomic.Int32)
			srv := httptest.NewServer(engine(p, n))
			su, _ := url.Parse(srv.URL)
			port, _ := strconv.Atoi(su.Port())
			s := detect.Server{Port: port, Engine: p.engine, Version: p.version, State: detect.Ready, Base: srv.URL, APIs: p.apis, Models: []detect.Model{{ID: p.model, Context: p.context, Loaded: true, Kind: detect.KindOf(p.model)}}}
			if p.engine == "ollama" {
				for _, id := range []string{"gemma4:12b", "mistral-small:24b", "phi5:14b", "qwen3-coder:30b", "whisper-large-v3:latest", "bge-reranker-v2-m3:latest"} {
					s.Models = append(s.Models, detect.Model{ID: id, Context: 131072, Kind: detect.KindOf(id)})
				}
			}
			if p.slots > 0 {
				s.Load = &detect.Load{Slots: p.slots}
			}
			found, busy = append(found, s), append(busy, n)
		}
		if name == "studio" {
			found = append(found, detect.Server{Port: 8899, Engine: "azure", State: detect.Ready, Cloud: true, APIs: []string{"chat"}, Base: httptest.NewServer(http.HandlerFunc(cloud)).URL, Models: catalogue()},
				detect.Server{Port: 8301, Engine: "openai-compatible", State: detect.Failing, Why: "It lists old-model but answered a test request with 502: connection refused", APIs: []string{"chat"}, Models: []detect.Model{{ID: "old-model", Loaded: true, Kind: "chat"}}})
		}
		busyByPort := map[int]*atomic.Int32{}
		for i, n := range busy {
			busyByPort[found[i].Port] = n
		}
		marketDir := ""
		if name == "studio" {
			marketDir = studioMarket
		}
		go agent.New(agent.Options{Gateway: u, Token: fresh.Join, ID: name, Name: name, Version: "demo", MarketDir: marketDir, Log: quiet, Describe: func(r *agent.Report) {
			osName, archName := servers[0].os, "arm64"
			if marketDir != "" {
				osName, archName = runtime.GOOS, runtime.GOARCH
			}
			r.OS, r.Arch, r.MemoryGB = osName, archName, map[string]int{"studio": 512, "spark-01": 121, "tower": 192}[name]
		}, Find: func(context.Context, detect.Options) ([]detect.Server, error) {
			now := slices.DeleteFunc(slices.Clone(found), func(s detect.Server) bool { return s.Models[0].ID == late && time.Since(began) < 6*time.Second })
			for i := range now {
				detect.Refresh(context.Background(), &now[i])
				if n := busyByPort[now[i].Port]; n != nil && now[i].Load != nil {
					load := *now[i].Load
					load.Running = int(n.Load())
					now[i].Load = &load
				}
			}
			return now, nil
		}}).Run(context.Background())
	}
	time.Sleep(2 * time.Second)
	admin := func(method, path string, body any) []byte {
		data, _ := json.Marshal(body)
		req, _ := http.NewRequest(method, home+path, bytes.NewReader(data))
		req.Header.Set("Authorization", "Bearer "+fresh.Admin)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			log.Fatal(err)
		}
		defer res.Body.Close()
		out, _ := io.ReadAll(res.Body)
		return out
	}
	for _, a := range []gateway.Alias{
		{Name: "coding", Targets: []string{"DeepSeek-V4.1-Flash", "Qwen4-35B-A3B-4bit"}, Spill: true}, {Name: "fast", Targets: []string{"Qwen4-35B-A3B-4bit"}},
		{Name: "review", Targets: []string{"Mistral-5-Nano-Q4_K_M", "Qwen4-35B-A3B-4bit"}}, {Name: "claude-*", Targets: []string{"DeepSeek-V4.1-Flash"}}, {Name: "vision", Targets: []string{"Muse-Glimmer-1.5-30B"}},
	} {
		admin("PUT", "/api/aliases", a)
	}
	admin("POST", "/api/share", map[string]any{"place": "studio:8899", "on": true})
	admin("PUT", "/api/trial?name="+url.QueryEscape("claude-*"), gateway.Trial{Model: "Qwen4-35B-A3B-4bit", Share: 25, Since: tried})
	for _, rule := range []map[string]any{
		{"id": "all", "tokens": 60_000_000, "atOnce": 16, "month": max(5, math.Ceil(spent*1.15))}, {"id": "each", "perMinute": 60, "cloud": 5_000_000},
		{"id": "machine spark-01", "tokens": 25_000_000}, {"id": "model mistral-5-nano-q4_k_m", "name": "Mistral-5-Nano-Q4_K_M", "atOnce": 3},
		{"id": "model grok-4.7", "name": "grok-4.7", "month": math.Ceil(spent * 1.6)},
	} {
		admin("PUT", "/api/limits", rule)
	}
	admin("PUT", "/api/prices", map[string]any{"prices": map[string]any{"grok-4.7": grok, "gpt-6.1-sol": map[string]any{"read": 1.25, "cached": 0.125, "written": 10}}})
	ask := func(name string, i int) {
		body := fmt.Sprintf(`{"model":%q,"stream":true,"messages":[{"role":"user","content":"%s, %d"}]}`, name, []string{"Fix the function in main.go", "Answer yes or no", "Prove it", "Tell me about the sea"}[i/6%4], i)
		req, _ := http.NewRequest("POST", home+"/v1/chat/completions", strings.NewReader(body))
		key := tools[0]
		if i%5 == 1 {
			key = tools[1]
		} else if name == "fast" && i%4 == 0 {
			key = tools[2]
		} else if i%7 == 3 || name == "grok-4.7" {
			key = tools[3]
		}
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("X-Claude-Code-Session-Id", strconv.Itoa(i/60))
		req.Header.Set("X-Inferyard-Run", "directive-"+strconv.Itoa(41+i%3))
		req.Header.Set("X-Inferyard-Task", "card-"+strconv.Itoa(100+i%7))
		if res, err := http.DefaultClient.Do(req); err == nil {
			io.Copy(io.Discard, res.Body)
			res.Body.Close()
		}
	}
	for i := 0; ; i++ {
		name := []string{"coding", "coding", "fast", "review", "claude-opus", "auto"}[i%6]
		if trouble.Load() && i%2 == 0 {
			name = "review"
		}
		if i%16 == 15 {
			name = "grok-4.7"
		}
		go ask(name, i)
		time.Sleep(time.Duration(900+rand.IntN(1200)) * time.Millisecond)
	}
}

// past makes the demo's keys, and a month in which they were used: more by day than by night, less at the weekend.
func past(dir string, g *gateway.Gateway, admin string) []string {
	var tools, ids []string
	names := []string{"Claude Code", "Codex", "Night script", "opencode"}
	for _, k := range []map[string]any{{}, {"tokens": 5_000_000, "atOnce": 4, "cloud": 0}, {"models": []string{"fast", "auto"}, "tokens": 400_000, "until": time.Now().AddDate(0, 1, 0)}, {"tokens": 2_000_000, "money": 8}} {
		k["name"] = names[len(tools)]
		body, _ := json.Marshal(k)
		req, res := httptest.NewRequest("POST", "/api/keys", bytes.NewReader(body)), httptest.NewRecorder()
		req.Header.Set("Authorization", "Bearer "+admin)
		g.Handler().ServeHTTP(res, req)
		var made struct {
			Secret string
			Key    struct{ ID string }
		}
		if err := json.Unmarshal(res.Body.Bytes(), &made); err != nil {
			log.Fatal(err)
		}
		tools, ids = append(tools, made.Secret), append(ids, made.Key.ID)
	}
	f, err := os.Create(filepath.Join(dir, "requests.jsonl"))
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()
	runs := []struct {
		asked, model, machine string
		write                 int
	}{{"coding", "DeepSeek-V4.1-Flash", "spark-01", 70}, {"coding", "DeepSeek-V4.1-Flash", "spark-01", 70}, {"fast", "Qwen4-35B-A3B-4bit", "studio", 160}, {"review", "Mistral-5-Nano-Q4_K_M", "tower", 40}, {"grok-4.7", "grok-4.7", "studio", 90}, {"claude-opus", "DeepSeek-V4.1-Flash", "spark-01", 70}}
	type going struct{ n, left, in int } // each tool's conversation now
	talks := make([]going, len(names))
	for at := time.Now().AddDate(0, 0, -30); at.Before(time.Now().Add(-time.Minute)); {
		share := 0.12 + 0.88*math.Exp(-math.Pow(float64(at.Hour())+float64(at.Minute())/60-15, 2)/18)
		if d := at.Weekday(); d == time.Saturday || d == time.Sunday {
			share *= 0.3
		}
		m, who, in, out := runs[rand.IntN(len(runs))], []int{0, 0, 0, 1, 1, 3}[rand.IntN(6)], 0, 60+rand.IntN(900)
		if m.asked == "fast" && rand.IntN(2) == 0 {
			who = 2
		}
		if m.asked == "grok-4.7" {
			who = 3
		}
		t := &talks[who]
		if t.left == 0 {
			*t = going{t.n + 1, 1 + rand.IntN(30), 0}
		}
		t.left--
		cached := t.in // of what was said before, all but the newest part is still there
		if t.in += 900 + rand.IntN(6000); cached == 0 {
			t.in += 11000
		}
		in = t.in
		first := 300 + (in-cached)/12 + rand.IntN(500)
		r := gateway.Record{At: at.UTC(), Client: names[who], Key: ids[who], Asked: m.asked, Model: m.model, Machine: m.machine, Place: m.machine + ":0", Talk: fmt.Sprintf("s%d.%d", who, t.n), In: in, Cached: cached, Out: out, FirstMs: first, Ms: first + out*1000/m.write, Status: 200}
		if cached > 5000 && t.left%17 == 5 { // now and then a cache is lost
			lost := []gateway.Again{{Why: "changed", What: "instructions"}, {Why: "gone", What: m.model + " on " + m.machine, After: 1500}, {Why: "changed", What: "message 4 of 31"}, {Why: "moved", What: "Qwen4-35B-A3B-4bit on studio"}}[t.n%4]
			lost.Tokens = cached
			r.Cached, r.Again, r.FirstMs, r.Ms = 0, &lost, r.FirstMs+cached/12, r.Ms+cached/12
		}
		if rand.IntN(90) == 0 {
			r.Status, r.Error, r.Out, r.Again = 502, "The server said nothing for 60 seconds.", 0, nil
		}
		if m.asked == "grok-4.7" {
			r.Cloud, r.Priced = r.In+r.Out, true
			if at.Month() == time.Now().Month() {
				spent += (float64(in-cached)*grok["read"] + float64(cached)*grok["cached"] + float64(r.Out)*grok["written"]) / 1e6
			}
			r.Cost = gateway.Money(float64(in-cached)*grok["read"]*1000 + float64(cached)*grok["cached"]*1000 + float64(r.Out)*grok["written"]*1000)
		}
		if m.asked == "claude-opus" && at.After(tried) && t.n%4 == 0 {
			r.Model, r.Machine, r.Place, r.Ms, r.Trial = "Qwen4-35B-A3B-4bit", "studio", "studio:0", first+out*1000/160, "new"
		}
		line, _ := json.Marshal(r)
		f.Write(append(line, '\n'))
		at = at.Add(time.Duration(rand.ExpFloat64() * 4 / share * float64(time.Minute)))
	}
	return tools
}

// tried is when the demo's trial began.
var tried = time.Now().AddDate(0, 0, -12)

// grok is a made up price, like all in the demo.
var grok = map[string]float64{"read": 2, "cached": 0.5, "written": 6}

// inCloud are the models that are set up at the pretend cloud. It lists each of them with a dozen dates too, which aren't.
var inCloud = strings.Fields("gpt-6.3-astra gpt-6.1-sol gpt-6-luna gpt-5.3-codex gpt-5.4-mini gpt-oss-120b grok-4.7 grok-4.6 DeepSeek-V4.1-Flash-1017 DeepSeek-V4-Pro Kimi-K3.1-Pro Kimi-K2.7-Code Mistral-Large-3 Llama-3.3-70B-Instruct Phi-4 text-embedding-3-large gpt-image-2 gpt-4o-mini-tts")

func catalogue() (all []detect.Model) {
	for i, id := range inCloud { // the latest is the first here, and two will be stopped
		m := detect.Model{ID: id, Loaded: true, Kind: detect.KindOf(id), Made: time.Now().AddDate(0, -i, 0).Unix(), Ends: time.Now().AddDate(2, -i, 0).Unix()}
		if in, ok := map[string]int{"DeepSeek-V4-Pro": 24, "grok-4.6": 75}[id]; ok {
			m.Ends = time.Now().AddDate(0, 0, in).Unix()
		}
		all = append(all, m)
		for i := range 11 {
			all = append(all, detect.Model{ID: fmt.Sprintf("%s-2026-%02d-15", id, i+1), Loaded: true, Kind: detect.KindOf(id)})
		}
	}
	return all
}

func cloud(w http.ResponseWriter, r *http.Request) {
	var ask struct {
		Model    string
		Messages []any
		Input    json.RawMessage
		Stream   bool
	}
	json.NewDecoder(r.Body).Decode(&ask)
	time.Sleep(30 * time.Millisecond)
	secret, chat := strings.Contains(ask.Model, "codex"), r.URL.Path == "/v1/chat/completions"
	switch {
	case r.Method != "POST" || !slices.Contains(inCloud, ask.Model):
		w.WriteHeader(404)
		fmt.Fprint(w, `{"error":{"code":"DeploymentNotFound","message":"The API deployment for this resource does not exist."}}`)
	case secret && chat: // these answer in the Responses API alone
		w.WriteHeader(400)
		fmt.Fprint(w, `{"error":{"code":null,"message":"The requested operation is unsupported."}}`)
	case secret && len(ask.Input) == 0:
		w.WriteHeader(400)
		fmt.Fprint(w, `{"error":{"code":"missing_required_parameter","message":"Missing required parameter: 'input'."}}`)
	case secret:
		whole := `{"id":"resp_1","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Hello from a pretend cloud."}]}],"usage":{"input_tokens":9,"output_tokens":7}}`
		if ask.Stream {
			w.Header().Set("Content-Type", "text/event-stream")
			whole = "data: {\"type\":\"response.output_text.delta\",\"output_index\":0,\"delta\":\"Hello from a pretend cloud.\"}\n\ndata: {\"type\":\"response.completed\",\"response\":" + whole + "}\n\n"
		}
		fmt.Fprint(w, whole)
	case len(ask.Messages) == 0:
		w.WriteHeader(400)
		fmt.Fprint(w, `{"error":{"code":"empty_array","message":"Invalid 'messages': empty array."}}`)
	case ask.Stream:
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"Hello from a pretend cloud.\"},\"finish_reason\":\"stop\"}]}\n\ndata: {\"choices\":[],\"usage\":{\"prompt_tokens\":9,\"completion_tokens\":7}}\n\ndata: [DONE]\n\n")
	default:
		fmt.Fprint(w, `{"choices":[{"index":0,"message":{"role":"assistant","content":"Hello from a pretend cloud."},"finish_reason":"stop"}],"usage":{"prompt_tokens":9,"completion_tokens":7}}`)
	}
}

// What the pretend models say to someone who asks them something: always the same.
var (
	thoughts = map[string]string{"Mistral-5-Nano-Q4_K_M": "The user wants a string reversed. Going byte by byte would break anything that isn't ASCII, so runes at the least. "}
	answers  = map[string]string{
		"DeepSeek-V4.1-Flash": "An emoji can be several runes, so split the string where a reader sees one character end and the next begin:\n\n```go\nfunc Reverse(s string) string {\n\tvar out []string\n\tg := uniseg.NewGraphemes(s)\n\tfor g.Next() {\n\t\tout = append(out, g.Str())\n\t}\n\tslices.Reverse(out)\n\treturn strings.Join(out, \"\")\n}\n```\n\n`uniseg` is a small package for this. With runes alone, a family or a flag would fall apart.\n\n**This is a pretend model**, so it says the same whatever you ask.",
		"Qwen4-35B-A3B-4bit":  "Turn it into runes and swap them from both ends:\n\n```go\nfunc Reverse(s string) string {\n\tr := []rune(s)\n\tslices.Reverse(r)\n\treturn string(r)\n}\n```\n\nThis keeps single emoji whole, but not those made of several runes, such as flags.\n\n**This is a pretend model**, so it says the same whatever you ask.",
	}
)

func engine(p pretend, busy *atomic.Int32) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" { // the agent asking how busy it is, which the demo says itself
			w.WriteHeader(404)
			return
		}
		body, _ := io.ReadAll(r.Body)
		if string(body) == "{}" {
			ok := map[string]string{"/v1/chat/completions": "chat", "/v1/messages": "messages", "/v1/responses": "responses"}[r.URL.Path]
			for _, a := range p.apis {
				if a == ok {
					w.WriteHeader(400)
					return
				}
			}
			w.WriteHeader(404)
			return
		}
		if trouble.Load() && p.machine == "tower" {
			w.WriteHeader(500)
			return
		}
		if strings.Contains(string(body), `"max_tokens":1,`) {
			fmt.Fprint(w, `{"choices":[]}`)
			return
		}
		busy.Add(1)
		defer busy.Add(-1)
		w.Header().Set("Content-Type", "text/event-stream")
		say := func(v string) { fmt.Fprintf(w, "data: %s\n\n", v); w.(http.Flusher).Flush() }
		in := 9000 + rand.IntN(120000)
		cached := in * (60 + rand.IntN(38)) / 100
		time.Sleep(time.Duration(300+rand.IntN(1500)) * time.Millisecond)
		n := 60 + rand.IntN(240)
		piece := func(kind, text string) {
			words, _ := json.Marshal(text)
			say(fmt.Sprintf(`{"choices":[{"index":0,"delta":{%q:%s}}]}`, kind, words))
			time.Sleep(time.Second / time.Duration(p.write+rand.IntN(p.write/5+1)))
		}
		if strings.Contains(string(body), `"max_tokens":`) { // someone who asks something themselves, on the Try page say
			in, cached, n = len(body)/4, 0, 0
			for _, part := range [][2]string{{"reasoning_content", thoughts[p.model]}, {"content", cmp.Or(answers[p.model], "This is a pretend model, so it says the same whatever you ask. On your own machines the answer comes from the model itself, and the figures above say how soon it began and how fast it wrote.")}} {
				for _, w := range strings.SplitAfter(part[1], " ") {
					if w != "" {
						piece(part[0], w)
						n++
					}
				}
			}
		} else {
			for range n {
				piece("content", "word ")
			}
		}
		say(`{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`)
		say(fmt.Sprintf(`{"choices":[],"usage":{"prompt_tokens":%d,"completion_tokens":%d,"prompt_tokens_details":{"cached_tokens":%d}}}`, in, n, cached))
		say("[DONE]")
	})
}
