package gateway

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/hfeixas/inferyard/internal/translate"
)

// Auto is the name to ask for when the gateway should pick the model. "auto:code" and the like say what for.
const Auto = "auto"

// Kinds of work auto tells apart, in the order the page shows them.
var Kinds = []string{"code", "reasoning", "vision", "quick", "chat"}

// autoKind reads auto and auto:kind. kind is empty when the request itself should say.
func autoKind(name string) (kind string, is bool) {
	base, kind, _ := strings.Cut(strings.ToLower(name), ":")
	return kind, base == Auto && (kind == "" || slices.Contains(Kinds, kind))
}

// need is what a request asks of a model, read from its shape. Fixed rules decide, not another model: that adds no
// wait, and the same request always gets the same answer.
type need struct {
	kind   string
	why    string
	images bool
	tools  bool
	effort translate.Effort
	tokens int // about how many it takes, its answer included
	prompt int // those of the prompt alone
	answer int // the most its answer may have, when it says
}

// most is what a request could come to: a prompt of code or Chinese has more tokens than its length suggests, and one that
// sets no end to its answer may get a long one.
func (n need) most() int { return n.prompt*3/2 + n.answered() }

// answered is how long the answer may get.
func (n need) answered() int {
	if n.answer <= 0 {
		return 8192
	}
	return n.answer
}

var (
	hasImage = regexp.MustCompile(`"type"\s*:\s*"(?:image|image_url|input_image)"`)
	toolName = regexp.MustCompile(`"name"\s*:\s*"([^"]{1,64})"`)
	codeTool = regexp.MustCompile(`(?i)^(?:.*__)?(?:bash|shell|local_shell|exec|exec_command|execute_command|terminal|run_terminal_cmd|run_command|run_shell_command|edit|multiedit|edit_file|write|write_file|create_file|read|read_file|view|apply_patch|str_replace.*|text_editor.*|search_replace|replace_in_file|grep|grep_search|glob|codebase_search|notebookedit)$`)
	codeText = regexp.MustCompile("(?i)```|\\b(?:refactor|stack ?trace|traceback|compil(?:e|er|ation)|unit tests?|regex|sql query|segfault|null pointer|type ?error|syntax ?error|pull request|git (?:diff|rebase|merge)|dockerfile|kubernetes|npm|pytest|codebase|source code)\\b|\\b(?:write|fix|debug|implement|review|optimi[sz]e|explain)\\b[^.?!\\n]{0,60}\\b(?:function|script|program|class|method|code|query|component|endpoint|bug|test|algorithm|parser)\\b|\\b[\\w/-]+\\.(?:go|py|ts|tsx|js|jsx|rs|java|c|cpp|h|rb|swift|kt|sh|sql|css|yaml|toml)\\b")
	hardText = regexp.MustCompile(`(?i)\b(?:prove|proof|theorem|derive|integral|probability that|step by step|think (?:hard|carefully)|puzzle|riddle|how many ways|solve for|logic problem|trade-?offs?|root cause)\b`)
	smallJob = regexp.MustCompile(`(?i)\b(?:title|headline|label|classif(?:y|ier)|categor(?:y|ize)|one word|yes or no|true or false|json only|keywords?|tags?|topic|translate|rephrase|summar(?:y|ize|ise) .{0,30}(?:sentence|words|line))\b`)
)

// needOf reads a request.
func needOf(top map[string]json.RawMessage, size int) need {
	messages := top["messages"]
	if len(messages) == 0 {
		messages = top["input"]
	}
	n := need{images: hasImage.Match(messages), effort: translate.ReadEffort(top)}
	text := size
	if n.images { // a picture costs its size on screen, not its bytes
		for rest := messages; ; n.tokens += 1600 {
			i := hasImage.FindIndex(rest)
			if i == nil {
				break
			}
			rest = rest[i[1]:]
			text -= longest(rest[:min(len(rest), 64<<20)])
		}
	}
	n.tokens += text / 4
	limit := 0
	for _, k := range []string{"max_tokens", "max_completion_tokens", "max_output_tokens"} {
		if v := top[k]; len(v) > 0 {
			limit, _ = strconv.Atoi(string(v))
		}
	}
	prompt := n.tokens
	n.prompt, n.answer = prompt, limit
	n.tokens += min(limit, 8192) // tools ask for far more than they use

	var coding string
	if tools := top["tools"]; len(tools) > 4 {
		n.tools = true
		for _, m := range toolName.FindAllSubmatch(tools, 200) {
			if codeTool.Match(m[1]) {
				coding = string(m[1])
				break
			}
		}
		if coding == "" && bytes.Contains(tools, []byte(`"local_shell"`)) {
			coding = "local_shell"
		}
	}
	system, last := words(top, messages)
	switch {
	case n.images:
		n.kind, n.why = "vision", "it has an image"
	case coding != "":
		n.kind, n.why = "code", "it brings a coding tool, "+coding
	case translate.EffortRank(n.effort.Tier()) >= translate.EffortRank("high"):
		n.kind, n.why = "reasoning", "it asks for a lot of thinking"
	case limit > 0 && limit <= 300 && prompt < 6000 && !n.tools:
		n.kind, n.why = "quick", fmt.Sprintf("it wants at most %d tokens", limit)
	case !n.tools && prompt < 4000 && smallJob.MatchString(system):
		n.kind, n.why = "quick", "it is a small job, by its instructions"
	case codeText.MatchString(last):
		n.kind, n.why = "code", "it talks about code"
	case hardText.MatchString(last):
		n.kind, n.why = "reasoning", "it is a problem to work out"
	case !n.tools && prompt < 4000 && smallJob.MatchString(last[:min(len(last), 300)]):
		n.kind, n.why = "quick", "it is a small job"
	default:
		n.kind, n.why = "chat", "nothing says otherwise"
	}
	return n
}

