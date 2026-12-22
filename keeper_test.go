package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/hfeixas/inferyard/internal/agent"
	"github.com/hfeixas/inferyard/internal/detect"
)

// started runs the gateway as the system would, and gives what it said once it answers.
func started(t *testing.T, exe, dir, at string) (*exec.Cmd, string) {
	t.Helper()
	said := filepath.Join(t.TempDir(), "said")
	out, err := os.Create(said)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	c := exec.Command(exe, "gateway", "--listen", at, "--data", dir)
	c.Env, c.Stdout, c.Stderr = append(os.Environ(), keeping+"=1"), out, out
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { // also what a failed test leaves behind
		c.Process.Signal(syscall.SIGTERM)
		c.Wait()
		exec.Command("pkill", "-KILL", "-f", settings(dir)).Run()
	})
	for range 200 {
		if res, err := http.Get("http://" + at + "/health"); err == nil {
			res.Body.Close()
			text, _ := os.ReadFile(said)
			return c, string(text)
		}
		time.Sleep(25 * time.Millisecond)
	}
	text, _ := os.ReadFile(said)
	t.Fatalf("the gateway doesn't answer: %s", text)
	return nil, ""
}

// processes are those of this program that run with these settings.
func processes(dir string) int {
	out, _ := exec.Command("pgrep", "-f", settings(dir)).Output()
	return len(strings.Fields(string(out)))
}

func settings(dir string) string { return "gateway --listen .* --data " + dir }

func TestAServiceThatIsReplacedFinishesItsAnswers(t *testing.T) {
	exe, dir := filepath.Join(t.TempDir(), "inferyard"), t.TempDir()
	if out, err := exec.Command("go", "build", "-o", exe, ".").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	at := l.Addr().String()
	l.Close()
	first, said := started(t, exe, dir, at)
	find := func(what string) string { return regexp.MustCompile(what + `[\w.-]+`).FindString(said) }

	slow, begun := make(chan struct{}), make(chan struct{}, 1)
	finish := sync.OnceFunc(func() { close(slow) })
	defer finish()
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), "go on") {
			fmt.Fprint(w, `{"choices":[{"message":{"content":"quick"},"finish_reason":"stop"}]}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"first"}}]}`+"\n\n")
		w.(http.Flusher).Flush()
		begun <- struct{}{}
		<-slow
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":" and last"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
	}))
	defer engine.Close()
	u, _ := url.Parse(engine.URL)
	port, _ := strconv.Atoi(u.Port())
	home, _ := url.Parse("http://" + at)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go agent.New(agent.Options{Gateway: home, Token: find("iy_join_"), ID: "a", Secret: "of a", Name: "a", Log: slog.New(slog.DiscardHandler),
		Find: func(context.Context, detect.Options) ([]detect.Server, error) {
			return []detect.Server{{Port: port, Engine: "vllm", State: detect.Ready, Base: engine.URL, APIs: []string{"chat"}, Load: &detect.Load{}, Models: []detect.Model{{ID: "m", Loaded: true, Kind: "chat"}}}}, nil
		}}).Run(ctx)

	do := func(method, path, key, body string) (*http.Response, error) {
		req, _ := http.NewRequest(method, "http://"+at+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+key)
		return http.DefaultClient.Do(req)
	}
	res, err := do("POST", "/api/keys", find("iy_admin_"), `{"name":"test"}`)
	if err != nil {
		t.Fatal(err)
	}
	var made struct{ Secret string }
	all, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if json.Unmarshal(all, &made); made.Secret == "" {
		t.Fatalf("no key: %d %s", res.StatusCode, all)
	}
	ask := func(what string, stream bool) *http.Response {
		t.Helper()
		for until := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
			res, err := do("POST", "/v1/chat/completions", made.Secret, fmt.Sprintf(`{"model":"m","stream":%t,"messages":[{"role":"user","content":%q}]}`, stream, what))
			if err == nil && res.StatusCode == 200 {
				return res
			} else if time.Now().After(until) {
				t.Fatalf("no answer to %q: %v %v", what, res, err)
			}
			if err == nil {
				res.Body.Close()
			}
		}
	}
	long := ask("go on", true)
	defer long.Body.Close()
	lines := bufio.NewReader(long.Body)
	if text, err := lines.ReadString('\n'); err != nil || !strings.Contains(text, "first") {
		t.Fatal(text, err)
	}
	<-begun

	began := time.Now()
	first.Process.Signal(syscall.SIGTERM)
	if err := first.Wait(); err != nil {
		t.Errorf("the keeper ended with %v", err)
	}
	if took := time.Since(began); took > 3*time.Second {
		t.Errorf("the keeper took %s to go", took)
	}
	started(t, exe, dir, at)
	ask("hello", false).Body.Close()
	if n := processes(dir); n != 3 {
		t.Errorf("%d processes run instead of the new two and the old one", n)
	}
	finish()
	if rest, err := io.ReadAll(lines); err != nil || !strings.Contains(string(rest), "and last") {
		t.Errorf("the answer was cut: %v %s", err, rest)
	}
	for until := time.Now().Add(5 * time.Second); processes(dir) != 2; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(until) {
			t.Fatalf("%d processes run after the last answer", processes(dir))
		}
	}
}

// Whatever ends one of the two ends the other, so that the system starts both again.
func TestNeitherOutlivesTheOtherForNothing(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "inferyard")
	if out, err := exec.Command("go", "build", "-o", exe, ".").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	gone := func(dir, what string) {
		for until := time.Now().Add(5 * time.Second); processes(dir) > 0; time.Sleep(50 * time.Millisecond) {
			if time.Now().After(until) {
				t.Fatalf("%d still run after %s was killed", processes(dir), what)
			}
		}
	}
	free := func() string {
		l, _ := net.Listen("tcp", "127.0.0.1:0")
		defer l.Close()
		return l.Addr().String()
	}
	dir := t.TempDir()
	keeper, _ := started(t, exe, dir, free())
	keeper.Process.Kill()
	gone(dir, "the keeper")

	dir = t.TempDir()
	keeper, _ = started(t, exe, dir, free())
	out, _ := exec.Command("pgrep", "-P", strconv.Itoa(keeper.Process.Pid)).Output()
	pid, _ := strconv.Atoi(strings.TrimSpace(string(out)))
	if pid == 0 {
		t.Fatal("no second process")
	}
	syscall.Kill(pid, syscall.SIGKILL)
	if err := keeper.Wait(); err == nil {
		t.Error("the keeper says all is well")
	}
	gone(dir, "the gateway")
}
