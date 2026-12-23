package gateway

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// DefaultOIDCRole is the app role an Entra account needs to sign in to the page.
const DefaultOIDCRole = "Inferyard.Admin"

// DefaultOIDCSession is how long a Microsoft sign-in lasts when none is set.
const DefaultOIDCSession = 8 * time.Hour

const oidcFlowFor = 10 * time.Minute

var errOIDCRole = errors.New("the Microsoft account doesn't have the Inferyard.Admin role")

// OIDCConfig is the OpenID Connect provider that signs people in to the page. Microsoft Entra ID is one such provider:
// its issuer is https://login.microsoftonline.com/TENANT/v2.0.
type OIDCConfig struct {
	Issuer       string
	ClientID     string
	ClientSecret string
	PublicURL    string // the address browsers use, e.g. https://inferyard.example.com
	Role         string // the app role the account needs; DefaultOIDCRole when empty
	SessionFor   time.Duration
}

type oidcDiscovery struct {
	Issuer     string   `json:"issuer"`
	AuthURL    string   `json:"authorization_endpoint"`
	TokenURL   string   `json:"token_endpoint"`
	JWKSURL    string   `json:"jwks_uri"`
	TokenAuths []string `json:"token_endpoint_auth_methods_supported"`
}

type oidcFlow struct {
	binding  string
	nonce    string
	verifier string
	expires  time.Time
}

type oidcClient struct {
	cfg         OIDCConfig
	publicURL   string
	redirectURI string
	discovery   oidcDiscovery
	client      *http.Client

	flowMu sync.Mutex
	flows  map[string]oidcFlow

	keyMu        sync.Mutex
	keys         map[string]*rsa.PublicKey
	keysAt       time.Time
	secretInForm bool // send client_secret in the POST body; false uses HTTP Basic
}

type oidcIdentity struct {
	Issuer  string
	Subject string
	Name    string
	Email   string
	Role    string
}

type oidcClaims struct {
	Issuer            string          `json:"iss"`
	Subject           string          `json:"sub"`
	Audience          json.RawMessage `json:"aud"`
	Expires           int64           `json:"exp"`
	NotBefore         int64           `json:"nbf"`
	IssuedAt          int64           `json:"iat"`
	Nonce             string          `json:"nonce"`
	AuthorizedParty   string          `json:"azp"`
	Roles             []string        `json:"roles"`
	Name              string          `json:"name"`
	Email             string          `json:"email"`
	PreferredUsername string          `json:"preferred_username"`
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func validOIDCURL(raw string, allowPath bool) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil {
		return nil, errors.New("it isn't a URL with a host")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && isLoopbackHost(u.Hostname())) {
		return nil, errors.New("it needs https (plain http is only for localhost)")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("it can't have a query or fragment")
	}
	if !allowPath && u.Path != "" && u.Path != "/" {
		return nil, errors.New("it can't have a path")
	}
	return u, nil
}

func normalizePublicURL(raw string) (string, error) {
	u, err := validOIDCURL(strings.TrimSpace(raw), false)
	if err != nil {
		return "", fmt.Errorf("Microsoft sign-in: --public-url: %w", err)
	}
	return strings.TrimSuffix(u.String(), "/"), nil
}

