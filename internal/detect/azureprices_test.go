package detect

import (
	"encoding/json"
	"math"
	"os"
	"testing"
)

func TestAzuresNamesForPrices(t *testing.T) {
	t.Parallel()
	deep, grok, kimi, gpt := "Azure Deepseek Models", "Azure Grok Models", "Azure Kimi", "Azure OpenAI GPT5"
	var list []AzureMeter
	add := func(product, unit string, lines map[string]float64) {
		for name, n := range lines {
			list = append(list, AzureMeter{product, name, unit, n})
		}
	}
	add(deep, "1M", map[string]float64{"V4.1 Flash1017 In Glbl 1M Tokens": 0.3, "V4.1 Flash1017 Opt Glbl 1M Tokens": 1.2, "V4.1 Flash1017 cached Glbl 1M Tokens": 0.006,
		"V4.1Flash 1017 Inp DZ 1M Tokens": 0.33, "V4.1Flash 1017 Opt DZ 1M Tokens": 1.32, "V4.1 Flash Input Glbl 1M Tokens": 0.25, "V4.1 Flash Output Glbl 1M Tokens": 1.1})
	add(deep, "1K", map[string]float64{"V3.2 Inp DZ Tokens": 0.00064, "V3.2 Outp DZ Tokens": 0.00185, "V3.2 SP Inp glbl Tokens": 0.00058, "V3.2 SP Outp glbl Tokens": 0.00168, "Provisioned Throughput Units": 2})
	add(grok, "1M", map[string]float64{"4.7 Inp glbl 1M Tokens": 2, "4.7 Inp glbl L 1M Tokens": 4, "4.7 Outp glbl 1M Tokens": 6, "4.7 Outp glbl L 1M Tokens": 12, "4.7 Cached glbl 1M Tokens": 0.5, "4.7 Cached glbl L 1M Tokens": 1})
	add(kimi, "1K", map[string]float64{"K2.6 Thinking Inp glbl Tokens": 0.00095, "K2.6 Thinking Outp glbl Tokens": 0.004, "K2.6 cached glbl Tokens": 0.00016, "Model 7 Inp glbl Tokens": 0.0033, "Model 7 Outp glbl Tokens": 0.00033})
	add(kimi, "1M", map[string]float64{"Kimi 3.1 Pro Inp Glbl 1M Tokens": 2.3, "Kimi 3.1 Pro Outp Glbl 1M Tokens": 11.5, "Kimi 3.1 Pro Cached DZ 1M Tokens": 0.253})
	add("Azure Baseten Models", "1M", map[string]float64{"Kimi K3.1 Pro Inp glbl 1M Tokens": 2, "Kimi K3.1 Pro Opt glbl 1M Tokens": 10})
	add("Azure Fireworks Models", "1M", map[string]float64{"FW DS V4.1 Flash Inp - US DZ 1M Tokens": 0.45, "FW DS V4.1 Flash Opt - US DZ 1M Tokens": 1.8, "FW DS V4.1 Flash Cd Inp - US DZ 1M Tokens": 0.009,
		"Kimi K3.1 Pro Inp - Global 1M Tokens": 2.5, "Kimi K3.1 Pro Opt- Global 1M Tokens": 12.5})
	add(gpt, "1M", map[string]float64{"5.4 mini Inp Gl 1M Tokens": 0.75, "5.4 mini Opt Gl 1M Tokens": 4.5, "5.4 mini cd Inp Gl 1M Tokens": 0.075, "5.4 mini Batch Inp Gl 1M Tokens": 0.375, "5.4 mini pp Opt Gl 1M Tokens": 9,
		"6.1-sol ShortCo Inp Std Gl 1M Tokens": 2, "6.1-sol ShortCo Opt Std Gl 1M Tokens": 10, "6.1-sol ShortCo Cd Wr Std Gl 1M Tokens": 2.5, "6.1-sol ShortCo Opt Flex Gl 1M Tokens": 5})
	add("Azure OpenAI", "1K", map[string]float64{"text-embedding-3-small-glbl Tokens": 2e-05, "text-embedding-3-small-regional Tokens": 2.2e-05, "text-embedding-3-large-grader Tokens": 0.00013})
	add("Azure Mistral Models", "1K", map[string]float64{"Large 3 Inp glbl Tokens": 0.0005, "Large 3 Outp glbl Tokens": 0.0015})
	list = append(list, AzureMeter{"Azure Mistral Models", "Large 3 Outp glbl Tokens", "1K", 0.0016}) // two prices for one thing

	all, n := AzurePrices(list), func(f float64) *float64 { return &f }
	is := func(id string, want *AzurePrice) {
		t.Helper()
		got, ok := all[AzureName(id, "")]
		a, _ := json.Marshal(got)
		b, _ := json.Marshal(want)
		if ok != (want != nil) || want != nil && string(a) != string(b) {
			t.Errorf("%s has %s and not %s", id, a, b)
		}
	}
	is("DeepSeek-V4.1-Flash-1017", &AzurePrice{Rates: Rates{Read: 0.3, Written: 1.2, Cached: n(0.006)}})
	is("DeepSeek-V4.1-Flash", &AzurePrice{Rates: Rates{Read: 0.25, Written: 1.1}})
	is("DeepSeek-V3.2", &AzurePrice{Rates: Rates{Read: 0.64, Written: 1.85}, Zone: true})
	is("grok-4.7", &AzurePrice{Rates: Rates{Read: 2, Written: 6, Cached: n(0.5)}, Long: &Rates{Read: 4, Written: 12, Cached: n(1)}})
	is("Kimi-K2.6", &AzurePrice{Rates: Rates{Read: 0.95, Written: 4, Cached: n(0.16)}})
	is("Kimi-K3.1-Pro", &AzurePrice{Rates: Rates{Read: 2.3, Written: 11.5, Cached: n(0.253)}}) // the nearest there is for a cache
	is("FW-DeepSeek-V4.1-Flash", &AzurePrice{Rates: Rates{Read: 0.45, Written: 1.8, Cached: n(0.009)}, Zone: true})
	is("FW-Kimi-K3.1-Pro", &AzurePrice{Rates: Rates{Read: 2.5, Written: 12.5}})
	is("DeepSeek-V3.2-Speciale", &AzurePrice{Rates: Rates{Read: 0.58, Written: 1.68}})
	is("gpt-5.4-mini", &AzurePrice{Rates: Rates{Read: 0.75, Written: 4.5, Cached: n(0.075)}})
	is("gpt-6.1-sol", &AzurePrice{Rates: Rates{Read: 2, Written: 10, Saved: n(2.5)}})
	is("text-embedding-3-small", &AzurePrice{Rates: Rates{Read: 0.02}})
	for _, id := range []string{"FW-DeepSeek-V4.1-Flash-1017", "text-embedding-3-large", "Mistral-Large-3", "kimi-model-7", "grok-4.7-fast", "gpt-4.7", "V4.1-Flash"} {
		is(id, nil)
	}
}

// With AZURE_PRICES naming a file that has the whole list, this says what is found for the models in AZURE_MODELS.
func TestAzuresWholeList(t *testing.T) {
	data, err := os.ReadFile(os.Getenv("AZURE_PRICES"))
	if err != nil {
		t.Skip("no list")
	}
	var list []AzureMeter
	var ids []string
	names, _ := os.ReadFile(os.Getenv("AZURE_MODELS"))
	if json.Unmarshal(data, &list) != nil || json.Unmarshal(names, &ids) != nil {
		t.Fatal("they can't be read")
	}
	all := AzurePrices(list)
	for k, p := range all {
		if math.IsNaN(p.Read + p.Written) {
			t.Error(k, "is no number")
		}
	}
	for _, id := range ids {
		p, ok := all[AzureName(id, "")]
		b, _ := json.Marshal(p)
		t.Log(ok, id, string(b))
	}
}
