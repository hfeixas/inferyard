package gateway

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestTheTryPage(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	stream := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"Hi\"},\"finish_reason\":\"stop\"}]}\n\ndata: {\"choices\":[],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":2}}\n\ndata: [DONE]\n\n")
	}
	y.engine("mac", []string{"m"}, 0, stream)
	y.engine("spark", []string{"m"}, 0, stream)
	body := func(model string) string {
		return `{"model":"` + model + `","stream":true,"stream_options":{"include_usage":true},"messages":[{"role":"user","content":"Hi"}]}`
	}

	// It is for whoever is signed in to the page, not for a tool's key.
	if res, _ := y.post("/api/try", body("m")); res.StatusCode != 401 {
		t.Errorf("a tool's key may use it: %d", res.StatusCode)
	}
	if res, _ := y.post("/api/try", body("m"), "Authorization", ""); res.StatusCode != 401 {
		t.Errorf("a stranger may use it: %d", res.StatusCode)
	}

	// It asks the machine that was picked, and the log has the request under the time the answer came with.
	for _, on := range []string{"spark", "mac"} {
		res, text := y.post("/api/try", body(on+"/m"), y.admin()...)
		if res.StatusCode != 200 || !strings.Contains(text, `"Hi"`) || res.Header.Get("X-Inferyard-Machine") != on {
			t.Fatalf("%s: %d from %q: %s", on, res.StatusCode, res.Header.Get("X-Inferyard-Machine"), text)
		}
		r := y.last()
		if r.Client != "Try page" || r.Machine != on || r.Out != 2 || r.At.Format(time.RFC3339Nano) != res.Header.Get("X-Inferyard-At") {
			t.Errorf("the log has %+v", r)
		}
	}

	// The limits for everything together, and for each tool, hold here too.
	for _, id := range []string{"all", "each"} {
		y.rule(id, Limits{PerMinute: 1})
		y.post("/api/try", body("m"), y.admin()...)
		if res, text := y.post("/api/try", body("m"), y.admin()...); res.StatusCode != 429 {
			t.Errorf("the limit for %s doesn't hold: %d %s", id, res.StatusCode, text)
		}
		y.rule(id, Limits{})
	}
}
