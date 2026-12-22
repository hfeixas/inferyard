package gateway

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/hfeixas/inferyard/internal/detect"
)

// made is an engine whose models are for something, with the APIs it says it has.
func (y *yard) made(name, engine, kind string, apis []string, models []string, handle http.HandlerFunc) {
	y.t.Helper()
	y.shape = func(s *detect.Server) {
		s.Engine = engine
		if apis != nil {
			s.APIs = apis
		}
		for i := range s.Models {
			s.Models[i].Kind = kind
		}
	}
	y.engine(name, models, 2, handle)
	y.shape = nil
}

func body(r *http.Request) string {
	b, _ := io.ReadAll(r.Body)
	return string(b)
}

// Cohere's client asks at /v2/rerank, Jina's at /v1/rerank. vLLM, llama.cpp and Infinity answer as asked, TEI in its own way.
func TestRerank(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	var asked atomic.Value
	y.made("a", "vllm", "rerank", nil, []string{"BAAI/bge-reranker-v2-m3"}, func(w http.ResponseWriter, r *http.Request) {
		asked.Store(r.URL.Path + " " + body(r))
		fmt.Fprint(w, `{"id":"r1","model":"BAAI/bge-reranker-v2-m3","usage":{"prompt_tokens":0,"total_tokens":56},"results":[{"index":1,"relevance_score":0.99},{"index":0,"relevance_score":0.01}]}`)
	})
	y.made("b", "tei", "rerank", []string{"embeddings"}, []string{"rank"}, func(w http.ResponseWriter, r *http.Request) {
		asked.Store(r.URL.Path + " " + body(r))
		fmt.Fprint(w, `[{"index":0,"score":0.1,"text":"a snake"},{"index":2,"score":0.9,"text":"learning"},{"index":1,"score":0.2,"text":"x"}]`)
	})
	res, got := y.post("/v2/rerank", `{"model":"BAAI/bge-reranker-v2-m3","query":"q","documents":["a","b"],"top_n":2}`)
	if res.StatusCode != 200 || !strings.Contains(got, `"relevance_score":0.99`) || !strings.HasPrefix(asked.Load().(string), "/v1/rerank ") {
		t.Fatalf("%d %s; asked %s", res.StatusCode, got, asked.Load())
	}
	if r := y.last(); r.In != 56 || r.Job != "rerank" || r.Status != 200 {
		t.Errorf("logged as %+v", r)
	}
	res, got = y.post("/v1/rerank", `{"model":"rank","query":"q","documents":["a snake",{"text":"x"},"learning"],"top_n":2,"return_documents":true}`)
	var said struct {
		Results []struct {
			Index    int
			Score    float64 `json:"relevance_score"`
			Document struct{ Text string }
		}
	}
	json.Unmarshal([]byte(got), &said)
	if res.StatusCode != 200 || len(said.Results) != 2 || said.Results[0].Index != 2 || said.Results[0].Score != 0.9 || said.Results[0].Document.Text != "learning" || said.Results[1].Index != 1 {
		t.Fatalf("%d %s", res.StatusCode, got)
	}
	if a := asked.Load().(string); !strings.HasPrefix(a, "/rerank ") || !strings.Contains(a, `"texts":["a snake","x","learning"]`) || !strings.Contains(a, `"return_text":true`) {
		t.Errorf("TEI was asked %s", a)
	}
}

