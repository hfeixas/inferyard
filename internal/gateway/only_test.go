package gateway

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
)

// sealer is a pretend cloud where m1 answers only in the Responses API, m2 in neither, and m3 as models do. It says no
// the way Azure does.
type sealer struct {
	mu     sync.Mutex
	asked  []string // what m1 was asked, when it was a real question
	sealed string   // what its thoughts are sealed with now
}

func (c *sealer) refuse(w http.ResponseWriter, r *http.Request, model, body string) bool {
	say := func(status int, text string) bool {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		fmt.Fprint(w, text)
		return true
	}
	const unsupported = `{"error":{"code":null,"message":"The requested operation is unsupported."}}`
	chat := r.URL.Path == "/v1/chat/completions"
	switch {
	case model == "m2", model == "m1" && chat:
		return say(400, unsupported)
	case model == "m3" && chat && strings.Contains(body, `"messages":[]`): // about the question, though it says "not supported"
		return say(400, `{"error":{"code":"unsupported_parameter","message":"Unsupported parameter: 'max_tokens' is not supported with this model."}}`)
	case model != "m1":
		return false
	case !strings.Contains(body, `"input"`):
		return say(400, `{"error":{"code":"missing_required_parameter","message":"Missing required parameter: 'input'."}}`)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.asked = append(c.asked, body)
	if strings.Contains(body, `"encrypted_content":"`) && !strings.Contains(body, `"encrypted_content":"`+c.sealed+`"`) {
		return say(400, `{"error":{"code":"invalid_encrypted_content","message":"The encrypted content could not be verified."}}`)
	}
	if strings.Contains(body, "fall over") {
		return say(200, `{"id":"resp_1","status":"failed","error":{"message":"It fell over."},"output":[]}`)
	}
	output := `[{"id":"rs_1","type":"reasoning","summary":[],"encrypted_content":"` + c.sealed + `"},{"type":"function_call","call_id":"call_abc","name":"read","arguments":"{\"p\":1}"}]`
	if strings.Contains(body, "function_call_output") {
		output = `[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"It says 7."}]}]`
	}
	whole := `{"id":"resp_1","status":"completed","output":` + output + `,"usage":{"input_tokens":100,"input_tokens_details":{"cached_tokens":80},"output_tokens":9}}`
	if !strings.Contains(body, `"stream":true`) {
		return say(200, whole)
	}
	w.Header().Set("Content-Type", "text/event-stream")
	fmt.Fprint(w, "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_1\"}}\n\n")
	if strings.Contains(output, "It says 7.") {
		fmt.Fprint(w, "data: {\"type\":\"response.output_text.delta\",\"output_index\":0,\"content_index\":0,\"delta\":\"It says 7.\"}\n\n")
	} else {
		fmt.Fprint(w, "data: {\"type\":\"response.output_item.added\",\"output_index\":1,\"item\":{\"type\":\"function_call\",\"call_id\":\"call_abc\",\"name\":\"read\",\"arguments\":\"\"}}\n\n",
			"data: {\"type\":\"response.function_call_arguments.delta\",\"output_index\":1,\"delta\":\"{\\\"p\\\":1}\"}\n\n")
	}
	fmt.Fprintf(w, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":%s}\n\n", whole)
	return true
}

func (c *sealer) last() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.asked[len(c.asked)-1]
}

