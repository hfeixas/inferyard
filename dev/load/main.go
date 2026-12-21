// Load measures what the gateway adds: many streams at once from a pretend engine, asked directly and through a gateway
// and an agent. Run it with: go run ./dev/load [streams]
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

const tokens, every = 200, 20 * time.Millisecond // 50 tokens a second each

func main() {
	streams := 300
	if len(os.Args) > 1 {
		streams, _ = strconv.Atoi(os.Args[1])
	}
	serve := func(h http.Handler) string {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			log.Fatal(err)
		}
		go http.Serve(l, h)
		return "http://" + l.Addr().String()
	}
	engine := serve(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
	}))

	dir, _ := os.MkdirTemp("", "inferyard-load")
	defer os.RemoveAll(dir)
	quiet := slog.New(slog.DiscardHandler)
	g, fresh, err := gateway.New(dir, "load", quiet)
	if err != nil {
		log.Fatal(err)
	}
	home := serve(g.Handler())
	u, _ := url.Parse(home)
	e, _ := url.Parse(engine)
	port, _ := strconv.Atoi(e.Port())
	go agent.New(agent.Options{Gateway: u, Token: fresh.Join, ID: "box", Name: "box", Log: quiet, Find: func(context.Context, detect.Options) ([]detect.Server, error) {
		return []detect.Server{{Port: port, Engine: "vllm", State: detect.Ready, Base: engine, Models: []detect.Model{{ID: "m", Loaded: true, Kind: "chat"}}}}, nil
	}}).Run(context.Background())
	req, _ := http.NewRequest("POST", home+"/api/keys", strings.NewReader(`{"name":"load"}`))
	req.Header.Set("Authorization", "Bearer "+fresh.Admin)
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
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		fmt.Printf("%-20s %d streams, failed %v, %.1fs | first piece: middle %.1f ms, 99%% under %.1f ms | each piece on the way: middle %.2f ms, 99%% under %.2f ms | %d MB in use\n",
			name, streams, failed, time.Since(began).Seconds(), at(first, .5), at(first, .99), at(late, .5), at(late, .99), m.Sys>>20)
	}
	run("straight", engine)
	run("through the gateway", home)
}

func at(v []float64, share float64) float64 {
	if len(v) == 0 {
		return 0
	}
	sort.Float64s(v)
	return v[min(len(v)-1, int(share*float64(len(v))))]
}
