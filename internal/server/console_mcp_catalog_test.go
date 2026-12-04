package server

import (
	"context"
	"encoding/json"
	"github.com/forgelinehq/forgeline/internal/mcp"
	"net/url"
	"strings"
	"testing"
)

// Every entry must be addable as it stands (or say it needs sign-in that does not exist yet), point at the vendor's
// documentation, and never carry anything that grants a tool.
func TestMCPCatalogEntriesAreSound(t *testing.T) {
	m := newMCPHarness(t)
	var got struct{ Connectors []Connector }
	json.Unmarshal(m.admin.expect(200, "GET", "/v1/mcp-catalog", nil), &got)
	if len(got.Connectors) < 5 {
		t.Fatalf("catalog has %d entries", len(got.Connectors))
	}
	m.dev.expect(403, "GET", "/v1/mcp-catalog", nil)
	ids := map[string]bool{}
	for _, c := range got.Connectors {
		if ids[c.ID] || !mcpServerIDRE.MatchString(c.ID) {
			t.Errorf("%s: id repeated or not a valid server id", c.ID)
		}
		ids[c.ID] = true
		if u, err := url.Parse(c.Docs); err != nil || u.Scheme != "https" || u.Host == "" {
			t.Errorf("%s: docs %q is not an https link", c.ID, c.Docs)
		}
		if c.Summary == "" || c.Name == "" {
			t.Errorf("%s: needs a name and a summary", c.ID)
		}
		switch c.Auth {
		case "none", "token", "oauth":
		default:
			t.Errorf("%s: auth %q", c.ID, c.Auth)
		}
		if c.Available != (c.Checked != "" || c.Untested) {
			t.Errorf("%s: available = %v but checked = %q and untested = %v; only a checked entry, or one marked untested, may be offered", c.ID, c.Available, c.Checked, c.Untested)
		}
		if c.Untested && c.Checked != "" {
			t.Errorf("%s: marked untested although it has a checked date", c.ID)
		}
		if c.Scopes != "" && mcp.ReadScopes(c.Scopes) != c.Scopes {
			t.Errorf("%s: scopes %q include one that changes things", c.ID, c.Scopes)
		}
		if !c.Available {
			continue
		}
		// What the form would send must pass the same checks as a hand-typed server.
		req := mcpServerRequest{ID: c.ID, Name: c.Name, Kind: c.Kind, Builtin: c.Builtin, URL: c.URL, AllowPrivate: c.AllowPrivate}
		req.OAuth, req.OAuthScopes = c.Auth == "oauth", c.Scopes
		if c.Auth == "token" {
			if (c.AuthHeader == "" && c.Kind != mcpBuiltin) || c.TokenHelp == "" {
				t.Errorf("%s: a token entry needs the header and help text", c.ID)
			}
			m.admin.expect(201, "PUT", "/v1/secrets/CAT_"+strings.ToUpper(strings.ReplaceAll(c.ID, "-", "_")), map[string]any{"value": "tok-0123456789abcdef"})
			req.AuthSecret, req.AuthHeader, req.AuthScheme = "CAT_"+strings.ToUpper(strings.ReplaceAll(c.ID, "-", "_")), c.AuthHeader, c.AuthScheme
		}
		if msg := m.harness.srv.checkMCPServer(context.Background(), req); msg != "" {
			t.Errorf("%s: the form's request is refused: %s", c.ID, msg)
		}
	}
	// An entry never turns anything on: the server it makes has no enabled tool until someone does.
	for _, c := range got.Connectors {
		if strings.Contains(strings.ToLower(string(connectorCatalogJSON)), `"enabled"`) {
			t.Fatalf("%s: the catalog carries an enabled field; entries grant nothing", c.ID)
		}
	}
}
