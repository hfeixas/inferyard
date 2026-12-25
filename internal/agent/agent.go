// Package agent runs on each machine: it finds the inference servers there, tells the gateway about them, and passes the
// gateway's requests on to them. Their keys never leave the machine. Managing marketplace builds is opt-in.
package agent

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hfeixas/inferyard/internal/detect"
	"github.com/hfeixas/inferyard/internal/trust"
	"github.com/hfeixas/inferyard/internal/tunnel"
)

// Report is what a machine says of itself.
type Report struct {
	ID       string          `json:"id"`
	Name     string          `json:"name"`
	OS       string          `json:"os"`
	Arch     string          `json:"arch"`
	MemoryGB int             `json:"memoryGB,omitempty"`
	Version  string          `json:"version"`
	Servers  []detect.Server `json:"servers"`
	Controls bool            `json:"controls,omitempty"` // supports private service inspection
}

type Options struct {
	Gateway *url.URL
	Token   string // the join key
	ID      string
	Secret  string // this machine's own, which its key for a gateway is made from; New makes one when there is none
	Plain   bool   // speak plain HTTP to the gateway, without knowing who it is
	Name    string
	Version string
	// Keys by port, for servers that want one.
	Keys map[int]string
	// MarketDir opts into marketplace installations and serving, independently of registered services.
	MarketDir  string
	services   []hostService
	serviceDir string
	// Skip these ports: the gateway's own, when it is on this machine.
	Skip map[int]bool
	Log  *slog.Logger
	// Describe changes what is said of the machine, for a demo of machines that aren't there.
	Describe func(*Report)
	// Find looks for servers: a detect.Finder unless a test says otherwise.
	Find func(context.Context, detect.Options) ([]detect.Server, error)
	// Finish is how long answers under way may still take once Run's context has ended. Left is told as soon as another agent
	// can take this one's place.
	Finish time.Duration
	Left   func()
}

type Agent struct {
	o       Options
	wrong   error       // with the options
	home    *url.URL    // the gateway, as it is really reached
	secure  *tls.Config // how it is known; nil when plain
	invite  string      // the secret in the join key
	key     string      // this machine's own at that gateway
	client  *http.Client
	asked   time.Time // when it last asked to join
	refused string    // what the gateway said then
	mu      sync.Mutex
	servers []detect.Server
	checked map[string]*check
	mute    map[int]time.Time // servers that stopped answering while they listen, and since when
	direct  http.RoundTripper
	now     chan struct{} // look at once: a server stopped answering
	cut     chan struct{} // the gateway has gone
	taken   chan struct{} // closed while the gateway takes this machine's reports

	sending sync.Mutex // one report at a time, or an older one could arrive last and stand
	yard    device
}

// check is what one test of a model showed.
type check struct {
	at      time.Time
	apis    []string
	err     error
	running bool
	tested  bool   // it was asked, not only taken to be busy
	front   int    // the engine that really answers, when this server only passes requests on
	behind  string // and the model it runs
}

const (
	lookEvery  = 4 * time.Second
	againAfter = time.Minute
	// muteFor is how long a server may leave even simple questions unanswered. Some answer nothing while they work.
	muteFor = 10 * time.Minute
)

func New(o Options) *Agent {
	if o.Find == nil {
		o.Find = new(detect.Finder).Find
	}
	a := &Agent{o: o, checked: map[string]*check{}, mute: map[int]time.Time{}, now: make(chan struct{}, 1), cut: make(chan struct{}, 1), taken: make(chan struct{}), direct: &http.Transport{Proxy: nil, DisableCompression: true, MaxIdleConnsPerHost: 8, IdleConnTimeout: 30 * time.Second,
		DialContext: (&net.Dialer{Timeout: 5 * time.Second}).DialContext}}
	home := *o.Gateway
	a.home = &home
	print := ""
	if o.Plain {
		a.invite, print, _ = strings.Cut(o.Token, ".")
	} else {
		a.invite, print, a.wrong = trust.Split(o.Token)
		a.secure = trust.Config(home.Hostname(), print, home.Scheme == "https")
		if home.Port() == "" && home.Scheme == "http" {
			home.Host = net.JoinHostPort(home.Hostname(), "80")
		}
		home.Scheme = "https"
	}
	if o.Secret == "" {
		o.Secret = rand.Text()
	}
	a.key = trust.MachineKey(o.Secret, print)
	a.client = &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{Proxy: nil, TLSClientConfig: a.secure, MaxIdleConnsPerHost: 2, IdleConnTimeout: time.Minute}}
	return a
}

