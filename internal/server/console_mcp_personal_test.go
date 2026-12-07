package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/forgelinehq/forgeline/internal/authn"
	"github.com/forgelinehq/forgeline/internal/mcp"
)

// seedLink files a token the way a person's sign-in does, without the browser round trip.
func seedLink(t *testing.T, s *Server, server, person, access string) {
	t.Helper()
	ctx := context.Background()
	tok := mcp.Token{Access: access, Expires: time.Now().Add(time.Hour)}
	if err := s.putMCPTokenAs(ctx, person, mcpPersonalTokenName(server, person), tok); err != nil {
		t.Fatal(err)
	}
	if err := s.docs.Put(ctx, kindMCPOAuth, mcpPersonalID(server, person), mcpConnection{At: time.Now().UTC(), By: person}); err != nil {
		t.Fatal(err)
	}
}

func asPerson(id string, interactive bool) context.Context {
	ctx := context.WithValue(context.Background(), principalKey{}, Principal{Name: id, UserID: id, Role: authn.Developer})
	if interactive {
		ctx = withPersonalAllowed(ctx)
	}
	return ctx
}

func TestPersonalConnectionsAreUsedOnlyByTheirOwnerInTheAssistant(t *testing.T) {
	m := newMCPHarness(t)
	s := m.harness.srv
	ctx := context.Background()
	// The org connection, and Alice's and Bob's own.
	if err := s.saveMCPToken(ctx, "admin", "vendor", mcp.Token{Access: "org-token", Expires: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	s.docs.Put(ctx, kindMCPOAuth, "vendor", mcpConnection{At: time.Now().UTC()})
	seedLink(t, s, "vendor", "alice", "alice-token")
	seedLink(t, s, "vendor", "bob", "bob-token")
	srv := func(identity string) MCPServer {
		return MCPServer{ID: "vendor", Name: "Vendor", Kind: mcpRemote, OAuth: true, Identity: identity}
	}
	bearer := func(identity string, c context.Context) (string, error) { return s.mcpBearerFor(c, srv(identity)) }

	type want struct {
		name     string
		identity string
		ctx      context.Context
		token    string // the bearer, or "" for a refusal
	}
	agentCtx := context.WithValue(asPerson("alice", true), agentScopeKey{}, &agentScope{agentName: "Triage", tools: map[string]bool{}})
	for _, c := range []want{
		{"org server: the org token for anyone", "org", asPerson("alice", true), "org-token"},
		{"an old server with no identity keeps the org token", "", asPerson("bob", true), "org-token"},
		{"personal: Alice's own token for Alice", "personal", asPerson("alice", true), "alice-token"},
		{"personal: Bob's own token for Bob, not Alice's", "personal", asPerson("bob", true), "bob-token"},
		{"personal: somebody with no link is refused, with no fallback", "personal", asPerson("carol", true), ""},
		{"personal: an unattended run is refused", "personal", asPerson("alice", false), ""},
		{"personal: an agent called by Alice is refused", "personal", agentCtx, ""},
		{"personal: no person at all (the shared token) is refused", "personal", withPersonalAllowed(context.WithValue(context.Background(), principalKey{}, Principal{Name: "token"})), ""},
		{"either: Alice in the assistant uses her own", "either", asPerson("alice", true), "alice-token"},
		{"either: an unattended run keeps the org connection", "either", asPerson("alice", false), "org-token"},
		{"either: an agent keeps the org connection", "either", agentCtx, "org-token"},
		{"either: a person with no link is told to connect, not given the org token", "either", asPerson("carol", true), ""},
	} {
		got, err := bearer(c.identity, c.ctx)
		if c.token == "" {
			var need errMCPSignIn
			if err == nil || got != "" || !errors.As(err, &need) {
				t.Errorf("%s: got %q, %v", c.name, got, err)
			}
			continue
		}
		if err != nil || got != c.token {
			t.Errorf("%s: got %q, %v; want %q", c.name, got, err, c.token)
		}
	}

	// A person's token is unreadable by anyone through the secrets list, and not a step secret.
	for name := range s.stepSecrets(ctx) {
		if strings.Contains(name, "alice") || strings.HasPrefix(name, "mcp.") {
			t.Errorf("a connection token is offered to steps: %s", name)
		}
	}
	if list := string(m.admin.expect(200, "GET", "/v1/secrets", nil)); strings.Contains(list, "mcp.oauth") || strings.Contains(list, "alice-token") {
		t.Errorf("the secrets list shows a connection: %s", list)
	}

	// Removing the server, or the person, takes the links with it.
	s.forgetPersonLinks(ctx, "bob")
	if _, err := bearer("personal", asPerson("bob", true)); err == nil {
		t.Error("Bob's link survived Bob being removed")
	}
	if got, err := bearer("personal", asPerson("alice", true)); err != nil || got != "alice-token" {
		t.Errorf("removing Bob touched Alice: %q, %v", got, err)
	}
	s.forgetMCPSignIn(ctx, "vendor")
	if _, err := bearer("personal", asPerson("alice", true)); err == nil {
		t.Error("Alice's link survived the server's sign-in being removed")
	}
}

func TestMyConnectionsAndIdentityAreChecked(t *testing.T) {
	m := newMCPHarness(t)
	v := newOAuthVendor(t)
	body := func(identity string) map[string]any {
		return map[string]any{"id": "vendor", "name": "Vendor", "kind": "remote", "url": v.srv.URL + "/mcp", "oauth": true, "identity": identity}
	}
	m.admin.expect(400, "POST", "/v1/mcp-servers", body("everyone"))
	b := body("personal")
	b["oauth"], b["auth_secret"] = false, "X"
	m.admin.expect(400, "POST", "/v1/mcp-servers", b)
	m.dev.expect(403, "POST", "/v1/mcp-servers", body("personal"))
	m.admin.expect(201, "POST", "/v1/mcp-servers", body("personal"))

	// A person sees the server and that they are not linked; nobody else's link, token or account name is shown.
	var mine []myConnection
	json.Unmarshal(m.dev.expect(200, "GET", "/v1/my-connections", nil), &mine)
	if len(mine) != 1 || mine[0].ID != "vendor" || mine[0].Linked || mine[0].Identity != "personal" {
		t.Fatalf("my connections: %+v", mine)
	}
	m.v.expect(403, "GET", "/v1/my-connections", nil) // a viewer has none
	seedLink(t, m.harness.srv, "vendor", "dev", "dev-token")
	raw := string(m.dev.expect(200, "GET", "/v1/my-connections", nil))
	if strings.Contains(raw, "dev-token") || !strings.Contains(raw, `"linked":true`) {
		t.Errorf("a token in the list: %s", raw)
	}
	// An administrator cannot make the shared connection of a server that is personal only.
	if msg := string(m.admin.expect(400, "POST", "/v1/mcp-servers/vendor/oauth/start", nil)); !strings.Contains(msg, "each person's own account") {
		t.Errorf("shared sign-in on a personal server: %s", msg)
	}
	// Disconnecting removes only the asker's own link.
	seedLink(t, m.harness.srv, "vendor", "grace", "grace-token")
	m.dev.expect(204, "POST", "/v1/mcp-servers/vendor/oauth/disconnect-mine", nil)
	if _, err := m.harness.srv.mcpBearerFor(asPerson("grace", true), MCPServer{ID: "vendor", Kind: mcpRemote, OAuth: true, Identity: "personal"}); err != nil {
		t.Errorf("one person disconnecting removed another's link: %v", err)
	}
	m.dev.expect(404, "POST", "/v1/mcp-servers/vendor/oauth/disconnect-mine", nil)
}

// A person's own sign-in through the real endpoints: the token lands under them, the server's own sign-in state is
// untouched, and the page they come back to is their own.
func TestPersonalSignInThroughTheEndpoints(t *testing.T) {
	m := newMCPHarness(t)
	v := newOAuthVendor(t)
	m.admin.expect(201, "POST", "/v1/mcp-servers", map[string]any{"id": "vendor", "name": "Vendor", "kind": "remote", "url": v.srv.URL + "/mcp", "oauth": true, "identity": "either"})
	m.v.expect(403, "POST", "/v1/mcp-servers/vendor/oauth/start-mine", nil)
	req, _ := http.NewRequest("POST", m.harness.http.URL+"/v1/mcp-servers/vendor/oauth/start-mine", nil)
	req.Header.Set(csrfHeader, "1")
	req.Header.Set("Origin", m.harness.http.URL)
	res, err := m.dev.c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("start-mine = %d: %s", res.StatusCode, body)
	}
	var out struct{ URL string }
	json.Unmarshal(body, &out)
	u, _ := url.Parse(out.URL)
	v.mu.Lock()
	v.challenge = u.Query().Get("code_challenge")
	v.mu.Unlock()
	client := &http.Client{Jar: m.dev.c.Jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	r, err := client.Get(m.harness.http.URL + "/v1/mcp/oauth/callback?code=the-code&state=" + u.Query().Get("state"))
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if loc := r.Header.Get("Location"); !strings.HasPrefix(loc, "/#/my-connections?signin=ok") {
		t.Fatalf("the person came back to %q", loc)
	}
	var mine []myConnection
	json.Unmarshal(m.dev.expect(200, "GET", "/v1/my-connections", nil), &mine)
	if len(mine) != 1 || !mine[0].Linked {
		t.Fatalf("after signing in: %+v", mine)
	}
	// The server itself is still not signed in with an org connection.
	var srv MCPServer
	m.harness.srv.docs.Get(context.Background(), kindMCPServer, "vendor", &srv)
	if srv.SignedInAt != nil {
		t.Error("a person's own sign-in marked the server as signed in for everyone")
	}
	if _, err := m.harness.srv.mcpOAuthToken(context.Background(), srv); err == nil {
		t.Error("a person's own sign-in gave the org connection a token")
	}
	// Another person has no link, and the dev's disconnect works.
	m.admin.expect(200, "GET", "/v1/my-connections", nil)
	m.dev.expect(204, "POST", "/v1/mcp-servers/vendor/oauth/disconnect-mine", nil)
}
