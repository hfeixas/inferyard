package gateway

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeEntra struct {
	t            *testing.T
	srv          *httptest.Server
	issuer       string
	clientID     string
	clientSecret string
	key          *rsa.PrivateKey
	kid          string

	mu          sync.Mutex
	challenge   string
	nonce       string
	redirectURI string
	claims      map[string]any
	tokenStatus int
	tokenCalls  int
	tamper      bool
}

func newFakeEntra(t *testing.T) *fakeEntra {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeEntra{t: t, clientID: "client-1", clientSecret: "secret-1", key: key, kid: "key-1"}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	f.issuer = f.srv.URL
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeEntra) b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func (f *fakeEntra) setClaims(claims map[string]any) {
	f.mu.Lock()
	f.claims = claims
	f.mu.Unlock()
}

func (f *fakeEntra) baseClaims() map[string]any {
	return map[string]any{
		"iss": f.issuer, "sub": "user-1", "aud": f.clientID, "azp": f.clientID,
		"exp": time.Now().Add(time.Hour).Unix(), "iat": time.Now().Unix(),
		"name": "Alex Chen", "preferred_username": "alex@example.com",
		"roles": []string{DefaultOIDCRole},
	}
}

func (f *fakeEntra) sign(claims map[string]any) string {
	header := f.b64([]byte(`{"alg":"RS256","kid":"` + f.kid + `","typ":"JWT"}`))
	payloadJSON, err := json.Marshal(claims)
	if err != nil {
		f.t.Fatal(err)
	}
	payload := f.b64(payloadJSON)
	sum := sha256.Sum256([]byte(header + "." + payload))
	sig, err := rsa.SignPKCS1v15(rand.Reader, f.key, crypto.SHA256, sum[:])
	if err != nil {
		f.t.Fatal(err)
	}
	if f.tamper {
		sig[0] ^= 0xff
	}
	return header + "." + payload + "." + f.b64(sig)
}

func (f *fakeEntra) serve(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/.well-known/openid-configuration":
		json.NewEncoder(w).Encode(map[string]any{
			"issuer":                                f.issuer,
			"authorization_endpoint":                f.issuer + "/authorize",
			"token_endpoint":                        f.issuer + "/token",
			"jwks_uri":                              f.issuer + "/jwks",
			"token_endpoint_auth_methods_supported": []string{"client_secret_post"},
		})
	case "/jwks":
		json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]any{{
			"kty": "RSA", "kid": f.kid, "use": "sig", "alg": "RS256",
			"n": f.b64(f.key.N.Bytes()),
			"e": f.b64(big.NewInt(int64(f.key.E)).Bytes()),
		}}})
	case "/token":
		if r.Method != http.MethodPost {
			http.Error(w, "method", 405)
			return
		}
		if err := r.ParseForm(); err != nil {
			http.Error(w, "form", 400)
			return
		}
		f.mu.Lock()
		f.tokenCalls++
		status := f.tokenStatus
		challenge, nonce, redirectURI := f.challenge, f.nonce, f.redirectURI
		claims := make(map[string]any, len(f.claims))
		for k, v := range f.claims {
			claims[k] = v
		}
		f.mu.Unlock()
		if status != 0 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant", "error_description": "the code wasn't accepted"})
			return
		}
		if r.Form.Get("grant_type") != "authorization_code" || r.Form.Get("code") == "" ||
			r.Form.Get("client_id") != f.clientID || r.Form.Get("client_secret") != f.clientSecret ||
			r.Form.Get("redirect_uri") != redirectURI || pkceChallenge(r.Form.Get("code_verifier")) != challenge {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant"})
			return
		}
		if _, ok := claims["nonce"]; !ok {
			claims["nonce"] = nonce
		}
		json.NewEncoder(w).Encode(map[string]any{"id_token": f.sign(claims), "token_type": "Bearer", "expires_in": 3600})
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeEntra) begin(t *testing.T, client *http.Client, gateway string) string {
	t.Helper()
	res, err := client.Get(gateway + "/api/auth/entra/login")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusFound {
		t.Fatalf("login: %d", res.StatusCode)
	}
	location := res.Header.Get("Location")
	u, err := url.Parse(location)
	if err != nil || u.Scheme != "http" || u.Host != strings.TrimPrefix(f.issuer, "http://") || u.Path != "/authorize" {
		t.Fatalf("login went to %q", location)
	}
	q := u.Query()
	if q.Get("response_type") != "code" || q.Get("client_id") != f.clientID || q.Get("redirect_uri") != "http://127.0.0.1:4141/api/auth/entra/callback" ||
		q.Get("response_mode") != "query" || !strings.Contains(q.Get("scope"), "openid") || q.Get("code_challenge_method") != "S256" ||
		q.Get("state") == "" || q.Get("nonce") == "" || q.Get("code_challenge") == "" || q.Get("client_secret") != "" {
		t.Fatalf("login query is wrong: %s", rawQuery(q))
	}
	cookies := res.Cookies()
	found := false
	for _, c := range cookies {
		if strings.HasSuffix(c.Name, "_oidc") {
			found = true
			if !c.HttpOnly || c.SameSite != http.SameSiteLaxMode {
				t.Errorf("flow cookie is weak: %+v", c)
			}
		}
	}
	if !found {
		t.Error("login didn't set a flow-binding cookie")
	}
	f.mu.Lock()
	f.challenge, f.nonce, f.redirectURI = q.Get("code_challenge"), q.Get("nonce"), q.Get("redirect_uri")
	f.mu.Unlock()
	return q.Get("state")
}