// Run looks, reports and serves until ctx ends.
func (a *Agent) Run(ctx context.Context) error {
	if a.wrong != nil {
		return a.wrong
	}
	defer a.yard.shutdown()
	if a.o.MarketDir != "" || len(a.o.services) != 0 {
		if a.o.Plain {
			return errors.New("service management requires a verified gateway")
		}
		if err := a.initServices(); err != nil {
			return err
		}
		watch, cancel := context.WithCancel(ctx)
		var workers sync.WaitGroup
		workers.Go(func() { a.watchServices(watch) })
		defer func() { cancel(); workers.Wait() }()
	}
	header := http.Header{"Authorization": {"Bearer " + a.key}, "X-Machine": {a.o.ID}}
	a.scan(ctx)
	connected := true
	var once sync.Mutex
	lost := func(err error) {
		once.Lock()
		defer once.Unlock()
		if err != nil && connected {
			a.o.Log.Warn("can't reach the gateway, trying again", "gateway", a.o.Gateway.Redacted(), "err", a.plainly(err))
			select {
			case a.cut <- struct{}{}:
			default:
			}
		} else if err == nil && !connected {
			a.o.Log.Info("connected to the gateway again")
		}
		connected = err == nil
	}
	if err := a.report(ctx); err != nil {
		a.o.Log.Warn("the gateway didn't take the first report", "err", a.plainly(err))
	}
	over := make(chan struct{})
	go func() {
		defer close(over)
		tunnel.Serve(ctx, 4, a.o.Finish, func(ctx context.Context) (net.Conn, error) { return a.dial(ctx, header) }, a, lost)
	}()
	tick := time.NewTicker(lookEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			if a.o.Left != nil {
				a.o.Left()
			}
			<-over
			return nil
		case <-tick.C:
		case <-a.now:
		case <-a.cut:
			a.knock(ctx)
			continue
		}
		a.scan(ctx)
		if err := a.report(ctx); err != nil && ctx.Err() == nil {
			a.o.Log.Debug("report not taken", "err", err)
		}
	}
}

