package gateway

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hfeixas/inferyard/internal/detect"
)

func some(n float64) *float64 { return &n }

func TestWhatARequestCosts(t *testing.T) {
	t.Parallel()
	plainly := detect.Price{Rates: detect.Rates{Read: 2, Cached: some(0.2), Written: 10}}
	long := detect.Price{Rates: detect.Rates{Read: 4, Cached: some(0.2), Saved: some(5), Written: 20}, Above: 200000, Long: &detect.Rates{Read: 8, Cached: some(0.4), Saved: some(10), Written: 30}}
	for _, c := range []struct {
		p    detect.Price
		u    amounts
		want string
	}{
		{plainly, amounts{read: 1000000}, "2"},
		{plainly, amounts{read: 1000000, cached: 900000, written: 1000}, "0.39"},
		{plainly, amounts{read: 1}, "0.000002"},
		{detect.Price{Rates: detect.Rates{Read: 2, Written: 10}}, amounts{read: 1000, cached: 500}, "0.002"}, // no price of its own for a cache
		{long, amounts{read: 200000, cached: 100000, saved: 50000, written: 1000}, "0.49"},
		{long, amounts{read: 200001, written: 0}, "1.600008"},
		{detect.Price{Each: 0.04}, amounts{read: 12}, "0.04"},
		{detect.Price{}, amounts{read: 5000, written: 900}, "0"},
	} {
		if got := costs(c.p, c.u).dollars(); got != c.want {
			t.Errorf("%+v costs %s, not %s", c.u, got, c.want)
		}
	}
	for m, want := range map[Money]string{0: "$0", 5 * dollar: "$5", 12345 * dollar: "$12,345", 1234567890: "$1.23", 12300000: "$0.012", 4200: "$0.000004", 98 * dollar / 1000: "$0.098"} {
		if m.String() != want {
			t.Errorf("%d is written %s, not %s", m, m, want)
		}
	}
	var back Money
	for _, m := range []Money{1, 34, 1600008000, 123456789012} {
		text, _ := json.Marshal(m)
		if json.Unmarshal(text, &back) != nil || back != m {
			t.Errorf("%d became %d by way of %s", m, back, text)
		}
	}
}

// costly is a yard with a cloud whose models m0 to m2 answer, each time with so many tokens.
func costly(t *testing.T, in, cached, out int, takes time.Duration) (*yard, *sky) {
	y, c := newYard(t), &sky{there: []string{"m0", "m1", "m2"}}
	answer := spends(in, cached, out, takes)
	c.first = func(w http.ResponseWriter, r *http.Request, model, body string) bool {
		if strings.Contains(body, `"content"`) {
			c.mu.Lock()
			c.wrote++
			c.mu.Unlock()
			answer(w, r)
			return true
		}
		return false
	}
	y.under(c, 3)
	return y, c
}

func (y *yard) priced(all map[string]*detect.Price) {
	y.t.Helper()
	body, _ := json.Marshal(map[string]any{"prices": all})
	if res, text := y.send("PUT", "/api/prices", string(body), y.admin()...); res.StatusCode != 204 {
		y.t.Fatalf("setting prices: %d %s", res.StatusCode, text)
	}
}