func TestAModelThatAnswersOnlyInResponses(t *testing.T) {
	t.Parallel()
	y, x := newYard(t), &sealer{sealed: "SEAL-1"}
	c := &sky{there: []string{"m1", "m2", "m3"}}
	c.first = x.refuse
	at := y.under(c, 40)
	y.looked(at)

	_, listed := y.send("GET", "/api/clouds", "", y.admin()...)
	var models []struct{ ID, Kind string }
	json.Unmarshal([]byte(listed), &models)
	if len(models) != 3 || len(x.asked) != 0 {
		t.Fatalf("lists %s, after %d real questions", listed, len(x.asked))
	}
	for _, b := range y.g.fleet.backends() {
		if want := map[string]string{"m1": "responses"}[b.model.ID]; b.model.Only != want {
			t.Errorf("%s answers only in %q", b.model.ID, b.model.Only)
		}
	}

	const tools = `"tools":[{"type":"function","function":{"name":"read","parameters":{"type":"object"}}}],`
	turn := func(stream bool, model string) string {
		return fmt.Sprintf(`{"model":%q,"stream":%v,%s"messages":[{"role":"user","content":"Read it"},{"role":"assistant","content":null,"tool_calls":[{"id":"call_abc","type":"function","function":{"name":"read","arguments":"{\"p\":1}"}}]},{"role":"tool","tool_call_id":"call_abc","content":"7"}]}`, model, stream, tools)
	}
	for _, stream := range []bool{false, true} {
		res, got := y.post("/v1/chat/completions", fmt.Sprintf(`{"model":"m1","stream":%v,%s"messages":[{"role":"user","content":"Read it"}]}`, stream, tools))
		if res.StatusCode != 200 || !strings.Contains(got, `"name":"read"`) || !strings.Contains(got, `"finish_reason":"tool_calls"`) || strings.Contains(got, "SEAL-1") {
			t.Fatalf("stream %v: %d %s", stream, res.StatusCode, got)
		}
		if r := y.last(); r.In != 100 || r.Cached != 80 || r.Out != 9 || !r.Tools || r.Status != 200 {
			t.Errorf("logged as %+v", r)
		}
		if a := x.last(); !strings.Contains(a, `"store":false`) {
			t.Errorf("the cloud may keep the conversation: %s", a)
		}
		res, got = y.post("/v1/chat/completions", turn(stream, "m1"))
		if a := x.last(); res.StatusCode != 200 || !strings.Contains(got, "It says 7.") || !strings.Contains(a, `"encrypted_content":"SEAL-1"`) {
			t.Errorf("stream %v: its thoughts weren't handed back: %d %s for %s", stream, res.StatusCode, got, a)
		}
	}

	// Another client that knows the call's id doesn't get at them.
	_, other, err := y.g.store.AddKey("other", Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if y.send("POST", "/v1/chat/completions", turn(false, "m1"), "Authorization", "Bearer "+other); strings.Contains(x.last(), "encrypted_content\":\"") {
		t.Errorf("another client was given the thoughts: %s", x.last())
	}

	// Sealed with what the cloud no longer has: it is asked again without them, and the client never knows.
	x.mu.Lock()
	x.sealed = "SEAL-2"
	n := len(x.asked)
	x.mu.Unlock()
	res, got := y.post("/v1/chat/completions", turn(false, "m1"))
	if res.StatusCode != 200 || !strings.Contains(got, "It says 7.") || len(x.asked) != n+2 || strings.Contains(x.last(), "SEAL-1") {
		t.Errorf("%d %s after %d questions, the last %s", res.StatusCode, got, len(x.asked)-n, x.last())
	}

	// Every other way of asking.
	for _, ask := range [][3]string{
		{"/v1/messages", `{"model":"m1","max_tokens":50,"tools":[{"name":"read","input_schema":{"type":"object"}}],"messages":[{"role":"user","content":"Read it"}]}`, `"type":"tool_use"`},
		{"/v1/messages", `{"model":"m1","max_tokens":50,"stream":true,"tools":[{"name":"read","input_schema":{"type":"object"}}],"messages":[{"role":"user","content":"Read it"}]}`, "event: message_stop"},
		{"/v1/responses", `{"model":"m1","input":"Read it"}`, `"type":"function_call"`},
		{"/v1/responses", `{"model":"m1","stream":true,"input":"Read it"}`, "event: response.completed"},
		{"/api/chat", `{"model":"m1","messages":[{"role":"user","content":"Read it"}],"tools":[{"type":"function","function":{"name":"read","parameters":{"type":"object"}}}]}`, `"tool_calls"`},
	} {
		if res, got := y.post(ask[0], ask[1]); res.StatusCode != 200 || !strings.Contains(got, ask[2]) {
			t.Errorf("%s: %d %s", ask[0], res.StatusCode, got)
		}
	}
	if a := x.asked[len(x.asked)-2]; !strings.Contains(a, `"input":"Read it"`) || strings.Contains(a, "include") {
		t.Errorf("a request in its own API was changed: %s", a)
	}
	if res, got := y.post("/v1/chat/completions", `{"model":"m1","messages":[{"role":"user","content":"fall over"}]}`); res.StatusCode != 502 || !strings.Contains(got, "It fell over.") {
		t.Errorf("a failure: %d %s", res.StatusCode, got)
	}
	if res, _ := y.post("/v1/chat/completions", `{"model":"m3","messages":[{"role":"user","content":"Hi"}]}`); res.StatusCode != 200 {
		t.Errorf("m3: %d", res.StatusCode)
	}
}

func TestWhatIsRecalledHasAnEnd(t *testing.T) {
	r := newRecalls()
	big := make([]byte, mostKept/20)
	for i := range 40 {
		r.keep(fmt.Sprint(i), big)
	}
	if r.size > mostKept || r.kept("0") != nil || r.kept("39") == nil || len(r.by) != r.old.Len() {
		t.Errorf("%d bytes in %d", r.size, len(r.by))
	}
	r.keep("39", []byte("x"))
	r.keep("huge", make([]byte, mostKept/8))
	if string(r.kept("39")) != "x" || r.kept("huge") != nil {
		t.Error("the newest isn't what is kept")
	}
	for r.old.Len() > 0 {
		r.drop(r.old.Front())
	}
	if r.size != 0 || len(r.by) != 0 {
		t.Errorf("%d bytes are left of nothing", r.size)
	}
}