// dial opens a connection to the gateway once it has a report from this machine. When the gateway has just been replaced, the
// report may have gone to the one before. The next one is then told at once, not when it is time for another report.
func (a *Agent) dial(ctx context.Context, header http.Header) (net.Conn, error) {
	for again := false; ; again = true {
		a.mu.Lock()
		taken := a.taken
		a.mu.Unlock()
		select {
		case <-taken:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		conn, err := tunnel.Dial(ctx, a.home, a.secure, "/agent/tunnel", header)
		if again || !errors.Is(err, tunnel.ErrStranger) {
			return conn, err
		}
		a.mu.Lock()
		if a.taken == taken { // the first to hear of it
			a.taken = make(chan struct{})
			select {
			case a.cut <- struct{}{}:
			default:
			}
		}
		a.mu.Unlock()
	}
}

// knock tells a gateway that has just gone, and may only be restarting, what is here until it listens or it is time to look
// around again.
func (a *Agent) knock(ctx context.Context) {
	for pause := 100 * time.Millisecond; pause < 2*time.Second; pause *= 2 {
		if a.report(ctx) == nil {
			return
		}
		select {
		case <-time.After(pause):
		case <-ctx.Done():
			return
		}
	}
}

// A restarted unit can immediately reclaim its old port. Do not let the last
// process's successful probe count as a health check of its replacement.
func (a *Agent) clearPort(port int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	prefix := strconv.Itoa(port) + " "
	for id := range a.checked {
		if strings.HasPrefix(id, prefix) {
			delete(a.checked, id)
		}
	}
	a.servers = slices.DeleteFunc(a.servers, func(s detect.Server) bool { return s.Port == port })
	delete(a.mute, port)
	select {
	case a.now <- struct{}{}:
	default:
	}
}

func (a *Agent) scan(ctx context.Context) {
	found, err := a.o.Find(ctx, detect.Options{Keys: a.o.Keys, Skip: a.o.Skip, Wait: time.Second})
	if err != nil {
		a.o.Log.Warn("looking for servers", "err", err)
		return
	}
	a.mu.Lock()
	before := append([]detect.Server(nil), a.servers...)
	a.servers = found
	running := "" // the engines and their models, but not how busy they are
	for _, s := range found {
		if s.Own() {
			running += fmt.Sprintf(" :%d", s.Port)
			for _, m := range s.Models {
				running += " " + m.ID
			}
		}
	}
	for i := range a.servers {
		s := &a.servers[i]
		if !s.Mute() {
			delete(a.mute, s.Port)
			a.verify(ctx, s, running)
			continue
		}
		since, ok := a.mute[s.Port]
		if !ok {
			since = time.Now()
			a.mute[s.Port] = since
		}
		if quiet := time.Since(since); quiet > muteFor {
			s.State, s.Why = detect.Failing, fmt.Sprintf("It has answered nothing for %d minutes, though it is still running.", int(quiet.Minutes()))
		}
	}
	found = append([]detect.Server(nil), a.servers...)
	a.mu.Unlock()
	if was, is := summary(before), summary(found); was != is {
		a.o.Log.Info("serving", "found", is)
	}
}

func summary(all []detect.Server) string {
	var parts []string
	for _, s := range all {
		what := fmt.Sprintf("%d models", len(s.Models))
		if len(s.Models) == 1 {
			what = s.Models[0].ID
		}
		parts = append(parts, fmt.Sprintf(":%d %s %s (%s)", s.Port, s.Engine, what, s.State))
	}
	return strings.Join(parts, ", ")
}

// verify sees that a server answers for what it lists: once for each model it has loaded, and again every minute while it
// fails. A busy server is plainly answering, a proxy to a cloud costs money, and a model on disk would have to load: none
// of those is asked. It happens beside the reports, so one slow server holds nothing up. The caller holds the lock.
func (a *Agent) verify(ctx context.Context, s *detect.Server, running string) {
	id, model := checkID(s)
	if model == "" {
		return
	}
	if !s.Own() {
		id += " | " + running // what it passes requests on to may have changed
	}
	c := a.checked[id]
	if c == nil {
		c = &check{}
		a.checked[id] = c
	}
	if !c.running && (c.at.IsZero() || (c.err != nil && time.Since(c.at) > againAfter)) {
		c.running = true
		go a.ask(ctx, *s, id, model, c)
	}
	c.tell(s)
}

func checkID(s *detect.Server) (id, model string) {
	if (s.State != detect.Ready && s.State != detect.Failing) || s.Cloud || s.Front != 0 {
		return "", ""
	}
	for _, m := range s.Models {
		if m.Loaded && m.Kind == "chat" {
			return fmt.Sprintf("%d %s %s %s", s.Port, s.Engine, s.Version, m.ID), m.ID
		}
	}
	return "", ""
}

func (c *check) tell(s *detect.Server) {
	switch {
	case c.at.IsZero():
		s.State, s.Why = detect.Loading, "Checking that it answers."
	case c.front != 0:
		s.State, s.Why, s.Front, s.APIs = detect.Ready, "", c.front, c.apis
		if c.behind != "" && c.behind != s.Models[0].ID {
			s.Why = fmt.Sprintf("It goes by %s, but %s on :%d is what answers.", s.Models[0].ID, c.behind, c.front)
		}
	case c.err != nil:
		s.State, s.Why = detect.Failing, c.err.Error()
	default:
		s.State, s.Why, s.APIs = detect.Ready, "", c.apis
	}
	if _, model := checkID(s); model != "" && c.err == nil && c.tested {
		s.Tested = &detect.Test{Model: model, Ago: int(time.Since(c.at).Seconds())}
	}
}

func (a *Agent) ask(ctx context.Context, s detect.Server, id, model string, began *check) {
	apis := detect.Speaks(ctx, s)
	var err error
	front, idle := 0, s.Load == nil || s.Load.Running+s.Load.Waiting == 0
	if idle {
		var api string
		tokens, watched, stop := 1, make(chan int, 1), context.CancelFunc(func() {})
		if engines := a.engines(); !s.Own() && len(engines) > 0 {
			tokens = 24 // long enough to see where it goes
			var watch context.Context
			watch, stop = context.WithCancel(ctx)
			go func() { watched <- s.Behind(watch, engines) }()
		} else {
			watched <- 0
		}
		api, err = detect.Answers(ctx, s, model, tokens)
		stop()
		front = <-watched
		if api == "messages" && !slices.Contains(apis, "messages") {
			apis = []string{"messages"}
		}
	}
	if ctx.Err() != nil {
		return
	}
	a.mu.Lock()
	if a.checked[id] != began { // it stopped answering in the meantime, so this is old news
		a.mu.Unlock()
		return
	}
	c := &check{at: time.Now(), apis: apis, err: err, front: front, tested: idle}
	for _, x := range a.servers {
		if x.Port == front && len(x.Models) > 0 {
			c.behind = x.Models[0].ID
		}
	}
	a.checked[id] = c
	for i := range a.servers {
		if a.servers[i].Port == s.Port {
			c.tell(&a.servers[i])
		}
	}
	a.mu.Unlock()
	if err != nil {
		a.o.Log.Warn("a server lists a model it doesn't answer for", "port", s.Port, "model", model, "err", err)
	}
	a.report(ctx)
}

// engines are the ports of the engines found here.
func (a *Agent) engines() map[int]bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := map[int]bool{}
	for _, s := range a.servers {
		if s.Own() {
			out[s.Port] = true
		}
	}
	return out
}