func TestCostIsTheSameWhereverItIsShown(t *testing.T) {
	t.Parallel()
	y, _ := costly(t, 10000, 4000, 500, 0)
	y.engine("studio", []string{"local"}, 1, spends(700, 0, 30, 0))
	y.priced(map[string]*detect.Price{"M0": {Rates: detect.Rates{Read: 1.25, Cached: some(0.125), Written: 10}}})
	// (6000 * 1.25 + 4000 * 0.125 + 500 * 10) / 1,000,000
	const one = 0.013
	for _, m := range []string{"m0", "m0", "m0", "m1", "local"} {
		if res, body := y.post("/v1/chat/completions", model(m)); res.StatusCode != 200 {
			t.Fatalf("%s: %d %s", m, res.StatusCode, body)
		}
	}
	id := y.g.store.Keys()[0].ID
	if u := y.settled(id); u.Money != 3*13*dollar/1000 || u.Month != u.Money {
		t.Errorf("the limits count %v today and %v this month", u.Money, u.Month)
	}
	var usage struct {
		Cost     float64
		Unpriced int
		Models   []Total
		Clients  []Total
		Series   []Stretch
		Latest   []Record
	}
	_, body := y.send("GET", "/api/usage", "", y.admin()...)
	if err := json.Unmarshal([]byte(body), &usage); err != nil {
		t.Fatal(err)
	}
	if usage.Cost != 3*one || usage.Unpriced != 1 || usage.Clients[0].Cost.dollars() != "0.039" || usage.Clients[0].Unpriced != 1 {
		t.Errorf("the page shows %v, %d without a price, and for the tool %+v", usage.Cost, usage.Unpriced, usage.Clients)
	}
	var over Money
	for _, s := range usage.Series {
		over += s.Cost
	}
	if over.dollars() != "0.039" {
		t.Errorf("over time it comes to %v", over)
	}
	_, body = y.send("GET", "/api/usage.csv", "", y.admin()...)
	rows, err := csv.NewReader(strings.NewReader(body)).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	var column []string
	for i, h := range rows[0] {
		if h == "cost in dollars" {
			for _, r := range rows[1:] {
				column = append(column, r[i])
			}
		}
	}
	if strings.Join(column, " ") != "0.013 0.013 0.013 not known 0" {
		t.Errorf("the file says %v", column)
	}
	if _, body = y.send("GET", "/metrics", "", y.admin()...); !strings.Contains(body, `inferyard_cost_dollars_total{tool="tests",model="m0",machine="proxy"} 0.039`+"\n") || strings.Contains(body, `cost_dollars_total{tool="tests",model="local"`) {
		t.Errorf("the metrics say %s", body)
	}
	if _, body = y.send("GET", "/api/conversations", "", y.admin()...); !strings.Contains(body, `"cost":0.039,"unpriced":1,`) {
		t.Errorf("the conversations say %s", body)
	}

	// Another price changes nothing about what is past, and a restart neither.
	y.priced(map[string]*detect.Price{"m0": {Rates: detect.Rates{Read: 100, Written: 100}}, "m1": {}})
	y.restart(0)
	if u, _ := y.g.gate.today(keyScope(id)); u.Money.dollars() != "0.039" || u.Month != u.Money {
		t.Errorf("after a restart the limits count %v, and %v this month", u.Money, u.Month)
	}
	if status, by, text := y.say("m1"); status != 200 {
		t.Fatal(status, by, text)
	}
	y.settled(id)
	if r := y.last(); r.Cost != 0 || r.unpriced() != 0 {
		t.Errorf("a free model: %+v", r)
	}
}

