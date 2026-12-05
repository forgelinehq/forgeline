package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The administrator gives an address; Forgeline works out how to connect, as other MCP clients do.
func TestMCPProbeFindsTheKindOfSignIn(t *testing.T) {
	m := newMCPHarness(t)
	open := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-06-18","capabilities":{},"serverInfo":{"name":"x","version":"1"}}}`))
	}))
	defer open.Close()
	bearer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="api"`)
		w.WriteHeader(401)
	}))
	defer bearer.Close()
	basic := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("WWW-Authenticate", `Basic realm="jenkins"`)
		w.WriteHeader(401)
	}))
	defer basic.Close()
	notMCP := httptest.NewServer(http.NotFoundHandler())
	defer notMCP.Close()
	auto := newOAuthVendor(t)
	manual := newOAuthVendor(t)
	manual.noRegistration = true

	probe := func(want int, url string, private bool) map[string]any {
		t.Helper()
		var out map[string]any
		json.Unmarshal(m.admin.expect(want, "POST", "/v1/mcp/probe", map[string]any{"url": url, "allow_private": private}), &out)
		return out
	}
	found := func(url string) map[string]any {
		t.Helper()
		p, _ := probe(200, url, true)["probe"].(map[string]any)
		return p
	}
	if p := found(open.URL + "/mcp"); p["auth"] != "none" {
		t.Errorf("a server that answers without credentials: %v", p)
	}
	if p := found(bearer.URL + "/mcp"); p["auth"] != "token" || p["scheme"] != "Bearer" {
		t.Errorf("a server that wants a bearer token: %v", p)
	}
	if p := found(basic.URL + "/mcp"); p["auth"] != "token" || p["scheme"] != "Basic" {
		t.Errorf("a server that wants Basic: %v", p)
	}
	if p := found(auto.srv.URL + "/mcp"); p["auth"] != "oauth" || p["registration"] != "automatic" || !strings.Contains(p["scopes"].(string), "write:items") {
		t.Errorf("a server with a sign-in page that registers clients: %v", p)
	}
	if p := found(manual.srv.URL + "/mcp"); p["auth"] != "oauth" || p["registration"] != "client_id" {
		t.Errorf("a server whose sign-in needs an app: %v", p)
	}
	if auto.registerHit != 0 {
		t.Error("probing registered Forgeline with the vendor; only signing in should")
	}
	probe(502, notMCP.URL+"/mcp", true)
	probe(400, "http://example.com/mcp", false)      // plain http without the private-network box
	probe(400, "ftp://example.com/mcp", false)       // not a web address
	probe(400, "https://user:pw@example.com", false) // credentials in the address
	m.dev.expect(403, "POST", "/v1/mcp/probe", map[string]any{"url": open.URL + "/mcp", "allow_private": true})
	if a := string(m.admin.expect(200, "GET", "/v1/audit?action=mcp.server.probe", nil)); !strings.Contains(a, "found oauth") {
		t.Errorf("probes are not audited: %s", a)
	}
}

func TestMCPIDFromHost(t *testing.T) {
	for host, want := range map[string]string{"mcp.atlassian.com": "atlassian", "mcp.slack.com": "slack", "api.githubcopilot.com": "githubcopilot",
		"learn.microsoft.com": "learn-microsoft", "localhost": "localhost", "127.0.0.1": "server-127-0-0", "mcp.a.very.long.vendor.name.example.com": "a-very-long-vendor-name-exampl"} {
		if id, _ := mcpIDFromHost(host); id != want || !mcpServerIDRE.MatchString(id) {
			t.Errorf("%s -> %q, want %q", host, id, want)
		}
	}
}