func (a *Agent) report(ctx context.Context) error {
	a.sending.Lock()
	defer a.sending.Unlock()
	err := a.send(ctx)
	a.mu.Lock()
	defer a.mu.Unlock()
	select {
	case <-a.taken:
		if err != nil {
			a.taken = make(chan struct{})
		}
	default:
		if err == nil {
			close(a.taken)
		}
	}
	return err
}

func (a *Agent) send(ctx context.Context) error {
	a.mu.Lock()
	servers := append([]detect.Server{}, a.servers...)
	r := Report{ID: a.o.ID, Name: a.o.Name, OS: runtime.GOOS, Arch: runtime.GOARCH, MemoryGB: memoryGB(), Version: a.o.Version, Servers: servers}
	r.Controls = !a.o.Plain && (a.o.MarketDir != "" || len(a.o.services) != 0)
	a.mu.Unlock()
	if a.o.Describe != nil {
		a.o.Describe(&r)
	}
	body, err := json.Marshal(r)
	if err != nil {
		return err
	}
	status, said, err := a.tell(ctx, "/agent/report", a.key, body)
	if status == 401 { // it doesn't know this machine yet, or not any more
		if err := a.join(ctx); err != nil {
			return err
		}
		status, said, err = a.tell(ctx, "/agent/report", a.key, body)
	}
	if err == nil && status != 200 {
		err = fmt.Errorf("the gateway answered %d: %s", status, said)
	}
	return err
}

// join shows the gateway the join key, and gives it the key this machine will use from then on.
func (a *Agent) join(ctx context.Context) error {
	if time.Since(a.asked) < time.Minute && a.refused != "" {
		return errors.New(a.refused)
	}
	a.asked = time.Now()
	body, _ := json.Marshal(map[string]string{"id": a.o.ID, "key": a.key})
	status, said, err := a.tell(ctx, "/agent/join", a.invite, body)
	if err != nil {
		return err
	}
	if status != 200 {
		if a.refused != said {
			a.o.Log.Warn("the gateway doesn't let this machine in", "gateway", a.o.Gateway.Redacted(), "it said", said)
		}
		a.refused = first(said, "it answered "+strconv.Itoa(status))
		return errors.New(a.refused)
	}
	a.refused = ""
	a.o.Log.Info("joined the gateway", "gateway", a.o.Gateway.Redacted())
	return nil
}