func TestDollarsCantBeSpentPastALimit(t *testing.T) {
	t.Parallel()
	y, c := costly(t, 1000, 0, 100, 30*time.Millisecond)
	y.g.gate.wait = 0
	y.priced(map[string]*detect.Price{"m0": {Rates: detect.Rates{Read: 5, Written: 50}}}) // $0.01 for each answer
	body := `{"model":"m0","max_tokens":100,"messages":[{"role":"user","content":"` + strings.Repeat("word ", 600) + `"}]}`
	id := y.limited(Limits{Money: 5 * dollar / 100})
	got, said := y.together(30, body)
	u := y.settled(id)
	if u.Money > 5*dollar/100 || got[200] == 0 || got[200]+got[429] != 30 {
		t.Errorf("30 at once spent %v of $0.05: %v %v", u.Money, got, said)
	}
	for range 10 {
		y.post("/v1/chat/completions", body)
	}
	u = y.settled(id)
	if u.Money > 5*dollar/100 || u.Money < 3*dollar/100 || c.wrote != int(u.Money/(dollar/100)) {
		t.Errorf("then one by one: spent %v of $0.05, and the cloud wrote %d answers", u.Money, c.wrote)
	}
	res, text := y.post("/v1/chat/completions", body)
	if res.StatusCode != 429 || res.Header.Get("X-Should-Retry") != "false" || !strings.Contains(text, "of its $0.05") && !strings.Contains(text, "has spent its $0.05 for today") {
		t.Errorf("what it is told: %d %s", res.StatusCode, text)
	}

	// A month's limit holds beside the day's.
	y.limited(Limits{Month: 5 * dollar / 100})
	if res, text = y.post("/v1/chat/completions", body); res.StatusCode != 429 || !strings.Contains(text, "for this month") {
		t.Errorf("the month's limit: %d %s", res.StatusCode, text)
	}
	// A model whose price nobody knows can't be held to one. A free one, or one here, needn't be.
	if res, text = y.post("/v1/chat/completions", model("m1")); res.StatusCode != 403 || !strings.Contains(text, "m1 has no price") {
		t.Errorf("without a price: %d %s", res.StatusCode, text)
	}
	y.priced(map[string]*detect.Price{"m1": {}})
	if res, text = y.post("/v1/chat/completions", model("m1")); res.StatusCode != 200 {
		t.Errorf("a free one: %d %s", res.StatusCode, text)
	}
	y.engine("studio", []string{"local"}, 1, spends(5, 0, 5, 0))
	y.g.store.SetAlias(Alias{Name: "work", Targets: []string{"m0", "m2", "local"}})
	if status, by, text := y.say("work"); status != 200 || by != "studio" {
		t.Errorf("with a choice here: %d from %s: %s", status, by, text)
	}
	y.settled(id)
	if r := y.last(); len(r.Path) != 2 || !strings.Contains(r.Path[0].What, "left for this month") && !strings.Contains(r.Path[0].What, "has spent its dollars") || !strings.Contains(r.Path[1].What, "m2 has no price") {
		t.Errorf("why it went there: %+v", r.Path)
	}
	// A dearer model is passed over while a cheaper one fits.
	y.limited(Limits{Money: 12 * dollar / 100})
	y.priced(map[string]*detect.Price{"m0": {Rates: detect.Rates{Read: 500, Written: 5000}}, "m2": {Rates: detect.Rates{Read: 0.1, Written: 0.1}}})
	if res, text = y.post("/v1/chat/completions", strings.Replace(body, "m0", "work", 1)); res.StatusCode != 200 || res.Header.Get("X-Inferyard-Model") != "m2" {
		t.Errorf("the cheaper one: %d from %s: %s", res.StatusCode, res.Header.Get("X-Inferyard-Model"), text)
	}
	if err := y.g.store.SetLimits("machine studio", Rule{Limits: Limits{Money: dollar}}); err == nil {
		t.Error("a machine took a limit in dollars that nothing would hold it to")
	}
}