// A model of another kind is there, so "nothing is serving it" would be untrue. What could do the job is named.
func TestAModelForSomethingElse(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	never := func(w http.ResponseWriter, r *http.Request) { t.Error("asked for " + r.URL.Path) }
	y.made("a", "vllm", "chat", nil, []string{"big"}, func(w http.ResponseWriter, r *http.Request) { http.Error(w, `{"detail":"Not Found"}`, 404) })
	y.made("b", "tei", "embedding", []string{"embeddings"}, []string{"bge-m3"}, never)
	for _, c := range []struct{ path, model, says string }{
		{"/v1/embeddings", "big", "big is a model for chat, so it can't be used for embeddings. There is: bge-m3."},
		{"/v1/rerank", "bge-m3", "bge-m3 is a model for embeddings, so it can't be used for reranking."},
		{"/v1/messages", "bge-m3", "bge-m3 is a model for embeddings, so it can't be used for chat. There is: big."},
		{"/v1/embeddings", "auto", `\"auto\" picks among chat models. For embeddings, ask for a model by its name. There is: bge-m3.`},
	} {
		res, got := y.post(c.path, `{"model":"`+c.model+`","input":"x","messages":[{"role":"user","content":"x"}]}`)
		if res.StatusCode != 400 || !strings.Contains(got, c.says) {
			t.Errorf("%s for %s: %d %s", c.path, c.model, res.StatusCode, got)
		}
	}
	res, got := y.post("/v1/audio/speech", `{"model":"big","input":"x","voice":"alloy"}`) // it might have been able to
	if res.StatusCode != 404 || !strings.Contains(got, "big is a model for chat, so it can't be used for speech.") {
		t.Errorf("%d %s", res.StatusCode, got)
	}
}

func TestSpeechIsPassedOnAsItComes(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	sound := bytes.Repeat([]byte{0xff, 0xfb, 0, '"', '\n'}, 40000)
	next, half := make(chan bool), atomic.Bool{}
	y.made("a", "kokoro", "speech", nil, []string{"kokoro"}, func(w http.ResponseWriter, r *http.Request) {
		if b := body(r); r.URL.Path != "/v1/audio/speech" || !strings.Contains(b, `"voice":"af_heart"`) {
			t.Errorf("asked %s %s", r.URL.Path, b)
		}
		w.Header().Set("Content-Type", "audio/mpeg")
		w.Write(sound[:100])
		w.(http.Flusher).Flush()
		if half.Load() {
			panic(http.ErrAbortHandler)
		}
		<-next
		w.Write(sound[100:])
	})
	y.g.store.SetAlias(Alias{Name: "tts-1", Targets: []string{"kokoro"}})
	ask := func() *http.Response {
		req, _ := http.NewRequest("POST", y.url+"/v1/audio/speech", strings.NewReader(`{"model":"tts-1","input":"Hello there","voice":"af_heart"}`))
		req.Header.Set("Authorization", "Bearer "+y.key)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	res := ask()
	first := make([]byte, 100)
	if _, err := io.ReadFull(res.Body, first); err != nil { // before the rest is made
		t.Fatal(err)
	}
	next <- true
	rest, err := io.ReadAll(res.Body)
	if err != nil || !bytes.Equal(append(first, rest...), sound) || res.Header.Get("Content-Type") != "audio/mpeg" || res.Header.Get("X-Inferyard-Model") != "kokoro" {
		t.Fatalf("%v, %d bytes, %v", err, len(rest), res.Header)
	}
	half.Store(true)
	res = ask()
	if _, err := io.ReadAll(res.Body); err == nil {
		t.Error("half a recording passed for a whole one")
	}
	eventually(t, "the half answer is logged as failed", func() bool { r := y.last(); return r.Status == 502 && r.Job == "speech" })
}

// A form as OpenAI's Python client sends it, with a file that is no text.
func TestTranscription(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	wav := bytes.Repeat([]byte("RIFF\r\n--x\r\n\x00\xff"), 3000)
	y.made("a", "speaches", "transcription", nil, []string{"Systran/faster-whisper-small"}, func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Error(err)
			return
		}
		f, h, err := r.FormFile("file")
		if err != nil {
			t.Error(err)
			return
		}
		got, _ := io.ReadAll(f)
		if !bytes.Equal(got, wav) || h.Filename != "a \"b\".wav" || h.Header.Get("Content-Type") != "audio/wav" || r.FormValue("model") != "Systran/faster-whisper-small" || len(r.Form["timestamp_granularities[]"]) != 2 {
			t.Errorf("%d bytes, %v, %v", len(got), h.Header, r.Form)
		}
		if r.FormValue("stream") == "true" {
			sse(w, `{"type":"transcript.text.delta","delta":"Hel"}`, `{"type":"transcript.text.done","text":"Hello"}`)
			return
		}
		fmt.Fprint(w, `{"text":"Hello","usage":{"type":"duration","seconds":2}}`)
	})
	y.g.store.SetAlias(Alias{Name: "whisper-1", Targets: []string{"Systran/faster-whisper-small"}})
	form := func(stream string) (string, string) {
		var b bytes.Buffer
		m := multipart.NewWriter(&b)
		for _, f := range [][2]string{{"model", "whisper-1"}, {"stream", stream}, {"timestamp_granularities[]", "word"}, {"timestamp_granularities[]", "segment"}} {
			m.WriteField(f[0], f[1])
		}
		w, _ := m.CreatePart(textproto.MIMEHeader{"Content-Disposition": {`form-data; name="file"; filename="a \"b\".wav"`}, "Content-Type": {"audio/wav"}})
		w.Write(wav)
		m.Close()
		return b.String(), m.FormDataContentType()
	}
	sent, kind := form("false")
	if res, got := y.post("/v1/audio/transcriptions", sent, "Content-Type", kind); res.StatusCode != 200 || !strings.Contains(got, `"text":"Hello"`) {
		t.Fatalf("%d %s", res.StatusCode, got)
	}
	sent, kind = form("true")
	if res, got := y.post("/v1/audio/transcriptions", sent, "Content-Type", kind); res.StatusCode != 200 || !strings.Contains(got, "transcript.text.done") || strings.Contains(got, "stopped") {
		t.Fatalf("%d %s", res.StatusCode, got)
	}
	if r := y.last(); r.Status != 200 || r.Job != "transcription" || r.Asked != "whisper-1" {
		t.Errorf("logged as %+v", r)
	}
	if res, got := y.post("/v1/audio/transcriptions", `{"model":"whisper-1"}`); res.StatusCode != 400 || !strings.Contains(got, "isn't a form") {
		t.Errorf("%d %s", res.StatusCode, got)
	}
}

