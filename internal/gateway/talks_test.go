package gateway

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestConversationsNeitherMixNorSplit(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	y.engine("a", []string{"big", "small"}, 0, func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(body(r), "break") {
			w.WriteHeader(400)
			fmt.Fprint(w, `{"error":{"message":"no"}}`)
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"Hi"},"finish_reason":"stop"}],"usage":{"prompt_tokens":100,"completion_tokens":5,"prompt_tokens_details":{"cached_tokens":60}}}`)
	})
	// say sends a conversation of so many turns, and gives the one it was logged as.
	say := func(model, system, first string, turns int, more ...string) string {
		t.Helper()
		messages := []string{fmt.Sprintf(`{"role":"system","content":%q},{"role":"user","content":%q}`, system, first)}
		for i := 1; i < turns; i++ {
			messages = append(messages, fmt.Sprintf(`{"role":"assistant","content":"a%d"},{"role":"user","content":"q%d"}`, i, i))
		}
		y.post("/v1/chat/completions", fmt.Sprintf(`{"model":%q,"messages":[%s]}`, model, strings.Join(messages, ",")), more...)
		return y.last().Talk
	}
	same := func(what string, ids ...string) string {
		t.Helper()
		for _, id := range ids {
			if id == "" || id != ids[0] {
				t.Errorf("%s: %q", what, ids)
			}
		}
		return ids[0]
	}
	all := map[string]string{}
	other := func(what, id string) {
		t.Helper()
		if was := all[id]; was != "" {
			t.Errorf("%s is taken for %s", what, was)
		}
		all[id] = what
	}

	// Tools that name their session, whatever model and prompt they use in it, and when they shorten it.
	claude := []string{"X-Claude-Code-Session-Id", "11111111-secret-session"}
	other("Claude Code", same("Claude Code with a helper", say("big", "You are Claude Code", "Fix it", 1, claude...), say("small", "Name this", "Fix it", 1, claude...), say("big", "You are Claude Code", "Fix it", 3, claude...), say("big", "You are Claude Code", "In short: it was fixed", 2, claude...)))
	other("another session of it", say("big", "You are Claude Code", "Fix it", 1, "X-Claude-Code-Session-Id", "2222"))
	other("opencode", same("opencode", say("big", "s", "Go", 1, "X-Session-Affinity", "ses_1"), say("big", "s", "shorter", 2, "X-Session-Affinity", "ses_1")))
	y.post("/v1/responses", `{"model":"big","input":"Go","prompt_cache_key":"thread-1"}`)
	codex := y.last().Talk
	y.post("/v1/responses", `{"model":"big","input":[{"role":"user","content":"Go on"}],"prompt_cache_key":"thread-1"}`)
	other("Codex", same("Codex", codex, y.last().Talk))

	// Tools that don't: by how it opens, and the same opening again is another one.
	script := same("a script", say("big", "Be brief", "Say hello", 1), say("big", "Be brief", "Say hello", 2), say("big", "Be brief", "Say hello", 3))
	other("a script", script)
	other("another question", say("big", "Be brief", "Say goodbye", 1))
	again := same("the script, run again", say("big", "Be brief", "Say hello", 1), say("big", "Be brief", "Say hello", 2))
	other("the script, run again", again)
	other("a question in one piece", func() string { y.post("/v1/responses", `{"model":"big","input":"Hello there"}`); return y.last().Talk }())
	_, second, _ := y.g.store.AddKey("second", Limits{})
	other("the same session name from another key", say("big", "You are Claude Code", "Fix it", 1, append(claude, "Authorization", "Bearer "+second)...))

	// After the gateway was started again it goes on as itself.
	fresh := newTalks()
	l, err := openLedger(y.dir, fresh.remember)
	if err != nil {
		t.Fatal(err)
	}
	l.file.Close()
	key, _ := y.g.store.Client(y.key)
	var top map[string]json.RawMessage
	json.Unmarshal([]byte(`{"messages":[{"role":"system","content":"Be brief"},{"role":"user","content":"Say hello"},{"role":"assistant","content":"a1"},{"role":"user","content":"q1"},{"role":"user","content":"q2"}]}`), &top)
	same("after a restart", again, fresh.of(key, http.Header{}, top))

	// Nothing of what was said is in the log, nor the tool's name for it.
	log, _ := os.ReadFile(filepath.Join(y.dir, "requests.jsonl"))
	for _, word := range []string{"secret-session", "ses_1", "thread-1", "hello", "Fix it"} {
		if strings.Contains(string(log), word) {
			t.Errorf("the log has %q in it", word)
		}
	}

	ask := func(path string, more ...string) (out struct {
		Total, Failed        int
		Conversations        []Talk
		Requests             []Record
		Names, Tools, Models []string
	}) {
		t.Helper()
		if more == nil {
			more = y.admin()
		}
		res, text := y.send("GET", path, "", more...)
		if err := json.Unmarshal([]byte(text), &out); err != nil || res.StatusCode != 200 {
			t.Fatal(res.StatusCode, text)
		}
		return out
	}
	a := ask("/api/conversations")
	if a.Total != len(all) || a.Failed != 0 || len(a.Models) != 2 || len(a.Tools) != 2 {
		t.Errorf("%d conversations of %d, %+v", a.Total, len(all), a)
	}
	for i, c := range a.Conversations {
		if i > 0 && c.Last.After(a.Conversations[i-1].Last) {
			t.Error("they aren't in order")
		}
		if all[c.ID] == "Claude Code" && (c.Requests != 4 || c.In != 400 || c.Cached != 240 || c.Out != 20 || strings.Join(c.Models, ",") != "big,small" || strings.Join(c.Names, ",") != "big,small") {
			t.Errorf("Claude Code's: %+v", c)
		}
	}
	if a := ask("/api/conversations?model=small"); a.Total != 1 || a.Conversations[0].Requests != 4 {
		t.Errorf("those that used the small one: %+v", a)
	}
	if a := ask("/api/conversations?search=small"); a.Total != 1 || a.Conversations[0].Requests != 4 {
		t.Errorf("conversations matching a search: %+v", a)
	}
	if a := ask("/api/conversations?search=no-such-conversation"); a.Total != 0 {
		t.Errorf("conversation search that matches nothing: %+v", a)
	}
	if a := ask("/api/conversations?limit=2&from=1"); len(a.Conversations) != 2 || a.Total != len(all) {
		t.Errorf("a part of them: %+v", a)
	}
	say("big", "Be brief", "Say hello", 3)
	say("big", "Be brief", "Say break", 1)
	if a := ask("/api/conversations?failed=1"); a.Total != 1 || a.Failed != 1 || a.Conversations[0].Failed != 1 {
		t.Errorf("those with a failure: %+v", a)
	}
	if a := ask("/api/requests?conversation=" + again); a.Total != 3 {
		t.Errorf("the requests of one: %+v", a)
	}

	// One that began before the period and is still going is whole in it. One that ended before isn't there.
	old := time.Now().Add(-5 * time.Hour)
	y.g.ledger.keep(Record{At: old, Client: "tests", Key: key.ID, Asked: "big", Model: "big", Status: 200, In: 7, Talk: "sold"})
	y.g.ledger.keep(Record{At: old, Client: "tests", Key: key.ID, Asked: "big", Model: "big", Status: 200, In: 7, Talk: "slong"})
	y.g.ledger.keep(Record{At: time.Now(), Client: "tests", Key: key.ID, Asked: "big", Model: "big", Status: 200, In: 7, Talk: "slong"})
	y.g.ledger.keep(Record{At: time.Now(), Client: "tests", Key: key.ID, Asked: "big", Status: 503, Error: "nobody", Talk: "snobody"})
	if res, all := y.send("GET", "/api/conversations?hours=1", ""); res.StatusCode != 200 || strings.Contains(all, "null") {
		t.Error("a list that is null, which the page can't read:", all)
	}
	n := 0
	for _, c := range ask("/api/conversations?hours=1").Conversations {
		if n++; c.ID == "sold" || c.ID == "slong" && (c.Requests != 2 || c.Last.Sub(c.At) < 4*time.Hour) {
			t.Errorf("%+v", c)
		}
	}
	if n < 2 {
		t.Error("the last hour has none")
	}

	// A key with limits sees only its own.
	y.limited(Limits{Tokens: 1 << 30})
	for _, c := range ask("/api/conversations", "Authorization", "Bearer "+y.key).Conversations {
		if c.Client != "tests" {
			t.Errorf("it is shown %+v", c)
		}
	}
	if res, _ := y.send("GET", "/api/conversations", "", "Authorization", ""); res.StatusCode != 401 {
		t.Error("without a key:", res.StatusCode)
	}
}

func TestOpeningsAreForgottenInTime(t *testing.T) {
	x, now := newTalks(), time.Now()
	for i := range 10000 {
		x.now[fmt.Sprint(i)] = &talk{last: now.Add(-time.Duration(i) * time.Second)}
	}
	if x.trim(now); len(x.now) != 3600 {
		t.Errorf("%d are left", len(x.now))
	}
}