func TestOneCloudModelsDollars(t *testing.T) {
	t.Parallel()
	y, c := costly(t, 1000, 0, 100, 30*time.Millisecond)
	y.g.gate.wait = 0
	y.priced(map[string]*detect.Price{"m0": {Rates: detect.Rates{Read: 5, Written: 50}}, "m2": {Rates: detect.Rates{Read: 0.1, Written: 0.1}}}) // m0: $0.01 for each answer
	y.rule("model m0", Limits{Money: 5 * dollar / 100})
	id := y.g.store.Keys()[0].ID
	body := `{"model":"work","max_tokens":100,"messages":[{"role":"user","content":"` + strings.Repeat("word ", 600) + `"}]}`
	spent := func() Money { y.settled(id); u, _ := y.g.gate.today("model m0"); return u.Money }

	// Whatever comes at once, the next choice takes what doesn't fit, and nobody is refused.
	y.g.store.SetAlias(Alias{Name: "work", Targets: []string{"m0", "m2"}})
	if got, said := y.together(30, body); got[200] != 30 {
		t.Errorf("30 at once: %v %v", got, said)
	}
	for range 6 {
		y.post("/v1/chat/completions", body)
	}
	if got := spent(); got > 5*dollar/100 || got < 3*dollar/100 || c.wrote != 36 {
		t.Errorf("m0 spent %v of its $0.05, and the cloud wrote %d of 36 answers", got, c.wrote)
	}
	if res, _ := y.post("/v1/chat/completions", body); res.Header.Get("X-Inferyard-Model") != "m2" {
		t.Error("m0 is still asked")
	}
	y.settled(id)
	if r := y.last(); len(r.Path) != 1 || r.Path[0].Model != "m0" || !strings.Contains(r.Path[0].What, "m0 has") {
		t.Errorf("why it went on: %+v", r.Path)
	}
	if near := y.g.tight(); len(near) != 1 || near[0].Of != "model m0" || near[0].Limit != "money" || near[0].State != limitFull || !strings.Contains(near[0].Text, "Requests that could go past that are sent to the next choice.") {
		t.Errorf("what the owner is told with too little left: %+v", near)
	}

	// Asked for by its own name there is no other choice, and the tool is told why.
	res, text := y.post("/v1/chat/completions", strings.Replace(body, "work", "m0", 1))
	if res.StatusCode != 429 || res.Header.Get("X-Should-Retry") != "false" || !strings.Contains(text, "m0 has") || !strings.Contains(text, "$0.05") {
		t.Errorf("what it is told: %d %s", res.StatusCode, text)
	}
	y.rule("model m0", Limits{Money: spent()})
	if near := y.g.tight(); len(near) != 1 || near[0].State != limitFull || !strings.Contains(near[0].Text, "New requests go to the next choice.") {
		t.Errorf("and with nothing left: %+v", near)
	}
	y.rule("model m0", Limits{Month: dollar / 100}) // a month's limit, spent long ago
	if res, text = y.post("/v1/chat/completions", strings.Replace(body, "work", "m0", 1)); res.StatusCode != 429 || !strings.Contains(text, "has spent its $0.01 for this month") {
		t.Errorf("the month's limit: %d %s", res.StatusCode, text)
	}
	names, _ := y.g.names()
	if n := names[0]; n.State != nameFallback || n.Model != "m2" || n.Why != "m0 has spent its dollars for this month." {
		t.Errorf("what is said about the name: %+v", n)
	}

	// The same model on a machine of your own costs nothing, so the limit isn't about it.
	y.engine("studio", []string{"m0"}, 1, spends(5, 0, 5, 0))
	if status, by, text := y.say("m0"); status != 200 || by != "studio" {
		t.Errorf("on a machine here: %d from %s: %s", status, by, text)
	}
	// Without a price nothing can be held to it.
	y.rule("model m1", Limits{Money: dollar})
	if res, text = y.post("/v1/chat/completions", model("m1")); res.StatusCode != 403 || !strings.Contains(text, "m1 has no price") {
		t.Errorf("without a price: %d %s", res.StatusCode, text)
	}
	_, text = y.send("GET", "/api/limits", "", y.admin()...)
	var board struct{ Models []Row }
	json.Unmarshal([]byte(text), &board)
	said := map[string][2]bool{}
	for _, r := range board.Models {
		said[r.ID] = [2]bool{r.Paid, r.Unpriced}
	}
	if fmt.Sprint(said) != "map[model m0:[true false] model m1:[true true] model m2:[true false]]" {
		t.Errorf("the board says %v", said)
	}
}

