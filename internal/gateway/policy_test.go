package gateway

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

func TestPolicyPreview(t *testing.T) {
	y := newYard(t)
	var calls atomic.Int32
	engine := func(http.ResponseWriter, *http.Request) { calls.Add(1) }
	y.engine("alpha", []string{"Large"}, 4, engine)
	y.engine("beta", []string{"Large", "Small"}, 4, engine)
	y.engine("cloud", []string{"vendor/Remote"}, 4, engine)
	if err := y.g.store.SetAlias(Alias{Name: "coding", Targets: []string{"Small"}}); err != nil {
		t.Fatal(err)
	}
	preview := func(body string) policyResult {
		t.Helper()
		res, text := y.post("/api/preview", body, y.admin()...)
		var result policyResult
		if res.StatusCode != 200 || json.Unmarshal([]byte(text), &result) != nil {
			t.Fatalf("preview %d: %s", res.StatusCode, text)
		}
		return result
	}
	const draft = `{"name":"coding","targets":["alpha/Large","beta/Large"]`
	base := preview(draft + `}`)
	if base.Model != "Large" || base.Machine != "alpha" || base.Waiting || base.Slots != 4 {
		t.Fatal(base)
	}
	busy := draft + `,"busy":"` + base.Place + ` Large"`
	if r := preview(busy + `}`); r.Machine != "alpha" || !r.Waiting {
		t.Fatal("without spill should wait", r)
	}
	if r := preview(busy + `,"spill":true}`); r.Machine != "beta" || r.Choice != 1 || len(r.Path) != 1 || !strings.Contains(r.Path[0].What, "slots") {
		t.Fatal("spill should bypass a full server", r)
	}
	if r := preview(busy + `,"spill":true,"extra":1,"slots":[{"id":"machine alpha","name":"alpha","atOnce":1}]}`); r.Machine != "beta" || len(r.Path) != 1 || !strings.Contains(r.Path[0].What, "running") {
		t.Fatal("machine threshold", r)
	}
	if r := preview(busy + `,"spill":true,"extra":1,"slots":[{"id":"model large","name":"Large","atOnce":1}]}`); r.Machine != "alpha" || !r.Waiting {
		t.Fatal("the same model on both machines shares the limit", r)
	}
	auto := `{"name":"auto:code","targets":["alpha/Large","beta/Small"],"busy":"` + base.Place + ` Large"`
	if r := preview(auto + `}`); r.Machine != "alpha" || !r.Waiting {
		t.Fatal("a preferred server waits at physical capacity", r)
	}
	if r := preview(auto + `,"extra":1,"slots":[{"id":"machine alpha","name":"alpha","atOnce":1}]}`); r.Machine != "beta" || r.Model != "Small" || r.Waiting || r.Choice != 1 {
		t.Fatal("a configured concurrency cap should advance auto", r)
	}
	if r := preview(`{"name":"auto:code","targets":["missing","cloud/vendor/Remote"]}`); !r.Cloud || r.Model != "vendor/Remote" || r.Choice != 1 || len(r.Path) != 1 {
		t.Fatal("explicit cloud priority", r)
	}
	if r := preview(`{"name":"auto:code","targets":["beta"]}`); r.Machine != "beta" || r.Model == "" {
		t.Fatal("machine priority", r)
	}
	if r := preview(draft + `}`); r.Waiting || r.Busy != 0 {
		t.Fatal("preview load leaked into the fleet", r)
	}
	if st := y.g.store; calls.Load() != 0 || len(st.Auto()) != 0 || len(st.Limits()) != 0 || st.Aliases()[0].Targets[0] != "Small" {
		t.Fatal("preview made an inference or changed settings")
	}
}

func TestPolicyAutoThresholdOverridesAffinity(t *testing.T) {
	y := newYard(t)
	say := func(w http.ResponseWriter, r *http.Request) { sse(w, hello, stop, "[DONE]") }
	y.engine("first", []string{"large-70b"}, 4, say)
	y.engine("next", []string{"small-7b"}, 4, say)
	body := `{"name":"auto:code","targets":["first","next"],"previous":{"targets":[]},"slots":[{"id":"model large-70b","name":"large-70b","atOnce":1}]}`
	if res, text := y.send("PUT", "/api/policy", body, y.admin()...); res.StatusCode != 204 {
		t.Fatal(text)
	}
	ask := func(want string) {
		t.Helper()
		res, text := y.post("/v1/chat/completions", `{"model":"auto:code","stream":true,"messages":[{"role":"user","content":"fix main.go"}]}`, "X-Session-Affinity", "session")
		if res.StatusCode != 200 || res.Header.Get("X-Inferyard-Machine") != want {
			t.Fatalf("want %s, got %s: %s", want, res.Header.Get("X-Inferyard-Machine"), text)
		}
	}
	ask("first")
	h := y.g.gate.queue([]scope{{id: modelScope("large-70b")}}, func() need { return need{} })
	defer h.drop()
	ask("next")
}

func TestPolicyChanges(t *testing.T) {
	y := newYard(t)
	st := y.g.store
	if err := st.SetAlias(Alias{Name: "edit", Targets: []string{"A"}}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetTrial("edit", &Trial{Model: "C", Share: 10}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetLimits("model a", Rule{Name: "A", Limits: Limits{Tokens: 1000, PerMinute: 12}}); err != nil {
		t.Fatal(err)
	}
	put := func(body string, status int) {
		t.Helper()
		res, text := y.send("PUT", "/api/policy", body, y.admin()...)
		if res.StatusCode != status {
			t.Fatalf("save %d, expected %d: %s", res.StatusCode, status, text)
		}
	}
	const draft = `{"name":"edit","previous":{"targets":["A"]},"spill":true,"slots":[{"id":"model a","name":"A","was":0,"atOnce":2}],"targets":`
	put(draft+`["B","A"]}`, 409)
	put(draft+`["A","B"]}`, 204)
	put(draft+`["A","D"]}`, 409)
	if a := st.Aliases()[0]; !a.Spill || a.Trial == nil || a.Trial.Model != "C" || !slices.Equal(a.Targets, []string{"A", "B"}) {
		t.Fatal("lost trial or fallback", a)
	}
	const auto = `{"name":"auto:quick","targets":["fast"],"previous":{"targets":[]},"slots":[{"id":"model a","name":"A","atOnce":0,"was":`
	put(auto+`1}]}`, 409)
	if r := st.Limits()["model a"]; r.AtOnce != 2 || r.Tokens != 1000 || r.PerMinute != 12 || len(st.Auto()) > 0 {
		t.Fatal("conflict partially applied or erased other limits", r)
	}
	put(auto+`2}]}`, 204)
	reloaded, _, err := Open(y.dir)
	if err != nil {
		t.Fatal(err)
	}
	if r := reloaded.Limits()["model a"]; r.AtOnce != 0 || r.Tokens != 1000 || r.PerMinute != 12 || !slices.Equal(reloaded.Auto()["quick"], []string{"fast"}) {
		t.Fatal("clearing a slot threshold changed other fields", r)
	}
}