func rawQuery(q url.Values) string { return q.Encode() }

func newBrowserClient() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func startOIDCGateway(t *testing.T, f *fakeEntra) (*Gateway, *Fresh, *httptest.Server) {
	t.Helper()
	g, fresh, err := NewWithOIDC(t.TempDir(), "test", slog.New(slog.DiscardHandler), OIDCConfig{
		Issuer: f.issuer, ClientID: f.clientID, ClientSecret: f.clientSecret,
		PublicURL: "http://127.0.0.1:4141", Role: DefaultOIDCRole, SessionFor: time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(g.Handler())
	t.Cleanup(srv.Close)
	return g, fresh, srv
}

func (f *fakeEntra) callback(t *testing.T, client *http.Client, gateway, state string) *http.Response {
	t.Helper()
	res, err := client.Get(gateway + "/api/auth/entra/callback?code=the-code&state=" + url.QueryEscape(state))
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, res.Body)
	res.Body.Close()
	return res
}

func TestMicrosoftSignIn(t *testing.T) {
	f := newFakeEntra(t)
	g, _, srv := startOIDCGateway(t, f)
	client := newBrowserClient()

	res, err := client.Get(srv.URL + "/api/auth")
	if err != nil {
		t.Fatal(err)
	}
	var methods map[string]any
	json.NewDecoder(res.Body).Decode(&methods)
	res.Body.Close()
	if methods["entra"] != true || methods["loginURL"] != "/api/auth/entra/login" {
		t.Fatalf("auth methods: %+v", methods)
	}

	state := f.begin(t, client, srv.URL)
	f.setClaims(f.baseClaims())
	res = f.callback(t, client, srv.URL, state)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/" {
		t.Fatalf("callback: %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	if f.tokenCalls != 1 {
		t.Fatalf("token endpoint called %d times", f.tokenCalls)
	}
	var sessionCookie *http.Cookie
	for _, c := range res.Cookies() {
		if c.Name == g.cookie() {
			sessionCookie = c
		}
	}
	if sessionCookie == nil {
		t.Fatal("callback didn't set a session cookie")
	}
	if !sessionCookie.HttpOnly || sessionCookie.SameSite != http.SameSiteStrictMode {
		t.Errorf("session cookie is weak: %+v", sessionCookie)
	}
	sess, ok := g.store.SessionFor(sessionCookie.Value)
	if !ok || sess.Method != "entra" || sess.Email != "alex@example.com" || sess.Name != "Alex Chen" || sess.Subject != "user-1" || sess.Issuer != f.issuer {
		t.Fatalf("stored session is %+v (ok %v)", sess, ok)
	}
	if sess.Expires.Before(time.Now().Add(55*time.Minute)) || sess.Expires.After(time.Now().Add(65*time.Minute)) {
		t.Errorf("session expiry is %v", sess.Expires)
	}

	res, err = client.Get(srv.URL + "/api/session")
	if err != nil {
		t.Fatal(err)
	}
	var who map[string]any
	json.NewDecoder(res.Body).Decode(&who)
	res.Body.Close()
	user, _ := who["user"].(map[string]any)
	if who["authenticated"] != true || who["entra"] != true || user["method"] != "entra" || user["name"] != "Alex Chen" || user["email"] != "alex@example.com" {
		t.Fatalf("session info: %+v", who)
	}

	res, err = client.Get(srv.URL + "/api/keys")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("a signed-in browser couldn't read keys: %d", res.StatusCode)
	}

	// The flow is single use.
	res = f.callback(t, client, srv.URL, state)
	if res.StatusCode != http.StatusFound || res.Header.Get("Location") != "/?auth_error=state" {
		t.Fatalf("replayed callback: %d %s", res.StatusCode, res.Header.Get("Location"))
	}
}

