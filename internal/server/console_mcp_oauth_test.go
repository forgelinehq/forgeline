package server

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// oauthVendor is an MCP server with its own authorization server: it hands out tokens only for the right PKCE verifier.
type oauthVendor struct {
	code           string // the one code the vendor will trade for a token
	mu             sync.Mutex
	srv            *httptest.Server
	challenge      string
	access         string
	refresh        string
	expiresIn      int
	revoked        bool
	bearers        []string
	exchanges      int
	refreshes      int
	registerHit    int
	noRegistration bool // the authorization server does not register clients itself
}

func newOAuthVendor(t *testing.T) *oauthVendor {
	v := &oauthVendor{expiresIn: 3600, code: "the-code"}
	mux := http.NewServeMux()
	v.srv = httptest.NewServer(mux)
	t.Cleanup(v.srv.Close)
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		v.mu.Lock()
		auth := r.Header.Get("Authorization")
		v.bearers = append(v.bearers, auth)
		ok := v.access != "" && auth == "Bearer "+v.access
		v.mu.Unlock()
		if !ok {
			w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+v.srv.URL+`/.well-known/oauth-protected-resource/mcp"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var m map[string]any
		json.Unmarshal(raw, &m)
		reply := func(res any) {
			json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": m["id"], "result": res})
		}
		switch m["method"] {
		case "server/discover":
			reply(map[string]any{"supportedVersions": []string{"2026-07-28"}})
		case "tools/list":
			reply(map[string]any{"tools": []map[string]any{{"name": "whoami", "description": "Who is signed in", "annotations": map[string]any{"readOnlyHint": true},
				"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}}}}})
		default:
			w.WriteHeader(404)
		}
	})
	mux.HandleFunc("/.well-known/oauth-protected-resource/mcp", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"resource": v.srv.URL + "/mcp", "authorization_servers": []string{v.srv.URL}, "scopes_supported": []string{"read:items", "write:items", "offline_access"}})
	})
	mux.HandleFunc("/.well-known/oauth-authorization-server", func(w http.ResponseWriter, r *http.Request) {
		meta := map[string]any{"issuer": v.srv.URL, "authorization_endpoint": v.srv.URL + "/authorize", "token_endpoint": v.srv.URL + "/token",
			"registration_endpoint": v.srv.URL + "/register", "code_challenge_methods_supported": []string{"S256"}}
		if v.noRegistration {
			delete(meta, "registration_endpoint")
		}
		json.NewEncoder(w).Encode(meta)
	})
	mux.HandleFunc("/register", func(w http.ResponseWriter, r *http.Request) {
		v.mu.Lock()
		v.registerHit++
		v.mu.Unlock()
		w.WriteHeader(201)
		json.NewEncoder(w).Encode(map[string]any{"client_id": "forgeline-client"})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		v.mu.Lock()
		defer v.mu.Unlock()
		fail := func() { w.WriteHeader(400); json.NewEncoder(w).Encode(map[string]any{"error": "invalid_grant"}) }
		switch r.PostForm.Get("grant_type") {
		case "authorization_code":
			h := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
			if r.PostForm.Get("code") != v.code || base64.RawURLEncoding.EncodeToString(h[:]) != v.challenge {
				fail()
				return
			}
			v.exchanges++
			v.access, v.refresh = "access-token-one", "refresh-token-one"
		case "refresh_token":
			v.refreshes++
			if v.revoked || r.PostForm.Get("refresh_token") != v.refresh {
				fail()
				return
			}
			v.access = "access-token-renewed"
		}
		json.NewEncoder(w).Encode(map[string]any{"access_token": v.access, "refresh_token": v.refresh, "expires_in": v.expiresIn, "token_type": "Bearer"})
	})
	return v
}

// signIn runs the whole sign-in through the real endpoints, like a person would, and returns the callback's outcome.
func (m *mcpHarness) signIn(v *oauthVendor, id string, mutate func(state string, c *http.Client) string) string {
	m.t.Helper()
	req, _ := http.NewRequest("POST", m.harness.http.URL+"/v1/mcp-servers/"+id+"/oauth/start", nil)
	req.Header.Set(csrfHeader, "1")
	req.Header.Set("Origin", m.harness.http.URL)
	res, err := m.admin.c.Do(req)
	if err != nil {
		m.t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 {
		m.t.Fatalf("start = %d: %s", res.StatusCode, body)
	}
	var out struct{ URL string }
	json.Unmarshal(body, &out)
	u, _ := url.Parse(out.URL)
	q := u.Query()
	if u.Host != strings.TrimPrefix(v.srv.URL, "http://") || q.Get("code_challenge_method") != "S256" || q.Get("redirect_uri") != m.harness.http.URL+"/v1/mcp/oauth/callback" ||
		q.Get("resource") != v.srv.URL+"/mcp" || q.Get("client_id") != "forgeline-client" {
		m.t.Fatalf("the sign-in address is wrong: %s", out.URL)
	}
	// Nobody chose scopes, so everything the server advertises is asked for.
	if got := q.Get("scope"); got != "read:items write:items offline_access" {
		m.t.Fatalf("scope asked for: %q", got)
	}
	v.mu.Lock()
	v.challenge = q.Get("code_challenge")
	v.mu.Unlock()
	// The vendor's redirect comes back to the callback, in the browser that started it (it has the cookie, not the session).
	client := &http.Client{Jar: m.admin.c.Jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	cb := m.harness.http.URL + "/v1/mcp/oauth/callback?code=the-code&state=" + q.Get("state")
	if mutate != nil {
		cb = mutate(q.Get("state"), client)
	}
	r, err := client.Get(cb)
	if err != nil {
		m.t.Fatal(err)
	}
	r.Body.Close()
	loc, _ := url.Parse(r.Header.Get("Location"))
	m.lastSignInPage = loc.Fragment
	outcome, _, _ := strings.Cut(strings.TrimPrefix(loc.Fragment, "/connectors?signin="), "&")
	return outcome
}

func TestMCPServersOAuthSignInRefreshAndRevoke(t *testing.T) {
	m := newMCPHarness(t)
	v := newOAuthVendor(t)
	body := map[string]any{"id": "vendor", "name": "Vendor", "kind": "remote", "url": v.srv.URL + "/mcp", "oauth": true}
	for name, over := range map[string]map[string]any{
		"a token as well":              {"auth_secret": "X", "auth_header": "Authorization"},
		"a client secret without id":   {"oauth_client_secret": "NOPE"},
		"settings without oauth":       {"oauth": false, "oauth_client_id": "abc"},
		"a client secret not in vault": {"oauth_client_id": "abc", "oauth_client_secret": "NOPE"},
	} {
		b := map[string]any{}
		for k, x := range body {
			b[k] = x
		}
		for k, x := range over {
			b[k] = x
		}
		if msg := string(m.admin.expect(400, "POST", "/v1/mcp-servers", b)); msg == "" {
			t.Errorf("%s: accepted", name)
		}
	}
	m.dev.expect(403, "POST", "/v1/mcp-servers/vendor/oauth/start", nil)
	m.admin.expect(201, "POST", "/v1/mcp-servers", body)
	if msg := string(m.admin.expect(502, "POST", "/v1/mcp-servers/vendor/discover", nil)); !strings.Contains(msg, "needs sign-in") {
		t.Fatalf("before signing in: %s", msg)
	}

	// Refusals: a callback that is not the browser that started it, an unknown state, and the vendor saying no.
	if got := m.signIn(v, "vendor", func(state string, c *http.Client) string {
		c.Jar = nil // another browser: no cookie
		return m.harness.http.URL + "/v1/mcp/oauth/callback?code=the-code&state=" + state
	}); got != "expired" {
		t.Errorf("a callback from another browser: %q", got)
	}
	if got := m.signIn(v, "vendor", func(state string, c *http.Client) string {
		return m.harness.http.URL + "/v1/mcp/oauth/callback?code=the-code&state=not-a-state"
	}); got != "expired" {
		t.Errorf("an unknown state: %q", got)
	}
	if got := m.signIn(v, "vendor", func(state string, c *http.Client) string {
		return m.harness.http.URL + "/v1/mcp/oauth/callback?error=access_denied&state=" + state
	}); got != "refused" {
		t.Errorf("the vendor refusing: %q", got)
	}
	if got := m.signIn(v, "vendor", func(state string, c *http.Client) string {
		return m.harness.http.URL + "/v1/mcp/oauth/callback?code=a-forged-code&state=" + state
	}); got != "failed" {
		t.Errorf("a code the vendor does not know: %q", got)
	}
	// The page is told why, so a person is not left with only "failed".
	if !strings.Contains(m.lastSignInPage, "why=the+authorization+server+refused") {
		t.Errorf("the failed sign-in gave no reason: %q", m.lastSignInPage)
	}
	v.mu.Lock()
	issued := v.exchanges
	v.mu.Unlock()
	if issued != 0 {
		t.Fatalf("%d tokens were issued by refused callbacks", issued)
	}

	// A sign-in left for more than ten minutes is refused, even from the right browser.
	if got := m.signIn(v, "vendor", func(s string, c *http.Client) string {
		f, _ := m.harness.srv.mcpOAuth.flows.Load(s)
		old := f.(mcpFlow)
		old.expires = time.Now().Add(-time.Second)
		m.harness.srv.mcpOAuth.flows.Store(s, old)
		return m.harness.http.URL + "/v1/mcp/oauth/callback?code=the-code&state=" + s
	}); got != "expired" {
		t.Errorf("an expired sign-in: %q", got)
	}

	// The real thing, and a state cannot be used twice, even by the browser that has the cookie.
	// Atlassian's codes are signed tokens of about 2,300 characters, so a long code must get through.
	v.mu.Lock()
	v.code = strings.Repeat("c", 2400)
	v.mu.Unlock()
	var state string
	var binding string
	if got := m.signIn(v, "vendor", func(s string, c *http.Client) string {
		state = s
		cbURL, _ := url.Parse(m.harness.http.URL + "/v1/mcp/oauth/callback")
		for _, ck := range c.Jar.Cookies(cbURL) {
			if ck.Name == mcpOAuthCookie {
				binding = ck.Value
			}
		}
		return m.harness.http.URL + "/v1/mcp/oauth/callback?code=" + strings.Repeat("c", 2400) + "&state=" + s
	}); got != "ok" {
		t.Fatalf("signing in: %q", got)
	}
	if binding == "" {
		t.Fatal("the browser was given no binding cookie")
	}
	replay, _ := http.NewRequest("GET", m.harness.http.URL+"/v1/mcp/oauth/callback?code=the-code&state="+state, nil)
	replay.AddCookie(&http.Cookie{Name: mcpOAuthCookie, Value: binding})
	if r, err := (&http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(replay); err != nil {
		t.Fatal(err)
	} else {
		r.Body.Close()
		if !strings.Contains(r.Header.Get("Location"), "signin=expired") {
			t.Errorf("a used state was accepted again: %s", r.Header.Get("Location"))
		}
	}
	v.mu.Lock()
	if v.exchanges != 1 || v.registerHit < 1 {
		t.Fatalf("exchanges %d registrations %d", v.exchanges, v.registerHit)
	}
	v.mu.Unlock()

	var srv MCPServer
	json.Unmarshal(m.admin.expect(200, "POST", "/v1/mcp-servers/vendor/discover", nil), &srv)
	if len(srv.Tools) != 1 || srv.SignedInAt == nil {
		t.Fatalf("after signing in: %+v", srv)
	}
	v.mu.Lock()
	last := v.bearers[len(v.bearers)-1]
	v.mu.Unlock()
	if last != "Bearer access-token-one" {
		t.Fatalf("the server was called with %q", last)
	}
	// Tokens are never shown anywhere.
	for _, path := range []string{"/v1/mcp-servers", "/v1/secrets", "/v1/audit"} {
		out := string(m.admin.expect(200, "GET", path, nil))
		if strings.Contains(out, "access-token") || strings.Contains(out, "refresh-token") {
			t.Fatalf("%s shows a token: %s", path, out)
		}
	}
	if _, ok := m.harness.srv.stepSecrets(t.Context())[mcpTokenName("vendor")]; ok {
		t.Fatal("a step can be given the sign-in token")
	}

	// An expiring token is renewed before the call; the refresh token is kept.
	v.mu.Lock()
	v.expiresIn = 3600
	v.mu.Unlock()
	tok, _ := m.harness.srv.internalSecretValue(t.Context(), mcpTokenName("vendor"))
	expired := strings.Replace(tok, `"expires":"`, `"expires":"2001-01-01T00:00:00Z","was":"`, 1)
	if _, _, err := m.harness.srv.putSecret(t.Context(), "test", mcpTokenName("vendor"), expired, ""); err != nil {
		t.Fatal(err)
	}
	m.admin.expect(200, "POST", "/v1/mcp-servers/vendor/discover", nil)
	v.mu.Lock()
	if v.refreshes != 1 || v.bearers[len(v.bearers)-1] != "Bearer access-token-renewed" {
		t.Fatalf("refreshes %d, last bearer %q", v.refreshes, v.bearers[len(v.bearers)-1])
	}
	v.revoked = true
	v.mu.Unlock()

	// Revoked at the vendor: calls fail with what to do, and the server says so.
	expired = strings.Replace(tok, `"expires":"`, `"expires":"2001-01-01T00:00:00Z","was":"`, 1)
	m.harness.srv.putSecret(t.Context(), "test", mcpTokenName("vendor"), expired, "")
	if msg := string(m.admin.expect(502, "POST", "/v1/mcp-servers/vendor/discover", nil)); !strings.Contains(msg, "sign in again") {
		t.Fatalf("after revocation: %s", msg)
	}
	var list struct{ Servers []MCPServer }
	json.Unmarshal(m.admin.expect(200, "GET", "/v1/mcp-servers", nil), &list)
	if list.Servers[0].SignInProblem == "" {
		t.Error("the server does not say its sign-in failed")
	}

	// Disconnect and delete leave nothing behind.
	m.admin.expect(200, "POST", "/v1/mcp-servers/vendor/oauth/disconnect", nil)
	if _, ok := m.harness.srv.internalSecretValue(t.Context(), mcpTokenName("vendor")); ok {
		t.Error("the token survived disconnecting")
	}
	m.harness.srv.putSecret(t.Context(), "test", mcpTokenName("vendor"), "{}", "")
	m.admin.expect(204, "DELETE", "/v1/mcp-servers/vendor", nil)
	if _, ok := m.harness.srv.internalSecretValue(t.Context(), mcpTokenName("vendor")); ok {
		t.Error("the token survived deleting the server")
	}
	_ = time.Second
}