func TestTheMonthGoesOnAndEnds(t *testing.T) {
	t.Parallel()
	now := time.Date(2027, 3, 31, 12, 0, 0, 0, time.Local)
	g := newGate()
	g.now = func() time.Time { return now }
	for _, r := range []struct {
		at   time.Time
		cost Money
	}{{now.AddDate(0, 0, -60), 100 * dollar}, {time.Date(2027, 2, 27, 1, 0, 0, 0, time.Local), 3 * dollar}, {time.Date(2027, 3, 2, 1, 0, 0, 0, time.Local), 4 * dollar}, {now.Add(-time.Hour), dollar}} {
		g.remember(Record{At: r.at, Key: "k", Status: 200, Cost: r.cost, Cloud: 5, Priced: true})
	}
	if u, _ := g.today(keyScope("k")); u.Month != 5*dollar || u.LastMonth != 3*dollar || u.Money != dollar || u.Requests != 1 {
		t.Errorf("on the last of March: %+v", u)
	}
	now = now.Add(13 * time.Hour)
	if u, _ := g.today(keyScope("k")); u.Month != 0 || u.LastMonth != 5*dollar || u.Money != 0 || u.BusiestMoney != dollar {
		t.Errorf("on the first of April: %+v", u)
	}
	if got := until(now, endOfMonth(now)); got != "It starts again on 1 May." {
		t.Error(got)
	}
}

