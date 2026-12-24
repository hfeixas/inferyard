package gateway

import (
	"bytes"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Some models refuse a setting that others take: any temperature but their own, or the older name for the longest answer.
// A tool sends the same whatever model is behind the name it asks for, and can't know. So a setting that a model refuses is
// left out for that model, and remembered. Only what tunes an answer is ever left out, never what the question says, nor
// what the tool relies on in the answer.

var tunes = func() map[string]bool {
	all := map[string]bool{}
	for _, f := range strings.Fields(`temperature top_p top_k min_p typical_p repetition_penalty presence_penalty frequency_penalty seed
		reasoning_effort reasoning reasoning.effort reasoning.summary thinking output_config.effort enable_thinking
		chat_template_kwargs chat_template_kwargs.enable_thinking chat_template_kwargs.reasoning_effort verbosity text.verbosity
		parallel_tool_calls metadata store user service_tier safety_identifier prompt_cache_key prompt_cache_retention cache_salt priority`) {
		all[f] = true
	}
	return all
}()

// Two names for one thing: the one that is refused is written as the other.
var otherName = map[string]string{"max_tokens": "max_completion_tokens", "max_completion_tokens": "max_tokens"}

var refusedField = regexp.MustCompile(`(?i)^(?:unsupported|unknown) (parameter|value):? '([\w.]+)'`)

// refuses reads which setting a server doesn't take, and whether that goes for every value of it.
func refuses(status int, body []byte) (field string, always bool) {
	if status != 400 && status != 422 {
		return "", false
	}
	var said struct {
		Error struct {
			Message, Param, Code string
		}
		Detail []struct { // as pydantic has it, which many servers in Python use
			Type string
			Loc  []any
		}
	}
	json.Unmarshal(body, &said)
	for _, d := range said.Detail {
		if last := len(d.Loc) - 1; d.Type == "extra_forbidden" && last >= 0 {
			field, _ = d.Loc[last].(string)
			return field, true
		}
	}
	switch said.Error.Code {
	case "unsupported_parameter", "unknown_parameter":
		return said.Error.Param, true
	case "unsupported_value":
		return said.Error.Param, false
	}
	if m := refusedField.FindStringSubmatch(said.Error.Message); m != nil {
		return m[2], strings.EqualFold(m[1], "parameter")
	}
	return "", false
}

// without is a request with a setting left out, or under its other name, and the value it had. No body means that it can't be.
func without(body []byte, field string) (out []byte, value string) {
	other := otherName[field]
	if !tunes[field] && other == "" {
		return nil, ""
	}
	var top map[string]json.RawMessage
	if json.Unmarshal(body, &top) != nil {
		return nil, ""
	}
	in, rest, nested := strings.Cut(field, ".")
	had, ok := top[in]
	if !ok {
		return nil, ""
	}
	switch {
	case nested:
		var part map[string]json.RawMessage
		if json.Unmarshal(had, &part); part[rest] == nil {
			return nil, ""
		}
		had = part[rest]
		delete(part, rest)
		top[in], _ = json.Marshal(part)
	case other != "" && top[other] == nil:
		top[other] = had
		delete(top, in)
	default:
		delete(top, in)
	}
	var made bytes.Buffer
	e := json.NewEncoder(&made)
	e.SetEscapeHTML(false)
	if e.Encode(top) != nil {
		return nil, ""
	}
	return made.Bytes(), string(had)
}

// fussy remembers for a day what each model refused: a setting, or one value of it.
type fussy struct {
	mu sync.Mutex
	by map[string]map[string]time.Time
}

func (f *fussy) learn(model string, refused []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.by == nil {
		f.by = map[string]map[string]time.Time{}
	}
	if f.by[model] == nil {
		f.by[model] = map[string]time.Time{}
	}
	for _, r := range refused {
		if len(f.by[model]) < 100 && len(r) < 200 {
			f.by[model][r] = time.Now()
		}
	}
}

// trim takes out what the model is known to refuse, and says which settings those were.
func (f *fussy) trim(model string, body []byte, keepEffort bool) ([]byte, []string) {
	f.mu.Lock()
	var known []string
	for r, at := range f.by[model] {
		if time.Since(at) < 24*time.Hour {
			known = append(known, r)
		} else {
			delete(f.by[model], r)
		}
	}
	f.mu.Unlock()
	slices.Sort(known)
	var left []string
	for _, r := range known {
		field, value, one := strings.Cut(r, "=")
		if keepEffort && effortField(field) {
			continue
		}
		if made, had := without(body, field); made != nil && (!one || had == value) {
			body = made
			if otherName[field] == "" {
				left = append(left, field)
			}
		}
	}
	return body, left
}
