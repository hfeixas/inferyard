package detect

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Provider is a cloud that a gateway asks itself, with a key, instead of through a proxy on some machine.
type Provider struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Base is where its addresses begin. Missing: each customer has one of their own.
	Base string `json:"base,omitempty"`
	// Keys is the page on which it gives them out.
	Keys string `json:"keys,omitempty"`
	// Whole: everything on its list can be asked for. Others also list what an account can't use, or not in chat.
	Whole bool `json:"-"`
	apis  []string
}

// Providers, the way each answered on 2026-12-22. Another one that speaks OpenAI's format or Claude's goes under "other".
var Providers = []Provider{
	{ID: "openai", Name: "OpenAI", Base: "https://api.openai.com/v1", Keys: "https://platform.openai.com/api-keys", apis: []string{"chat", "responses", "embeddings"}},
	{ID: "anthropic", Name: "Anthropic", Base: "https://api.anthropic.com/v1", Keys: "https://platform.claude.com/settings/keys", apis: []string{"messages"}, Whole: true},
	{ID: "openrouter", Name: "OpenRouter", Base: "https://openrouter.ai/api/v1", Keys: "https://openrouter.ai/settings/keys", apis: []string{"chat", "messages", "embeddings"}, Whole: true},
	{ID: "azure", Name: "Azure AI Foundry", apis: []string{"chat", "embeddings"}},
	{ID: "gemini", Name: "Google Gemini", Base: "https://generativelanguage.googleapis.com/v1beta/openai", Keys: "https://aistudio.google.com/apikey", apis: []string{"chat", "embeddings"}, Whole: true},
	{ID: "mistral", Name: "Mistral", Base: "https://api.mistral.ai/v1", Keys: "https://console.mistral.ai/api-keys", apis: []string{"chat", "embeddings"}, Whole: true},
	{ID: "deepseek", Name: "DeepSeek", Base: "https://api.deepseek.com/v1", Keys: "https://platform.deepseek.com/api_keys", apis: []string{"chat"}, Whole: true},
	{ID: "xai", Name: "xAI", Base: "https://api.x.ai/v1", Keys: "https://console.x.ai", apis: []string{"chat"}, Whole: true},
	{ID: "moonshot", Name: "Moonshot", Base: "https://api.moonshot.ai/v1", Keys: "https://platform.kimi.ai/console/api-keys", apis: []string{"chat"}, Whole: true},
	{ID: "groq", Name: "Groq", Base: "https://api.groq.com/openai/v1", Keys: "https://console.groq.com/keys", apis: []string{"chat"}, Whole: true},
	{ID: "cerebras", Name: "Cerebras", Base: "https://api.cerebras.ai/v1", Keys: "https://cloud.cerebras.ai", apis: []string{"chat"}, Whole: true},
	{ID: "together", Name: "Together", Base: "https://api.together.xyz/v1", Keys: "https://api.together.ai/settings/api-keys", apis: []string{"chat", "embeddings"}, Whole: true},
	{ID: "fireworks", Name: "Fireworks", Base: "https://api.fireworks.ai/inference/v1", Keys: "https://app.fireworks.ai/settings/users/api-keys", apis: []string{"chat", "embeddings"}, Whole: true},
	{ID: "other", Name: "Another cloud"},
}

func ProviderOf(id string) *Provider {
	if i := slices.IndexFunc(Providers, func(p Provider) bool { return p.ID == id }); i >= 0 {
		return &Providers[i]
	}
	return nil
}

