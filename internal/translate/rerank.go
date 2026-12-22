package translate

import (
	"encoding/json"
	"errors"
	"sort"
)

// TEIPath is where Hugging Face's TEI reranks. Its requests and answers are its own. Everyone else has Jina's.
const TEIPath = "/rerank"

type rerank struct {
	Query     string            `json:"query"`
	Documents []json.RawMessage `json:"documents"`
	Top       int               `json:"top_n"`
	Return    bool              `json:"return_documents"`
	Raw       bool              `json:"raw_scores"`
}

// ToTEI turns a request to rerank into TEI's.
func ToTEI(body []byte) ([]byte, error) {
	var r rerank
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, err
	}
	texts := make([]string, len(r.Documents))
	for i, d := range r.Documents {
		var with struct{ Text *string }
		if json.Unmarshal(d, &texts[i]) != nil {
			if json.Unmarshal(d, &with) != nil || with.Text == nil {
				return nil, errors.New("TEI ranks only text, and a document has none")
			}
			texts[i] = *with.Text
		}
	}
	out := obj{"query": r.Query, "texts": texts, "return_text": r.Return}
	if r.Raw {
		out["raw_scores"] = true
	}
	return encode(out), nil
}

// FromTEI turns TEI's answer into the one the client's request asked for.
func FromTEI(answer, request []byte, model string) ([]byte, error) {
	var r rerank
	json.Unmarshal(request, &r)
	var ranks []struct {
		Index int     `json:"index"`
		Score float64 `json:"score"`
		Text  *string `json:"text"`
	}
	if err := json.Unmarshal(answer, &ranks); err != nil {
		return nil, err
	}
	sort.SliceStable(ranks, func(i, j int) bool { return ranks[i].Score > ranks[j].Score })
	if r.Top > 0 && len(ranks) > r.Top {
		ranks = ranks[:r.Top]
	}
	results := make([]obj, len(ranks))
	for i, k := range ranks {
		results[i] = obj{"index": k.Index, "relevance_score": k.Score}
		if k.Text != nil {
			results[i]["document"] = obj{"text": *k.Text}
		}
	}
	return encode(obj{"object": "list", "model": model, "results": results}), nil
}