// longest is the length of the first long unbroken string in a piece of JSON: a picture's data, or 0.
func longest(data []byte) int {
	for {
		i := bytes.IndexByte(data, '"')
		if i < 0 || hasNext(data[:i]) {
			return 0
		}
		data = data[i+1:]
		j := bytes.IndexByte(data, '"')
		if j < 0 {
			return 0
		}
		if j > 2000 {
			return j
		}
		data = data[j+1:]
	}
}

// hasNext says that this part of the message is over.
func hasNext(between []byte) bool { return bytes.Contains(between, []byte("},{")) }

// words are the start of a request's instructions, and the last thing a person said in it.
func words(top map[string]json.RawMessage, messages json.RawMessage) (system, last string) {
	system = textOf(first2(top["system"], top["instructions"]), 1500)
	if len(messages) == 0 {
		return system, textOf(top["prompt"], 6000)
	}
	if messages[0] == '"' { // Responses takes plain words too
		return system, textOf(messages, 6000)
	}
	type message struct {
		Role    string
		Type    string
		Content json.RawMessage
	}
	var all []json.RawMessage
	json.Unmarshal(messages, &all)
	for i := len(all) - 1; i >= 0 && last == ""; i-- {
		var m message
		if json.Unmarshal(all[i], &m) == nil && m.Role == "user" {
			last = textOf(m.Content, 6000)
		}
	}
	if system == "" && len(all) > 1 {
		var m message
		if json.Unmarshal(all[0], &m) == nil && (m.Role == "system" || m.Role == "developer") {
			system = textOf(m.Content, 1500)
		}
	}
	return system, last
}

func first2(a, b json.RawMessage) json.RawMessage {
	if len(a) > 0 {
		return a
	}
	return b
}

// textOf is the text of a message's content, a string or parts, up to a length.
func textOf(content json.RawMessage, most int) string {
	var s string
	if len(content) == 0 {
		return ""
	}
	if content[0] == '"' {
		json.Unmarshal(content, &s)
	} else {
		var parts []struct{ Type, Text string }
		json.Unmarshal(content, &parts)
		for _, p := range parts {
			if p.Text != "" && !strings.HasPrefix(p.Text, "<system-reminder>") && len(s) < most {
				s += p.Text + "\n"
			}
		}
	}
	return s[:min(len(s), most)]
}

var (
	sizeName = regexp.MustCompile(`(?i)(?:^|[-_ .:/])(?:(\d+)x)?(\d+(?:\.\d+)?)b(?:[-_ .:/]|$)`)
	bigName  = regexp.MustCompile(`(?i)deepseek[-_]?v\d|deepseek-r1$|kimi|glm-?[4-9]|minimax|mistral-large|qwen[\d.]*-max|gpt-oss-120|claude|gpt-[5-9]|gemini.*pro`)
	tinyName = regexp.MustCompile(`(?i)\b(?:nano|tiny|mini|small|haiku|lite)\b`)
	forWork  = map[string]*regexp.Regexp{
		"code":      regexp.MustCompile(`(?i)code|coder|devstral|starcoder|codestral`),
		"reasoning": regexp.MustCompile(`(?i)\br1\b|think|reason|qwq|magistral`),
		"vision":    regexp.MustCompile(`(?i)[-_.\d]vl\b|vision|llava|pixtral|omni|internvl|minicpm-v|moondream`),
	}
)

// sizeOf guesses how large a model is, in billions of weights, from its name.
func sizeOf(id string) float64 {
	if m := sizeName.FindStringSubmatch(id); m != nil {
		n, _ := strconv.ParseFloat(m[2], 64)
		if by, _ := strconv.ParseFloat(m[1], 64); by > 0 {
			n *= by
		}
		return n
	}
	switch {
	case bigName.MatchString(id):
		return 300
	case tinyName.MatchString(id):
		return 8
	}
	return 30
}

func sees(b backend) bool {
	return b.model.Vision || !b.model.VisionKnown && forWork["vision"].MatchString(b.model.ID)
}