// Clouds is how clouds are reached. It follows nothing that sends it elsewhere, because a key would go with it.
var Clouds http.RoundTripper = &http.Transport{
	Proxy: http.ProxyFromEnvironment, ForceAttemptHTTP2: true, MaxIdleConnsPerHost: 32, IdleConnTimeout: 90 * time.Second, TLSHandshakeTimeout: 10 * time.Second,
	DialContext: (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
	HTTP2:       &http.HTTP2Config{SendPingTimeout: 30 * time.Second, PingTimeout: 15 * time.Second}, // a connection that has died is noticed
}

// Sign puts the key where the cloud looks for it.
func (p *Provider) Sign(h http.Header, key string) {
	switch {
	case key == "":
	case p.ID == "anthropic":
		h.Set("X-Api-Key", key)
	case p.ID == "other":
		Sign(h, key)
	default:
		h.Set("Authorization", "Bearer "+key)
	}
}

// At makes an address out of what somebody typed, or pasted from a cloud's own page.
func (p *Provider) At(typed string) (string, error) {
	if typed = strings.TrimSpace(typed); typed == "" {
		if p.Base == "" {
			return "", errors.New("Say where it is: its address begins with https://.")
		}
		return p.Base, nil
	}
	u, err := url.Parse(typed)
	switch {
	case err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http":
		return "", errors.New("That isn't an address. It begins with https://.")
	case u.User != nil || u.RawQuery != "" && p.ID != "azure":
		return "", errors.New("Leave out everything but the address itself. The key has a field of its own.")
	case u.Scheme == "http" && !nearby(u.Hostname()):
		return "", errors.New("The address has to begin with https://, or anyone on the way could read the key.")
	}
	path := strings.TrimRight(u.Path, "/")
	for _, end := range []string{"/chat/completions", "/messages", "/responses", "/models"} {
		path = strings.TrimSuffix(path, end)
	}
	if p.ID == "azure" { // whichever of its addresses was copied
		path = "/openai/v1"
	} else if path == "" {
		path = "/v1"
	}
	return u.Scheme + "://" + u.Host + path, nil
}

// nearby says that a host is on this machine or a network of one's own.
func nearby(host string) bool {
	if a, err := netip.ParseAddr(host); err == nil {
		return a.IsLoopback() || a.IsPrivate() || netip.MustParsePrefix("100.64.0.0/10").Contains(a.Unmap())
	}
	host = strings.ToLower(host)
	return !strings.Contains(host, ".") || slices.ContainsFunc([]string{".localhost", ".local", ".lan", ".internal", ".home.arpa"}, func(end string) bool { return strings.HasSuffix(host, end) })
}

// ErrKey says that a cloud doesn't take the key.
var ErrKey = errors.New("it doesn't accept this key")

var aboutKey = regexp.MustCompile(`(?i)api[ _-]?key|authenticat|unauthori[sz]ed|credential`)

// RefusesKey says whether an answer is about the key: most say 401. Google and xAI call a wrong key a bad request, and Cerebras a missing one forbidden.
func RefusesKey(status int, said []byte) bool {
	return status == 401 || (status == 400 || status == 403) && aboutKey.Match(said)
}

func (r reply) refusesKey() bool { return RefusesKey(r.status, r.body) }

// MadeUp is a model that nobody has, to ask for when nothing should be answered.
const MadeUp = "inferyard-made-up-name"

// Open asks a cloud for its models and makes a server of it. Nothing is written there, so nothing has to be paid for.
func (p *Provider) Open(ctx context.Context, base, key string) (Server, error) {
	s := Server{Port: 443, Engine: p.ID, State: Ready, Cloud: true, APIs: p.apis, Models: []Model{}, Base: base, Key: key, bare: true}
	models := base + "/models"
	if p.ID == "anthropic" {
		models += "?limit=1000" // it gives 20 otherwise
	}
	r, err := p.ask(ctx, "GET", models, key, nil)
	switch {
	case err != nil:
		return s, err
	case strings.HasPrefix(r.header.Get("Server"), "Inferyard"):
		return s, errors.New("that address is an Inferyard gateway, not a cloud")
	case r.refusesKey():
		return s, ErrKey
	case r.status != 200:
		return s, fmt.Errorf("it answered %d when it was asked for its models", r.status)
	}
	if body := bytes.TrimSpace(r.body); len(body) > 0 && body[0] == '[' { // Together gives the bare list
		r.body = slices.Concat([]byte(`{"data":`), body, []byte("}"))
	}
	var list listed
	if !r.list(&list) {
		return s, errors.New("what it answered isn't a list of models")
	}
	if s.models(list); len(s.Models) == 0 {
		return s, errors.New("it lists no models for this key")
	}
	for i := range s.Models { // Google writes models/ before each name, and takes them without
		s.Models[i].ID = strings.TrimPrefix(s.Models[i].ID, "models/")
	}
	s.dated()
	if p.ID == "other" {
		s.APIs = Speaks(ctx, s)
	}
	if key == "" {
		return s, nil
	}
	// Some show their list to anyone, so having it says nothing about the key. A question that can't be answered does.
	if open, err := p.ask(ctx, "GET", models, "", nil); err != nil || open.status != 200 {
		return s, nil
	}
	path := "/chat/completions"
	if !slices.Contains(s.APIs, "chat") {
		path = "/messages"
	}
	body, _ := json.Marshal(map[string]any{"model": MadeUp, "max_tokens": 1, "messages": []any{}})
	if r, err := p.ask(ctx, "POST", base+path, key, body); err == nil && r.refusesKey() {
		return s, ErrKey
	}
	return s, nil
}

func (p *Provider) ask(ctx context.Context, method, at, key string, body []byte) (reply, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, at, bytes.NewReader(body))
	if err != nil {
		return reply{}, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if p.ID == "anthropic" { // OpenRouter gives a list of another shape to whoever says this
		req.Header.Set("Anthropic-Version", "2023-06-01")
	}
	p.Sign(req.Header, key)
	res, err := Clouds.RoundTrip(req)
	if err != nil {
		if ctx.Err() != nil {
			return reply{}, errors.New("it didn't answer in time")
		}
		return reply{}, fmt.Errorf("it can't be reached: %w", err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	if err != nil {
		return reply{}, errors.New("its answer broke off")
	}
	return reply{status: res.StatusCode, header: res.Header, body: data}, nil
}
