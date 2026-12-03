package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// oauthStandIn is an MCP server and its authorization server in one: it checks PKCE, the redirect and the resource.
type oauthStandIn struct {
	srv         *httptest.Server
	challenge   string
	noPKCE      bool
	badEndpoint bool
	noRegister  bool
	refreshes   int
	registered  []string
}

func newOAuthStandIn(t *testing.T) *oauthStandIn {
	s := &oauthStandIn{}
	mux := http.NewServeMux()
	s.srv = httptest.NewServer(mux)
	t.Cleanup(s.srv.Close)
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+s.srv.URL+`/.well-known/oauth-protected-resource/mcp"`)
		w.WriteHeader(http.StatusUnauthorized)
	})
	mux.HandleFunc("/.well-known/oauth-protected-resource/mcp", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"resource": s.srv.URL + "/mcp", "authorization_servers": []string{s.srv.URL}, "scopes_supported": []string{"read"}})
	})
	mux.HandleFunc("/.well-known/oauth-authorization-server", func(w http.ResponseWriter, r *http.Request) {
		m := map[string]any{"issuer": s.srv.URL, "authorization_endpoint": s.srv.URL + "/authorize", "token_endpoint": s.srv.URL + "/token",
			"code_challenge_methods_supported": []string{"S256"}}
		if !s.noRegister {
			m["registration_endpoint"] = s.srv.URL + "/register"
		}
		if s.noPKCE {
			m["code_challenge_methods_supported"] = []string{"plain"}
		}
		if s.badEndpoint {
			m["token_endpoint"] = "http://tokens.example.com/token"
		}
		json.NewEncoder(w).Encode(m)
	})
	mux.HandleFunc("/register", func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			RedirectURIs []string `json:"redirect_uris"`
			Method       string   `json:"token_endpoint_auth_method"`
		}
		json.NewDecoder(r.Body).Decode(&b)
		s.registered = b.RedirectURIs
		if b.Method != "none" {
			w.WriteHeader(400)
			return
		}
		w.WriteHeader(201)
		json.NewEncoder(w).Encode(map[string]any{"client_id": "client-1"})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		fail := func(e string) { w.WriteHeader(400); json.NewEncoder(w).Encode(map[string]any{"error": e}) }
		if r.PostForm.Get("resource") != s.srv.URL+"/mcp" {
			fail("invalid_target")
			return
		}
		switch r.PostForm.Get("grant_type") {
		case "authorization_code":
			h := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
			if base64.RawURLEncoding.EncodeToString(h[:]) != s.challenge || r.PostForm.Get("redirect_uri") != "http://127.0.0.1/cb" || r.PostForm.Get("code") != "good-code" {
				fail("invalid_grant")
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"access_token": "access-1", "refresh_token": "refresh-1", "expires_in": 3600, "token_type": "Bearer"})
		case "refresh_token":
			s.refreshes++
			if r.PostForm.Get("refresh_token") != "refresh-1" {
				fail("invalid_grant")
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"access_token": "access-2", "expires_in": 3600, "token_type": "bearer"})
		}
	})
	return s
}