func TestMicrosoftSignInChecksTheAccountAndToken(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*fakeEntra, map[string]any)
		want   string
	}{
		{"role", func(_ *fakeEntra, c map[string]any) { c["roles"] = []string{"Someone.Else"} }, "/?auth_error=role"},
		{"nonce", func(_ *fakeEntra, c map[string]any) { c["nonce"] = "another-nonce" }, "/?auth_error=failed"},
		{"audience", func(_ *fakeEntra, c map[string]any) { c["aud"] = "another-app" }, "/?auth_error=failed"},
		{"issuer", func(_ *fakeEntra, c map[string]any) { c["iss"] = "https://login.microsoftonline.com/other/v2.0" }, "/?auth_error=failed"},
		{"expired", func(_ *fakeEntra, c map[string]any) { c["exp"] = time.Now().Add(-time.Hour).Unix() }, "/?auth_error=failed"},
		{"signature", func(f *fakeEntra, _ map[string]any) { f.tamper = true }, "/?auth_error=failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeEntra(t)
			_, _, srv := startOIDCGateway(t, f)
			client := newBrowserClient()
			state := f.begin(t, client, srv.URL)
			claims := f.baseClaims()
			tc.change(f, claims)
			f.setClaims(claims)
			res := f.callback(t, client, srv.URL, state)
			if res.StatusCode != http.StatusFound || res.Header.Get("Location") != tc.want {
				t.Fatalf("callback: %d %s", res.StatusCode, res.Header.Get("Location"))
			}
			res, err := client.Get(srv.URL + "/api/keys")
			if err != nil {
				t.Fatal(err)
			}
			res.Body.Close()
			if res.StatusCode != http.StatusUnauthorized {
				t.Fatalf("a rejected sign-in read keys: %d", res.StatusCode)
			}
		})
	}
}

func TestMicrosoftSignInRejectsAStrangerFlow(t *testing.T) {
	f := newFakeEntra(t)
	_, _, srv := startOIDCGateway(t, f)
	t1, t2 := newBrowserClient(), newBrowserClient()
	state := f.begin(t, t1, srv.URL)
	f.setClaims(f.baseClaims())

	// No flow cookie from this browser.
	res := f.callback(t, t2, srv.URL, state)
	if res.StatusCode != http.StatusFound || res.Header.Get("Location") != "/?auth_error=state" {
		t.Fatalf("no flow cookie: %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	res = f.callback(t, t1, srv.URL, state)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/" {
		t.Fatalf("the real browser: %d %s", res.StatusCode, res.Header.Get("Location"))
	}

	// A provider-side refusal returns to the door with a reason.
	res, err := t2.Get(srv.URL + "/api/auth/entra/callback?error=access_denied")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusFound || res.Header.Get("Location") != "/?auth_error=denied" {
		t.Fatalf("provider error: %d %s", res.StatusCode, res.Header.Get("Location"))
	}
}

func TestAdminKeyStillSignsInWithOIDC(t *testing.T) {
	f := newFakeEntra(t)
	_, fresh, srv := startOIDCGateway(t, f)
	client := newBrowserClient()
	req, _ := http.NewRequest("POST", srv.URL+"/api/session", strings.NewReader(`{"key":"`+fresh.Admin+`"}`))
	req.Header.Set("Origin", srv.URL)
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("admin key sign-in: %d", res.StatusCode)
	}
	res, err = client.Get(srv.URL + "/api/session")
	if err != nil {
		t.Fatal(err)
	}
	var who map[string]any
	json.NewDecoder(res.Body).Decode(&who)
	res.Body.Close()
	user, _ := who["user"].(map[string]any)
	if who["authenticated"] != true || user["method"] != "key" {
		t.Fatalf("admin key session info: %+v", who)
	}
}

func TestIdentitySessionsExpire(t *testing.T) {
	g, _, err := New(t.TempDir(), "test", slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	key, err := g.store.NewSessionFor(Session{Method: "entra", Name: "A"}, time.Nanosecond)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Millisecond)
	if g.store.IsSession(key) {
		t.Fatal("an expired identity session still works")
	}
	if _, ok := g.store.SessionFor(key); ok {
		t.Fatal("an expired identity session still has an identity")
	}
}

func TestOIDCConfigValidation(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  OIDCConfig
	}{
		{"missing public URL", OIDCConfig{Issuer: "https://login.microsoftonline.com/x/v2.0", ClientID: "id", ClientSecret: "secret"}},
		{"plain http public URL", OIDCConfig{Issuer: "https://login.microsoftonline.com/x/v2.0", ClientID: "id", ClientSecret: "secret", PublicURL: "http://inferyard.example.com"}},
		{"plain http issuer", OIDCConfig{Issuer: "http://login.microsoftonline.com/x/v2.0", ClientID: "id", ClientSecret: "secret", PublicURL: "https://inferyard.example.com"}},
		{"no client secret", OIDCConfig{Issuer: "https://login.microsoftonline.com/x/v2.0", ClientID: "id", PublicURL: "https://inferyard.example.com"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := newOIDC(tc.cfg); err == nil {
				t.Fatal("accepted invalid config")
			}
		})
	}
}