func first(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func (a *Agent) tell(ctx context.Context, path, key string, body []byte) (status int, said string, err error) {
	req, err := http.NewRequestWithContext(ctx, "POST", a.home.JoinPath(path).String(), bytes.NewReader(body))
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Machine", a.o.ID)
	res, err := a.client.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer res.Body.Close()
	text, _ := io.ReadAll(io.LimitReader(res.Body, 300))
	return res.StatusCode, strings.TrimSpace(string(text)), nil
}

// plainly explains the one failure whose own words say little.
func (a *Agent) plainly(err error) error {
	var not tls.RecordHeaderError
	if errors.As(err, &not) || strings.Contains(err.Error(), "HTTP response to HTTPS client") {
		return errors.New("what answers there speaks only plain HTTP, and a gateway speaks both. If it is a proxy in front of the gateway, use its https address, or --plain on a network you trust")
	}
	return err
}

// passed are the addresses the gateway may ask of a server here.
var passed = map[string]bool{
	"/v1/chat/completions": true, "/v1/completions": true, "/v1/messages": true, "/v1/messages/count_tokens": true, "/v1/responses": true,
	"/v1/embeddings": true, "/v1/rerank": true, "/rerank": true,
	"/v1/audio/speech": true, "/v1/audio/transcriptions": true, "/v1/audio/translations": true, "/v1/images/generations": true, "/v1/images/edits": true,
}

// ServeHTTP answers the gateway: /s/<port>/v1/… goes to the server on that port, if it is one we found.
func (a *Agent) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !a.o.Plain && strings.HasPrefix(r.URL.Path, "/yard/") {
		a.market(w, r)
		return
	}
	rest, ok := strings.CutPrefix(r.URL.Path, "/s/")
	port, path, _ := strings.Cut(rest, "/")
	n, err := strconv.Atoi(port)
	path = "/" + path
	if !ok || err != nil || r.Method != "POST" || !passed[path] {
		http.Error(w, "no such address on this machine", http.StatusNotFound)
		return
	}
	var to *detect.Server
	a.mu.Lock()
	for i := range a.servers {
		if a.servers[i].Port == n {
			s := a.servers[i]
			to = &s
		}
	}
	a.mu.Unlock()
	if to == nil {
		w.Header().Set("X-Inferyard-Down", "1")
		http.Error(w, "that server is no longer running", http.StatusBadGateway)
		return
	}
	// The whole request is read before it is passed on. An engine may answer the moment it has the last byte, and Go's
	// server then closes a request that is still being read, which would cut the answer short.
	body, err := io.ReadAll(r.Body) // the gateway limits its size
	if err != nil {
		return
	}
	again := func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(body)), nil }
	base, _ := url.Parse(to.URL(path))
	proxy := httputil.ReverseProxy{
		Transport: eager{a.direct}, FlushInterval: -1, ErrorLog: slog.NewLogLogger(a.o.Log.Handler(), slog.LevelDebug),
		Rewrite: func(p *httputil.ProxyRequest) {
			p.Out.URL.Scheme, p.Out.URL.Host, p.Out.URL.Path, p.Out.URL.RawPath, p.Out.Host = base.Scheme, base.Host, base.Path, "", base.Host
			for _, h := range []string{"Authorization", "X-Api-Key", "Cookie"} {
				p.Out.Header.Del(h)
			}
			p.Out.Body, _ = again()
			p.Out.GetBody, p.Out.ContentLength, p.Out.TransferEncoding = again, int64(len(body)), nil
			detect.Sign(p.Out.Header, to.Key)
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if r.Context().Err() == nil {
				a.forget(n) // look again before offering it once more
			}
			w.Header().Set("X-Inferyard-Down", "1")
			http.Error(w, "the server on this machine didn't answer", http.StatusBadGateway)
		},
	}
	proxy.ServeHTTP(w, r)
}

func (a *Agent) forget(port int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for id := range a.checked {
		if strings.HasPrefix(id, strconv.Itoa(port)+" ") {
			delete(a.checked, id)
		}
	}
	for i := range a.servers {
		if a.servers[i].Port == port {
			a.servers[i].State, a.servers[i].Why = detect.Failing, "It stopped answering."
		}
	}
	select {
	case a.now <- struct{}{}:
	default:
	}
}

var memoryGB = sync.OnceValue(func() int {
	if runtime.GOOS == "darwin" {
		out, _ := exec.Command("sysctl", "-n", "hw.memsize").Output()
		n, _ := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
		return int((n + 1<<29) >> 30)
	}
	data, _ := os.ReadFile("/proc/meminfo")
	for _, line := range strings.Split(string(data), "\n") {
		if f := strings.Fields(line); len(f) > 1 && f[0] == "MemTotal:" {
			n, _ := strconv.ParseInt(f[1], 10, 64)
			return int((n + 1<<19) >> 20)
		}
	}
	return 0
})