func TestOAuthDiscoverRegisterSignInAndRefresh(t *testing.T) {
	s := newOAuthStandIn(t)
	ctx := context.Background()
	hc := http.DefaultClient
	m, err := Discover(ctx, hc, s.srv.URL+"/mcp")
	if err != nil || m.TokenEndpoint != s.srv.URL+"/token" || m.Resource != s.srv.URL+"/mcp" || m.Scopes != "read" {
		t.Fatalf("Discover = %+v, %v", m, err)
	}
	id, err := Register(ctx, hc, m, "http://127.0.0.1/cb", "Forgeline")
	if err != nil || id != "client-1" || len(s.registered) != 1 || s.registered[0] != "http://127.0.0.1/cb" {
		t.Fatalf("Register = %q, %v (%v)", id, err, s.registered)
	}
	verifier, challenge := PKCE()
	s.challenge = challenge
	u, _ := url.Parse(AuthURL(m, id, "http://127.0.0.1/cb", "st", challenge, "read"))
	q := u.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") != challenge || q.Get("resource") != m.Resource || q.Get("state") != "st" || q.Get("redirect_uri") != "http://127.0.0.1/cb" {
		t.Fatalf("authorization address: %v", q)
	}
	now := time.Now()
	if _, err := Exchange(ctx, hc, m, id, "", "good-code", "a-different-verifier", "http://127.0.0.1/cb", now); err == nil {
		t.Fatal("a code was accepted with the wrong PKCE verifier")
	}
	if _, err := Exchange(ctx, hc, m, id, "", "good-code", verifier, "http://127.0.0.1/other", now); err == nil {
		t.Fatal("a code was accepted for a different redirect address")
	}
	tok, err := Exchange(ctx, hc, m, id, "", "good-code", verifier, "http://127.0.0.1/cb", now)
	if err != nil || tok.Access != "access-1" || tok.Refresh != "refresh-1" || tok.Expiring(now) || !tok.Expiring(now.Add(3541*time.Second)) {
		t.Fatalf("Exchange = %+v, %v", tok, err)
	}
	tok2, err := Refresh(ctx, hc, m, id, "", tok, now)
	if err != nil || tok2.Access != "access-2" || tok2.Refresh != "refresh-1" {
		t.Fatalf("Refresh = %+v, %v (the old refresh token must be kept when none is sent)", tok2, err)
	}
	if _, err := Refresh(ctx, hc, m, id, "", Token{Access: "x"}, now); err == nil {
		t.Fatal("refreshing without a refresh token worked")
	}
}

func TestOAuthDiscoverRefusesWhatIsNotSafe(t *testing.T) {
	for name, set := range map[string]func(*oauthStandIn){
		"no PKCE":                           func(s *oauthStandIn) { s.noPKCE = true },
		"a token address that is not https": func(s *oauthStandIn) { s.badEndpoint = true },
	} {
		s := newOAuthStandIn(t)
		set(s)
		if _, err := Discover(context.Background(), http.DefaultClient, s.srv.URL+"/mcp"); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	s := newOAuthStandIn(t)
	s.noRegister = true
	m, err := Discover(context.Background(), http.DefaultClient, s.srv.URL+"/mcp")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Register(context.Background(), http.DefaultClient, m, "http://127.0.0.1/cb", "x"); err == nil || !strings.Contains(err.Error(), "client id") {
		t.Fatalf("Register without an endpoint: %v", err)
	}
	if _, err := Discover(context.Background(), http.DefaultClient, "http://mcp.example.com/mcp"); err == nil {
		t.Fatal("a plain-http server address was accepted")
	}
	if _, err := Discover(context.Background(), http.DefaultClient, newOAuthStandIn(t).srv.URL+"/nothing"); err == nil {
		t.Fatal("a server with no sign-in metadata was accepted")
	}
}

func TestReadScopesDropsEverythingThatChangesThings(t *testing.T) {
	atlassian := "read:me read:account offline_access email read:jira:agent-interface write:jira:agent-interface search:jira:agent-interface " +
		"delete:jira:agent-interface manage:jira:agent-interface read:confluence:agent-interface write:confluence:agent-interface search:rovo:agent-interface " +
		"read:all:twg write:all:twg read:bitbucket:agent-interface write:bitbucket:agent-interface"
	want := "read:me read:account offline_access email read:jira:agent-interface search:jira:agent-interface read:confluence:agent-interface search:rovo:agent-interface read:all:twg read:bitbucket:agent-interface"
	if got := ReadScopes(atlassian); got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	// Other vendors' spellings.
	if got := ReadScopes("channels:read chat:write files:write groups:history admin.users:read users:read.email"); got != "channels:read groups:history users:read.email" {
		t.Errorf("slack-like: %q", got)
	}
	if got := ReadScopes(""); got != "" {
		t.Errorf("empty: %q", got)
	}
}