// cant says why a model can't take a request at all; "" when it can, as far as anyone knows.
func (n need) cant(b backend) string {
	switch {
	case b.model.Context > 0 && (n.tokens > b.model.Context || n.answer > b.model.Context-n.prompt):
		return "has room for " + short(b.model.Context) + " tokens"
	case b.model.Output > 0 && n.answer > b.model.Output:
		return "can write at most " + short(b.model.Output) + " tokens"
	case n.tools && b.model.ToolSupport != nil && !*b.model.ToolSupport:
		return "can't call tools"
	case !b.accepts(n.effort):
		return "can't use the requested reasoning effort"
	case n.images && !sees(b):
		return "can't read images"
	}
	return ""
}

func short(n int) string {
	switch {
	case n >= 1_000_000:
		return strconv.FormatFloat(math.Round(float64(n)/1e5)/10, 'f', -1, 64) + "M"
	case n >= 1000:
		return strconv.Itoa(n/1000) + "K"
	}
	return strconv.Itoa(n)
}

// rank is where a backend sits in the user's choices; smaller is tried sooner, -1 is automatic.
func (b backend) rank(chosen []string) int {
	for i, target := range chosen {
		target = strings.TrimSpace(target)
		if target != "" && (strings.EqualFold(b.model.ID, target) || strings.EqualFold(b.name+"/"+b.model.ID, target) || strings.EqualFold(b.name, target)) {
			return i
		}
	}
	return -1
}

// pick orders the models for a request, the best first. chosen is what the user said this kind of work should go to,
// in order; each may be a model, a machine, or a machine's model, and may be at a cloud. Auto never sends anything to a
// cloud by itself.
func (f *fleet) pick(all []backend, n need, chosen ...string) []backend {
	type ranked struct {
		b     backend
		rank  int
		fits  bool // made for this work, by its name
		size  float64
		write float64
		tools bool
	}
	var out []ranked
	best := 0.0
	for _, b := range all {
		rank := b.rank(chosen)
		if b.model.Kind != "chat" || (b.server.Cloud && rank < 0) {
			continue
		}
		check := n
		if rank >= 0 && !b.model.VisionKnown {
			check.images = false // a chosen server may see images even if it doesn't say
		}
		if check.cant(b) != "" {
			continue
		}
		b.auto = true
		b.autoKind = n.kind
		r := ranked{b: b, rank: rank, size: sizeOf(b.model.ID), tools: !n.tools || b.model.ToolSupport != nil}
		if n.kind == "quick" {
			r.write = f.speeds(b.place, b.model.ID).Write
		}
		if w := forWork[n.kind]; w != nil {
			r.fits = w.MatchString(b.model.ID)
		}
		best = max(best, r.size)
		out = append(out, r)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		switch {
		case a.b.atCapacity() != b.b.atCapacity():
			return !a.b.atCapacity()
		case a.rank != b.rank:
			if a.rank < 0 {
				return false
			}
			if b.rank < 0 {
				return true
			}
			return a.rank < b.rank
		case n.effort.Level != "" && (a.b.model.Reasoning == nil) != (b.b.model.Reasoning == nil):
			return a.b.model.Reasoning != nil
		case a.b.model.Loaded != b.b.model.Loaded:
			return a.b.model.Loaded
		}
		if n.kind == "quick" {
			switch {
			case a.b.full() != b.b.full():
				return !a.b.full()
			case a.write != b.write && a.write > 0 && b.write > 0:
				return a.write > b.write
			}
			return a.size < b.size
		}
		// Much smaller is much weaker: better to wait for a big one than to hand its work to a small one that is free.
		big := func(r ranked) bool { return r.size*3 >= best }
		switch {
		case a.fits != b.fits:
			return a.fits
		case big(a) != big(b):
			return big(a)
		case a.b.full() != b.b.full():
			return !a.b.full()
		case a.tools != b.tools:
			return a.tools
		case a.size != b.size:
			return a.size > b.size
		}
		return a.b.pressure() < b.b.pressure()
	})
	order := make([]backend, len(out))
	for i, r := range out {
		order[i] = r.b
	}
	return order
}

// noneFor says why auto has nowhere to send a request.
func (n need) noneFor(all []backend) string {
	most := 0
	seen := false
	for _, b := range all {
		if b.model.Kind == "chat" && !b.server.Cloud {
			most, seen = max(most, b.model.Context), seen || sees(b)
		}
	}
	switch {
	case most == 0 && len(all) == 0:
		return "No machine is offering a model right now."
	case n.images && !seen:
		return "The request has an image, and no model running now can read one."
	case most > 0 && n.tokens > most:
		return fmt.Sprintf("The request needs about %s tokens, and the most any model running now can take is %s.", short(n.tokens), short(most))
	case n.effort.Tier() == "none":
		return "No available model can answer this request with thinking off."
	case n.effort.Tier() != "":
		return "No available model can answer this request with the requested reasoning effort."
	case n.tools:
		return "No available model can answer this request with tools."
	}
	return "No model running now can take this request."
}