// An hour of sound or a large picture must not be counted by its bytes as if it were text.
func TestWhatMediaCosts(t *testing.T) {
	top := map[string]json.RawMessage{"model": json.RawMessage(`"whisper-1"`), "prompt": json.RawMessage(`"names: Ada"`)}
	if n := needFor("transcription", top, 16<<20); n.prompt < 5000 || n.prompt > 20000 {
		t.Errorf("16 MB of sound is about %d tokens", n.prompt)
	}
	if n := needFor("embeddings", nil, 4000); n.most() > 2000 {
		t.Errorf("embedding 4 kB may come to %d tokens", n.most())
	}
	y := newYard(t)
	y.made("cloud", "vllm", "image", nil, []string{"flux"}, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"created":1,"data":[{"b64_json":"%s"}]}`, strings.Repeat("A", 4<<20))
	})
	y.limited(Limits{Tokens: 100000})
	res, got := y.post("/v1/images/generations", `{"model":"flux","prompt":"a yard","n":2}`)
	if res.StatusCode != 200 || len(got) < 4<<20 {
		t.Fatalf("%d, %d bytes", res.StatusCode, len(got))
	}
	if r := y.last(); r.About < 3200 || r.About > 3300 || r.Cloud != r.About {
		t.Errorf("two pictures were counted as %d tokens, %d of them at a cloud", r.About, r.Cloud)
	}
}

func TestCountingTokens(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	var asked atomic.Int32
	var says atomic.Value
	says.Store("")
	y.made("a", "vllm", "chat", []string{"chat", "messages"}, []string{"counts"}, func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		b := body(r)
		says.Store(r.URL.Path + " " + b)
		fmt.Fprint(w, `{"input_tokens":1234}`)
	})
	y.made("b", "tensorfold", "chat", []string{"chat", "messages"}, []string{"doesnt"}, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/messages/count_tokens" {
			asked.Add(1)
			w.WriteHeader(404)
			return
		}
		sse(w, `{"type":"message_start","message":{"usage":{"input_tokens":1500,"output_tokens":1}}}`, `{"type":"message_stop"}`)
	})
	y.g.store.SetAlias(Alias{Name: "claude-*", Targets: []string{"counts"}})
	long := func(model string) string {
		return `{"model":"` + model + `","stream":true,"max_tokens":9,"messages":[{"role":"user","content":"` + strings.Repeat("abcd", 1000) + `"}]}`
	}
	n := func(model string) int {
		res, got := y.post("/v1/messages/count_tokens", long(model))
		var said struct {
			N int `json:"input_tokens"`
		}
		if json.Unmarshal([]byte(got), &said); res.StatusCode != 200 {
			t.Fatalf("%d %s", res.StatusCode, got)
		}
		return said.N
	}
	if got := n("claude-opus-5-6"); got != 1234 || !strings.Contains(says.Load().(string), `"model":"counts"`) || !strings.HasPrefix(says.Load().(string), "/v1/messages/count_tokens ") {
		t.Errorf("%d, asked %.200s", got, says.Load())
	}
	asked.Store(0)
	if got := n("doesnt"); got < 1000 || got > 1040 {
		t.Errorf("the first guess is %d", got)
	}
	y.post("/v1/messages", long("doesnt"))
	if got := n("doesnt"); got < 1480 || got > 1520 {
		t.Errorf("after an answer said 1500, the guess is %d", got)
	}
	if asked.Load() != 1 {
		t.Errorf("a server that can't count was asked %d times", asked.Load())
	}
	if got := n("nobody"); got < 1000 || got > 1040 {
		t.Errorf("for a model nobody has, %d", got)
	}
}

// Claude Code opens with a line for Anthropic's billing that is another one in each conversation. Only Claude's models get it.
func TestTheBillingLineIsForClaudeAlone(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	var mu sync.Mutex
	got := map[string]string{}
	hears := func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var ask struct{ Model string }
		json.Unmarshal(body, &ask)
		mu.Lock()
		got[ask.Model] = string(body)
		mu.Unlock()
		if strings.HasSuffix(r.URL.Path, "/messages") {
			io.WriteString(w, `{"type":"message","role":"assistant","content":[{"type":"text","text":"Hi"}],"stop_reason":"end_turn","usage":{"input_tokens":5,"output_tokens":1}}`)
			return
		}
		spends(5, 0, 1, 0)(w, r)
	}
	y.made("one", "vllm", "chat", []string{"chat"}, []string{"plain"}, hears)
	y.made("two", "vllm", "chat", []string{"chat", "messages"}, []string{"native"}, hears)
	y.made("three", "", "chat", []string{"messages"}, []string{"claude-opus-9"}, hears)
	for _, m := range []string{"plain", "native", "claude-opus-9"} {
		res, text := y.post("/v1/messages", `{"model":"`+m+`","max_tokens":5,"system":[{"type":"text","text":"x-anthropic-billing-header: cc_version=2.1.355.6b9;"},{"type":"text","text":"You are here"}],"messages":[{"role":"user","content":"hi"}]}`)
		if res.StatusCode != 200 {
			t.Fatalf("%s: %d %s", m, res.StatusCode, text)
		}
		mu.Lock()
		sent := got[m]
		mu.Unlock()
		if !strings.Contains(sent, "You are here") || strings.Contains(sent, "billing") != (m == "claude-opus-9") {
			t.Errorf("%s was sent %s", m, sent)
		}
	}
}
