// Load measures what the gateway adds: many streams at once from a pretend engine, asked directly and through a gateway
// and an agent, each a process of its own as in real use. It fails if any stream does.
// Run it with: go run ./dev/load [streams]
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hfeixas/inferyard/internal/agent"
	"github.com/hfeixas/inferyard/internal/detect"
	"github.com/hfeixas/inferyard/internal/gateway"
)

const tokens, every = 160, 50 * time.Millisecond // 20 tokens a second each, for eight seconds

func main() {
	if len(os.Args) > 2 {
		play(os.Args[1], os.Args[2:])
		return
	}
	streams := 300
	if len(os.Args) > 1 {
		streams, _ = strconv.Atoi(os.Args[1])
	}
	dir, err := os.MkdirTemp("", "inferyard-load")
	if err != nil {
		log.Fatal(err)
	}
	var others []*exec.Cmd
	broken := false
	defer func() {
		for _, c := range others {
			c.Process.Kill()
			c.Wait()
		}
		os.RemoveAll(dir)
		if broken {
			os.Exit(1)
		}
	}()
	// start runs a part of this program beside this one, and returns the line it says once it is ready.
	start := func(part ...string) string {
		self, _ := os.Executable()
		c := exec.Command(self, part...)
		out, _ := c.StdoutPipe()
		c.Stderr = os.Stderr
		if err := c.Start(); err != nil {
			log.Fatal(err)
		}
		others = append(others, c)
		line, _ := bufio.NewReader(out).ReadString('\n')
		return strings.TrimSpace(line)
	}
	engine := start("engine", "-")
	home, keys, _ := strings.Cut(start("gateway", dir), " ")
	admin, join, _ := strings.Cut(keys, " ")
	start("agent", engine, home, join)
	req, _ := http.NewRequest("POST", home+"/api/keys", strings.NewReader(`{"name":"load"}`))
	req.Header.Set("Authorization", "Bearer "+admin)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		log.Fatal(err)
	}
	var made struct{ Secret string }
	json.NewDecoder(res.Body).Decode(&made)
	time.Sleep(2 * time.Second)

	client := &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: streams}}
	run := func(name, base string) {
		var mu sync.Mutex
		var first, late []float64
		failed := map[string]int{}
		var wg sync.WaitGroup
		began := time.Now()
		for i := range streams {
			wg.Go(func() {
				req, _ := http.NewRequest("POST", base+"/v1/chat/completions", strings.NewReader(fmt.Sprintf(`{"model":"m","stream":true,"messages":[{"role":"user","content":"%d"}]}`, i)))
				req.Header.Set("Authorization", "Bearer "+made.Secret)
				time.Sleep(time.Duration(i) * time.Second / time.Duration(streams)) // a second for all to arrive: macOS queues only 128 new connections
				at, n, done, why := time.Now(), 0, false, "cut short"
				var f float64
				var l []float64
				if res, err := client.Do(req); err != nil {
					why = err.Error()[strings.LastIndex(err.Error(), ": ")+1:]
				} else {
					if res.StatusCode != 200 {
						why = res.Status
					}
					lines := bufio.NewScanner(res.Body)
					for lines.Scan() {
						_, rest, is := strings.Cut(lines.Text(), `"content":"`)
						if sent, err := strconv.ParseInt(strings.TrimSuffix(rest, `"}}]}`), 10, 64); is && err == nil {
							l = append(l, float64(time.Now().UnixMicro()-sent)/1000)
							if n++; n == 1 {
								f = float64(time.Since(at).Microseconds()) / 1000
							}
						}
						done = done || lines.Text() == "data: [DONE]"
						if !is && !done && strings.Contains(lines.Text(), "error") {
							why = lines.Text()
						}
					}
					if err := lines.Err(); err != nil {
						why = "cut short: " + err.Error()
					}
					res.Body.Close()
				}
				mu.Lock()
				defer mu.Unlock()
				if n != tokens || !done {
					failed[why]++
					return
				}
				first, late = append(first, f), append(late, l...)
			})
		}
		wg.Wait()
		broken = broken || len(failed) > 0
		fmt.Printf("%-20s %d streams, failed %v, %.1fs | first piece: middle %.1f ms, 99%% under %.1f ms | each piece on the way: middle %.2f ms, 99%% under %.2f ms\n",
			name, streams, failed, time.Since(began).Seconds(), at(first, .5), at(first, .99), at(late, .5), at(late, .99))
	}
	run("straight", engine)
	run("through the gateway", home)
	for i, name := range []string{"engine", "gateway", "agent"} {
		out, _ := exec.Command("ps", "-o", "rss=,time=", "-p", strconv.Itoa(others[i].Process.Pid)).Output()
		if f := strings.Fields(string(out)); len(f) == 2 {
			kb, _ := strconv.Atoi(f[0])
			fmt.Printf("%s: %d MB, %s of processor time\n", name, kb>>10, f[1])
		}
	}
}

// play is one of the other parts: the pretend engine, the gateway or the agent.
func play(part string, args []string) {
	runtime.GOMAXPROCS(min(runtime.NumCPU(), 4)) // as main does
	quiet := slog.New(slog.DiscardHandler)
	listen := func() (net.Listener, string) {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			log.Fatal(err)
		}
		return l, "http://" + l.Addr().String()
	}
	switch part {
	case "engine":
		l, at := listen()
		fmt.Println(at)
		http.Serve(l, http.HandlerFunc(answer))
	case "gateway":
		g, fresh, err := gateway.New(args[0], "load", quiet)
		if err != nil {
			log.Fatal(err)
		}
		l, at := listen()
		fmt.Println(at, fresh.Admin, fresh.Join)
		g.Serve(context.Background(), l, nil)
	case "agent":
		e, _ := url.Parse(args[0])
		u, _ := url.Parse(args[1])
		port, _ := strconv.Atoi(e.Port())
		fmt.Println("ready")
		agent.New(agent.Options{Gateway: u, Token: args[2], ID: "box", Name: "box", Log: quiet, Find: func(context.Context, detect.Options) ([]detect.Server, error) {
			return []detect.Server{{Port: port, Engine: "vllm", State: detect.Ready, Base: args[0], Models: []detect.Model{{ID: "m", Loaded: true, Kind: "chat"}}}}, nil
		}}).Run(context.Background())
	}
}

// answer writes as an engine does.
func answer(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	if string(body) == "{}" {
		w.WriteHeader(map[bool]int{true: 400, false: 404}[r.URL.Path == "/v1/chat/completions"])
		return
	}
	if strings.Contains(string(body), `"max_tokens":1,`) {
		io.WriteString(w, `{"choices":[]}`)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	next := time.Now()
	for range tokens {
		// Each piece says when it was sent, so its age on arrival is the time it spent on the way.
		fmt.Fprintf(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"%d\"}}]}\n\n", time.Now().UnixMicro())
		w.(http.Flusher).Flush()
		next = next.Add(every)
		time.Sleep(time.Until(next))
	}
	io.WriteString(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":9,\"completion_tokens\":200}}\n\ndata: [DONE]\n\n")
}

func at(v []float64, share float64) float64 {
	if len(v) == 0 {
		return 0
	}
	sort.Float64s(v)
	return v[min(len(v)-1, int(share*float64(len(v))))]
}