func TestACloudsOwnPrices(t *testing.T) {
	t.Parallel()
	list := `{"data":[
	 {"id":"maker/big-4.5","is_open_weight":false,"pricing":{"prompt":"0.000004","completion":"0.00002","input_cache_read":"0.0000002","input_cache_write":"0.000005","overrides":[{"min_prompt_tokens":272000,"prompt":"0.000008","completion":"0.00003"},{"utc_start":100,"utc_days":[1,2],"prompt":"0","completion":"0"}]}},
	 {"id":"maker/big-4.5:batch","is_open_weight":false,"pricing":{"prompt":"0.000002","completion":"0.00001"}},
	 {"id":"maker/open-1","is_open_weight":true,"pricing":{"prompt":"0.0000001","completion":"0.0000001"}},
	 {"id":"router/auto","is_open_weight":false,"pricing":{"prompt":"-1","completion":"-1"}},
	 {"id":"maker/stranger","is_open_weight":"yes","pricing":{"prompt":"0.1","completion":"0.1","overrides":"none"}},
	 {"id":"maker/odd","is_open_weight":false,"pricing":{"prompt":"free","completion":[]}},
	 {"id":"one/same","is_open_weight":false,"pricing":{"prompt":"0.000001","completion":"0.000001"}},
	 {"id":"two/same","is_open_weight":false,"pricing":{"prompt":"0.000003","completion":"0.000001"}},
	 {"id":"maker/none","is_open_weight":false}]}`
	y := newYard(t)
	public := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" || r.Header.Get("Authorization") != "" {
			t.Errorf("it was told %v %v", r.URL, r.Header)
		}
		fmt.Fprint(w, list)
	}))
	t.Cleanup(public.Close)
	y.g.publicList = public.URL
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"Hi"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1000,"completion_tokens":1000,"cost":0.0123}}`)
	}))
	t.Cleanup(cloud.Close)
	at, _ := strconv.Atoi(cloud.URL[strings.LastIndexByte(cloud.URL, ':')+1:])
	y.g.store.Share(place("proxy", at), true)
	y.shape = func(s *detect.Server) {
		*s = detect.Server{Port: at, State: detect.Ready, Base: cloud.URL, APIs: []string{"chat"}, Cloud: true}
		for _, id := range []string{"Big-4-5-2027-01-31", "open-1", "same", "auto", "odd", "none"} {
			s.Models = append(s.Models, detect.Model{ID: id, Loaded: true, Kind: "chat"})
		}
		s.Models = append(s.Models, detect.Model{ID: "listed", Loaded: true, Kind: "chat", Price: &detect.Price{Rates: detect.Rates{Read: 3, Written: 3}}})
	}
	y.engine("proxy", nil, 0, nil)
	y.shape = nil
	res, body := y.send("POST", "/api/prices/public", "", y.admin()...)
	var got struct{ Prices map[string]detect.Price }
	json.Unmarshal([]byte(body), &got)
	p := got.Prices["Big-4-5-2027-01-31"]
	if res.StatusCode != 200 || len(got.Prices) != 1 || p.Read != 4 || *p.Cached != 0.2 || *p.Saved != 5 || p.Written != 20 || p.Above != 272000 || p.Long.Read != 8 || p.Long.Cached != nil {
		t.Errorf("found %d %s", res.StatusCode, body)
	}
	if res, _ = y.send("POST", "/api/prices/public", ""); res.StatusCode != 401 && res.StatusCode != 403 {
		t.Error("anyone may have the gateway look things up:", res.StatusCode)
	}
	// What the cloud says an answer cost is believed over any price.
	if status, _, text := y.say("listed"); status != 200 {
		t.Fatal(text)
	}
	y.settled(y.g.store.Keys()[0].ID)
	if r := y.last(); r.Cost.dollars() != "0.0123" || !r.Priced {
		t.Errorf("it cost %v", r.Cost)
	}
	_, body = y.send("GET", "/api/prices", "", y.admin()...)
	var all struct{ Models []PriceView }
	json.Unmarshal([]byte(body), &all)
	if len(all.Models) != 7 || all.Models[0].ID != "listed" || all.Models[0].Asked != 1 || all.Models[0].Listed.Read != 3 {
		t.Errorf("the list: %s", body)
	}
	for _, bad := range []string{`{"prices":{"x":{"read":-1,"written":1}}}`, `{"prices":{"":{"read":1,"written":1}}}`, `{"prices":{"x":{"read":1,"written":1,"above":5}}}`} {
		if res, _ := y.send("PUT", "/api/prices", bad, y.admin()...); res.StatusCode == 204 {
			t.Errorf("took %s", bad)
		}
	}
}

func TestAClientThatLeavesPaysForWhatItAsked(t *testing.T) {
	t.Parallel()
	y, _ := costly(t, 1000, 0, 100, 3*time.Second)
	y.priced(map[string]*detect.Price{"m0": {Rates: detect.Rates{Read: 5, Written: 50}}})
	req, _ := http.NewRequest("POST", y.url+"/v1/chat/completions", strings.NewReader(`{"model":"m0","messages":[{"role":"user","content":"`+strings.Repeat("word ", 4000)+`"}]}`))
	req.Header.Set("Authorization", "Bearer "+y.key)
	(&http.Client{Timeout: 400 * time.Millisecond}).Do(req)
	within(t, 2*time.Second, "it was never counted", func() bool {
		l := y.g.ledger.latest(1, func(Record) bool { return true })
		return len(l) == 1 && l[0].Status == 499
	})
	y.settled(y.g.store.Keys()[0].ID)
	if r := y.last(); r.Cost < dollar/100 || r.Cost > 6*dollar/100 || !r.Priced {
		t.Errorf("it cost %v: %+v", r.Cost, r)
	}
}

// Azure's own list goes before what the makers ask, but doesn't say from which length a prompt is long. It comes in pages,
// is busy at times, and must not send the gateway elsewhere.
func TestAzuresOwnPrices(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	makers := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":[{"id":"o/gpt-6-luna","is_open_weight":false,"pricing":{"prompt":"0.0000002","completion":"0.000001","overrides":[{"min_prompt_tokens":272000,"prompt":"0.0000004","completion":"0.000002"}]}},
		 {"id":"o/gpt-chat-latest","is_open_weight":false,"pricing":{"prompt":"0.000001","completion":"0.000001"}}]}`)
	}))
	t.Cleanup(makers.Close)
	line := func(product, name string, n float64) string {
		return fmt.Sprintf(`{"productName":%q,"meterName":%q,"unitOfMeasure":"1M","retailPrice":%v}`, product, name, n)
	}
	var asked atomic.Int32
	var next string
	azure := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case asked.Add(1) == 1:
			w.WriteHeader(429)
		case r.URL.Path == "/2":
			fmt.Fprintf(w, `{"Items":[%s,%s,%s],"NextPageLink":null}`, line("Azure Deepseek Models", "V4.1 Flash Output Glbl 1M Tokens", 1.2), line("Azure Grok Models", "4.7 Inp DZ 1M Tokens", 2.2), line("Azure Grok Models", "4.7 Outp DZ 1M Tokens", 6.6))
		default:
			fmt.Fprintf(w, `{"Items":[%s,%s,%s,%s,%s,%s,%s,%s,%s],"NextPageLink":%q}`, line("Azure Deepseek Models", "V4.1 Flash Input Glbl 1M Tokens", 0.3),
				line("Azure OpenAI GPT6", "6-luna ShortCo Inp Std Gl 1M Tokens", 0.1), line("Azure OpenAI GPT6", "6-luna ShortCo Opt Std Gl 1M Tokens", 0.5), line("Azure OpenAI GPT6", "6-luna LongCo Inp Std Gl 1M Tokens", 0.2), line("Azure OpenAI GPT6", "6-luna LongCo Opt Std Gl 1M Tokens", 0.75),
				line("Azure Grok Models", "4.6 Inp glbl 1M Tokens", 2), line("Azure Grok Models", "4.6 Outp glbl 1M Tokens", 6), line("Azure Grok Models", "4.6 Inp glbl L 1M Tokens", 4), line("Azure Grok Models", "4.6 Outp glbl L 1M Tokens", 12), next)
		}
	}))
	t.Cleanup(azure.Close)
	next = azure.URL + "/2"
	y.g.publicList, y.g.azureList = makers.URL, azure.URL+"/1"
	at, _ := strconv.Atoi(azure.URL[strings.LastIndexByte(azure.URL, ':')+1:])
	y.g.store.Share(place("proxy", at), true)
	y.shape = func(s *detect.Server) {
		*s = detect.Server{Port: at, State: detect.Ready, Engine: "azure", Base: azure.URL, APIs: []string{"chat"}, Cloud: true}
		for _, id := range []string{"DeepSeek-V4.1-Flash", "gpt-6-luna", "gpt-chat-latest", "grok-4.6", "grok-4.7", "mystery"} {
			s.Models = append(s.Models, detect.Model{ID: id, Loaded: true, Kind: "chat"})
		}
	}
	y.engine("proxy", nil, 0, nil)
	y.shape = nil
	look := func() (got struct {
		Prices  map[string]detect.Price
		From    map[string]string
		Missing []string
	}) {
		t.Helper()
		res, body := y.send("POST", "/api/prices/public", "", y.admin()...)
		if json.Unmarshal([]byte(body), &got); res.StatusCode != 200 {
			t.Errorf("%d %s", res.StatusCode, body)
		}
		return got
	}
	got := look()
	if p := got.Prices["DeepSeek-V4.1-Flash"]; p.Read != 0.3 || p.Written != 1.2 || got.From["DeepSeek-V4.1-Flash"] != "Azure" {
		t.Errorf("DeepSeek costs %+v, says %q", p, got.From["DeepSeek-V4.1-Flash"])
	}
	if p := got.Prices["gpt-6-luna"]; p.Read != 0.1 || p.Above != 272000 || p.Long == nil || p.Long.Written != 0.75 || got.From["gpt-6-luna"] != "Azure" {
		t.Errorf("luna costs %+v, says %q", p, got.From["gpt-6-luna"])
	}
	if p := got.Prices["grok-4.7"]; p.Read != 2.2 || got.From["grok-4.7"] != "Azure, for a data zone" {
		t.Errorf("grok-4.7 costs %+v, says %q", p, got.From["grok-4.7"])
	}
	if _, ok := got.Prices["grok-4.6"]; ok || len(got.Prices) != 4 || got.From["gpt-chat-latest"] != "openrouter.ai" || len(got.Missing) != 0 {
		t.Errorf("found %+v", got)
	}
	// Half a list is none, and the other one still counts.
	next = strings.Replace(azure.URL, "127.0.0.1", "localhost", 1) + "/2"
	before := asked.Load()
	if got = look(); len(got.Prices) != 2 || got.From["gpt-6-luna"] != "openrouter.ai" || len(got.Missing) != 1 || !strings.Contains(got.Missing[0], "Azure") {
		t.Errorf("without Azure's list it found %+v", got)
	}
	if n := asked.Load() - before; n != 1 {
		t.Errorf("it went where the list sent it: %d requests", n)
	}
}