func newOIDC(cfg OIDCConfig) (*oidcClient, error) {
	cfg.Issuer = strings.TrimSpace(cfg.Issuer)
	cfg.ClientID = strings.TrimSpace(cfg.ClientID)
	cfg.ClientSecret = strings.TrimSpace(cfg.ClientSecret)
	cfg.Role = strings.TrimSpace(cfg.Role)
	if cfg.Issuer == "" || cfg.ClientID == "" || cfg.ClientSecret == "" || cfg.PublicURL == "" {
		return nil, errors.New("Microsoft sign-in needs an issuer, client ID, client secret and public URL")
	}
	if cfg.Role == "" {
		cfg.Role = DefaultOIDCRole
	}
	if cfg.SessionFor == 0 {
		cfg.SessionFor = DefaultOIDCSession
	}
	if cfg.SessionFor < time.Minute || cfg.SessionFor > 30*24*time.Hour {
		return nil, errors.New("Microsoft sign-in session length must be between one minute and thirty days")
	}
	issuer, err := validOIDCURL(cfg.Issuer, true)
	if err != nil {
		return nil, fmt.Errorf("Microsoft sign-in: --oidc-issuer: %w", err)
	}
	cfg.Issuer = strings.TrimSuffix(issuer.String(), "/")
	publicURL, err := normalizePublicURL(cfg.PublicURL)
	if err != nil {
		return nil, err
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	transport.ResponseHeaderTimeout = 10 * time.Second
	transport.MaxResponseHeaderBytes = 64 << 10
	o := &oidcClient{
		cfg:         cfg,
		publicURL:   publicURL,
		redirectURI: publicURL + "/api/auth/entra/callback",
		client: &http.Client{Transport: transport, Timeout: 15 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		flows: make(map[string]oidcFlow),
		keys:  make(map[string]*rsa.PublicKey),
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := o.discover(ctx); err != nil {
		return nil, err
	}
	if err := o.fetchKeys(ctx); err != nil {
		return nil, err
	}
	return o, nil
}

func (o *oidcClient) discover(ctx context.Context) error {
	discoveryURL := strings.TrimSuffix(o.cfg.Issuer, "/") + "/.well-known/openid-configuration"
	var d oidcDiscovery
	if err := o.getJSON(ctx, discoveryURL, &d); err != nil {
		return fmt.Errorf("Microsoft sign-in: reading %s: %w", discoveryURL, err)
	}
	if strings.TrimSuffix(d.Issuer, "/") != o.cfg.Issuer {
		return fmt.Errorf("Microsoft sign-in: discovery issuer %q doesn't match the configured issuer %q", d.Issuer, o.cfg.Issuer)
	}
	for name, raw := range map[string]string{"authorization endpoint": d.AuthURL, "token endpoint": d.TokenURL, "JWKS URL": d.JWKSURL} {
		if _, err := validOIDCURL(raw, true); err != nil {
			return fmt.Errorf("Microsoft sign-in: discovery %s: %w", name, err)
		}
	}
	o.discovery = d
	// Entra supports client_secret_post. Use it unless the provider says it only accepts Basic.
	o.secretInForm = true
	if len(d.TokenAuths) > 0 {
		hasPost, hasBasic := false, false
		for _, method := range d.TokenAuths {
			hasPost = hasPost || method == "client_secret_post"
			hasBasic = hasBasic || method == "client_secret_basic"
		}
		if !hasPost && hasBasic {
			o.secretInForm = false
		}
	}
	return nil
}

func (o *oidcClient) getJSON(ctx context.Context, at string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, at, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := o.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return fmt.Errorf("answered %d", resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(out); err != nil {
		return fmt.Errorf("it isn't JSON: %w", err)
	}
	return nil
}

type oidcJWK struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	N   string `json:"n"`
	E   string `json:"e"`
}

func (o *oidcClient) fetchKeys(ctx context.Context) error {
	var set struct {
		Keys []oidcJWK `json:"keys"`
	}
	if err := o.getJSON(ctx, o.discovery.JWKSURL, &set); err != nil {
		return fmt.Errorf("Microsoft sign-in: reading signing keys: %w", err)
	}
	next := make(map[string]*rsa.PublicKey, len(set.Keys))
	for _, k := range set.Keys {
		if k.Kty != "RSA" || (k.Use != "" && k.Use != "sig") || (k.Alg != "" && k.Alg != "RS256") || k.Kid == "" {
			continue
		}
		nb, err := base64.RawURLEncoding.DecodeString(k.N)
		if err != nil || len(nb) == 0 {
			continue
		}
		eb, err := base64.RawURLEncoding.DecodeString(k.E)
		if err != nil || len(eb) == 0 || len(eb) > 8 {
			continue
		}
		n := new(big.Int).SetBytes(nb)
		eBig := new(big.Int).SetBytes(eb)
		if !eBig.IsInt64() {
			continue
		}
		e := eBig.Int64()
		if n.BitLen() < 2048 || e < 3 || e > 1<<31-1 || e&1 == 0 {
			continue
		}
		next[k.Kid] = &rsa.PublicKey{N: n, E: int(e)}
	}
	if len(next) == 0 {
		return errors.New("Microsoft sign-in: the provider returned no usable RS256 signing keys")
	}
	o.keyMu.Lock()
	o.keys, o.keysAt = next, time.Now()
	o.keyMu.Unlock()
	return nil
}

func (o *oidcClient) keyFor(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	o.keyMu.Lock()
	k := o.keys[kid]
	old := time.Since(o.keysAt) > time.Hour
	o.keyMu.Unlock()
	if k != nil && !old {
		return k, nil
	}
	if err := o.fetchKeys(ctx); err != nil {
		if k != nil {
			return k, nil
		}
		return nil, err
	}
	o.keyMu.Lock()
	k = o.keys[kid]
	o.keyMu.Unlock()
	if k == nil {
		return nil, fmt.Errorf("Microsoft sign-in: no signing key named %q", kid)
	}
	return k, nil
}

func audiences(raw json.RawMessage) ([]string, error) {
	var one string
	if err := json.Unmarshal(raw, &one); err == nil {
		return []string{one}, nil
	}
	var many []string
	if err := json.Unmarshal(raw, &many); err == nil {
		return many, nil
	}
	return nil, errors.New("the token has no readable audience")
}

func cleanClaim(s string, limit int) string {
	var b strings.Builder
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			continue
		}
		if b.Len()+len(string(r)) > limit {
			break
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

func (o *oidcClient) verifyIDToken(ctx context.Context, raw, nonce string, now time.Time) (oidcIdentity, error) {
	if len(raw) == 0 || len(raw) > 64<<10 {
		return oidcIdentity{}, errors.New("the token is empty or too large")
	}
	parts := strings.Split(raw, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return oidcIdentity{}, errors.New("the token isn't a JWT")
	}
	head, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil || len(head) > 4096 {
		return oidcIdentity{}, errors.New("the token header can't be read")
	}
	var header struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(head, &header); err != nil || header.Alg != "RS256" || header.Kid == "" {
		return oidcIdentity{}, errors.New("the token isn't signed with RS256 and a key ID")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || len(payload) > 64<<10 {
		return oidcIdentity{}, errors.New("the token claims can't be read")
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(sig) == 0 {
		return oidcIdentity{}, errors.New("the token signature can't be read")
	}
	key, err := o.keyFor(ctx, header.Kid)
	if err != nil {
		return oidcIdentity{}, err
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(key, crypto.SHA256, sum[:], sig); err != nil {
		return oidcIdentity{}, errors.New("the token signature doesn't verify")
	}
	var c oidcClaims
	if err := json.Unmarshal(payload, &c); err != nil {
		return oidcIdentity{}, errors.New("the token claims aren't JSON")
	}
	if c.Issuer != o.discovery.Issuer {
		return oidcIdentity{}, fmt.Errorf("the token issuer %q isn't this provider", c.Issuer)
	}
	aud, err := audiences(c.Audience)
	if err != nil {
		return oidcIdentity{}, err
	}
	rightAud := false
	for _, a := range aud {
		rightAud = rightAud || a == o.cfg.ClientID
	}
	if !rightAud || (len(aud) > 1 && c.AuthorizedParty != o.cfg.ClientID) {
		return oidcIdentity{}, errors.New("the token is for another application")
	}
	if c.AuthorizedParty != "" && c.AuthorizedParty != o.cfg.ClientID {
		return oidcIdentity{}, errors.New("the token was issued to another client")
	}
	if c.Expires == 0 || now.After(time.Unix(c.Expires, 0).Add(time.Minute)) {
		return oidcIdentity{}, errors.New("the token has expired")
	}
	if c.NotBefore != 0 && now.Add(time.Minute).Before(time.Unix(c.NotBefore, 0)) {
		return oidcIdentity{}, errors.New("the token isn't valid yet")
	}
	if c.IssuedAt != 0 && time.Unix(c.IssuedAt, 0).After(now.Add(5*time.Minute)) {
		return oidcIdentity{}, errors.New("the token was issued in the future")
	}
	if nonce == "" || subtle.ConstantTimeCompare([]byte(c.Nonce), []byte(nonce)) != 1 {
		return oidcIdentity{}, errors.New("the token's nonce doesn't match this sign-in")
	}
	if c.Subject == "" || len(c.Subject) > 512 {
		return oidcIdentity{}, errors.New("the token has no usable subject")
	}
	role := ""
	for _, value := range c.Roles {
		if value == o.cfg.Role {
			role = value
			break
		}
	}
	if role == "" {
		return oidcIdentity{}, errOIDCRole
	}
	email := cleanClaim(c.Email, 200)
	preferred := cleanClaim(c.PreferredUsername, 200)
	if !strings.Contains(email, "@") && strings.Contains(preferred, "@") {
		email = preferred
	}
	name := cleanClaim(c.Name, 200)
	if name == "" {
		name = email
	}
	if name == "" {
		name = "Microsoft account"
	}
	return oidcIdentity{Issuer: c.Issuer, Subject: c.Subject, Name: name, Email: email, Role: role}, nil
}

func oidcRandom() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func (o *oidcClient) authorizeURL(state, nonce, challenge string) string {
	u, _ := url.Parse(o.discovery.AuthURL) // validated in discover
	q := u.Query()
	q.Set("client_id", o.cfg.ClientID)
	q.Set("response_type", "code")
	q.Set("redirect_uri", o.redirectURI)
	q.Set("response_mode", "query")
	q.Set("scope", "openid profile email")
	q.Set("state", state)
	q.Set("nonce", nonce)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	u.RawQuery = q.Encode()
	return u.String()
}

func pkceChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func (o *oidcClient) addFlow(state string, flow oidcFlow, now time.Time) bool {
	o.flowMu.Lock()
	defer o.flowMu.Unlock()
	for key, pending := range o.flows {
		if !now.Before(pending.expires) {
			delete(o.flows, key)
		}
	}
	if len(o.flows) >= 1024 {
		return false
	}
	o.flows[state] = flow
	return true
}

func (o *oidcClient) takeFlow(state, binding string, now time.Time) (oidcFlow, bool) {
	o.flowMu.Lock()
	defer o.flowMu.Unlock()
	flow, ok := o.flows[state]
	if !ok {
		return oidcFlow{}, false
	}
	if !now.Before(flow.expires) {
		delete(o.flows, state)
		return oidcFlow{}, false
	}
	if subtle.ConstantTimeCompare([]byte(binding), []byte(flow.binding)) != 1 {
		return oidcFlow{}, false
	}
	delete(o.flows, state)
	return flow, true
}

func (o *oidcClient) exchange(ctx context.Context, code, verifier string) (string, error) {
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {o.redirectURI},
		"client_id":     {o.cfg.ClientID},
		"code_verifier": {verifier},
	}
	if o.secretInForm {
		form.Set("client_secret", o.cfg.ClientSecret)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.discovery.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if !o.secretInForm {
		req.SetBasicAuth(o.cfg.ClientID, o.cfg.ClientSecret)
	}
	resp, err := o.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		return "", fmt.Errorf("token endpoint answered %d: %s", resp.StatusCode, cleanTokenError(body))
	}
	var out struct {
		IDToken string `json:"id_token"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return "", fmt.Errorf("token endpoint returned no readable JSON: %w", err)
	}
	if out.IDToken == "" {
		return "", errors.New("token endpoint returned no id_token")
	}
	return out.IDToken, nil
}

func cleanTokenError(body []byte) string {
	var e struct {
		Error       string `json:"error"`
		Description string `json:"error_description"`
	}
	if json.Unmarshal(body, &e) == nil && e.Error != "" {
		if e.Description != "" {
			return e.Error + ": " + cleanClaim(e.Description, 160)
		}
		return e.Error
	}
	return cleanClaim(string(body), 160)
}

func (g *Gateway) oidcCookie() string { return g.cookie() + "_oidc" }

func (g *Gateway) oidcSecure(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") || (g.oidc != nil && strings.HasPrefix(g.oidc.publicURL, "https://"))
}

func (g *Gateway) setOIDCFlowCookie(w http.ResponseWriter, r *http.Request, value string, expires time.Time, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: g.oidcCookie(), Value: value, Path: "/", Expires: expires, MaxAge: maxAge, HttpOnly: true, Secure: g.oidcSecure(r), SameSite: http.SameSiteLaxMode})
}

func (g *Gateway) authMethods(w http.ResponseWriter, r *http.Request) {
	reply(w, map[string]any{"entra": g.oidc != nil, "loginURL": "/api/auth/entra/login"})
}

func (g *Gateway) sessionInfo(w http.ResponseWriter, r *http.Request) {
	info := map[string]any{"authenticated": false, "entra": g.oidc != nil}
	if g.store.IsAdmin(keyOf(r)) {
		info["authenticated"] = true
		info["user"] = map[string]string{"name": "Admin key", "method": "key"}
		reply(w, info)
		return
	}
	if sameSite(r) {
		if sess, ok := g.store.SessionFor(g.sessionOf(r)); ok {
			info["authenticated"] = true
			method := sess.Method
			if method == "" {
				method = "key"
			}
			name := sess.Name
			if name == "" {
				name = "Administrator"
			}
			user := map[string]string{"name": name, "email": sess.Email, "method": method}
			if method == "entra" {
				user["issuer"] = sess.Issuer
				user["subject"] = sess.Subject
			}
			info["user"] = user
		}
	}
	reply(w, info)
}

func (g *Gateway) entraLogin(w http.ResponseWriter, r *http.Request) {
	if g.oidc == nil {
		http.Redirect(w, r, "/?auth_error=disabled", http.StatusFound)
		return
	}
	now := time.Now()
	state, err := oidcRandom()
	if err != nil {
		http.Error(w, "The gateway couldn't begin sign-in.", 500)
		return
	}
	nonce, err := oidcRandom()
	if err != nil {
		http.Error(w, "The gateway couldn't begin sign-in.", 500)
		return
	}
	verifier, err := oidcRandom()
	if err != nil {
		http.Error(w, "The gateway couldn't begin sign-in.", 500)
		return
	}
	binding, err := oidcRandom()
	if err != nil {
		http.Error(w, "The gateway couldn't begin sign-in.", 500)
		return
	}
	flow := oidcFlow{binding: binding, nonce: nonce, verifier: verifier, expires: now.Add(oidcFlowFor)}
	if !g.oidc.addFlow(state, flow, now) {
		w.Header().Set("Retry-After", "60")
		http.Error(w, "Too many sign-ins are waiting. Try again in a minute.", http.StatusServiceUnavailable)
		return
	}
	g.setOIDCFlowCookie(w, r, binding, flow.expires, int(oidcFlowFor.Seconds()))
	http.Redirect(w, r, g.oidc.authorizeURL(state, nonce, pkceChallenge(verifier)), http.StatusFound)
}

func (g *Gateway) entraCallback(w http.ResponseWriter, r *http.Request) {
	failed := func(code string, err error) {
		if err != nil {
			g.log.Warn("Microsoft sign-in failed", "reason", code, "err", err)
		}
		http.Redirect(w, r, "/?auth_error="+code, http.StatusFound)
	}
	if g.oidc == nil {
		failed("disabled", nil)
		return
	}
	q := r.URL.Query()
	if providerError := q.Get("error"); providerError != "" {
		code := "failed"
		if providerError == "access_denied" {
			code = "denied"
		}
		failed(code, fmt.Errorf("identity provider returned %q", providerError))
		return
	}
	states, codes := q["state"], q["code"]
	if len(states) != 1 || len(codes) != 1 || states[0] == "" || codes[0] == "" || len(states[0]) > 256 || len(codes[0]) > 8192 {
		failed("state", nil)
		return
	}
	state, code := states[0], codes[0]
	cookie, err := r.Cookie(g.oidcCookie())
	if err != nil {
		failed("state", nil)
		return
	}
	flow, ok := g.oidc.takeFlow(state, cookie.Value, time.Now())
	if !ok {
		failed("state", nil)
		return
	}
	g.setOIDCFlowCookie(w, r, "", time.Unix(1, 0), -1)
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	raw, err := g.oidc.exchange(ctx, code, flow.verifier)
	if err != nil {
		failed("failed", err)
		return
	}
	ident, err := g.oidc.verifyIDToken(ctx, raw, flow.nonce, time.Now())
	if err != nil {
		if errors.Is(err, errOIDCRole) {
			failed("role", err)
		} else {
			failed("failed", err)
		}
		return
	}
	key, err := g.store.NewSessionFor(Session{Method: "entra", Name: ident.Name, Email: ident.Email, Subject: ident.Subject, Issuer: ident.Issuer}, g.oidc.cfg.SessionFor)
	if err != nil {
		failed("failed", fmt.Errorf("saving the session: %w", err))
		return
	}
	g.setSessionCookie(w, r, key, int(g.oidc.cfg.SessionFor/time.Second))
	http.Redirect(w, r, "/", http.StatusSeeOther)
}
