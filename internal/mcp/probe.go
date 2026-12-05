package mcp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// Probe is what an MCP server's address says about how to connect to it, found the way other MCP clients do it: one
// request without credentials, and the answer decides. The administrator gives an address, not an authentication type.
type Probe struct {
	// Auth is "none" (the server answered without credentials), "oauth" (it points to an authorization server) or
	// "token" (it wants a header such as a bearer token and does not offer a sign-in page).
	Auth   string `json:"auth"`
	Scheme string `json:"scheme,omitempty"` // token: the scheme the server asked for (Bearer or Basic)
	// Registration, for oauth: "automatic" when Forgeline can register itself with the authorization server, or
	// "client_id" when the administrator must bring an app (a client id, and a secret if the vendor gives one).
	Registration  string `json:"registration,omitempty"`
	Scopes        string `json:"scopes,omitempty"`        // oauth: what the server asks for, or advertises
	Authorization string `json:"authorization,omitempty"` // oauth: the host that signs people in
	Note          string `json:"note,omitempty"`
}

// ProbeServer asks the server at serverURL how it wants to be reached. An error means it could not be reached or did not
// answer like an MCP server; hc decides where connections may go.
func ProbeServer(ctx context.Context, hc *http.Client, serverURL string) (Probe, error) {
	var p Probe
	status, challenge, err := firstAnswer(ctx, hc, serverURL)
	if err != nil {
		return p, err
	}
	switch {
	case status >= 200 && status < 300:
		p.Auth = "none"
		return p, nil
	case status != http.StatusUnauthorized && status != http.StatusForbidden:
		return p, fmt.Errorf("this address did not answer like an MCP server (HTTP %d); check it, and that it is the server's MCP address", status)
	}
	m, derr := Discover(ctx, hc, serverURL)
	if derr == nil {
		p.Auth, p.Authorization, p.Scopes = "oauth", hostOf(m.AuthorizationEndpoint), m.Scopes
		if m.ChallengeScope != "" {
			p.Scopes = m.ChallengeScope
		}
		p.Registration = "client_id"
		if m.RegistrationEndpoint != "" {
			p.Registration = "automatic"
		}
		return p, nil
	}
	// No sign-in page is on offer. A server that says Basic wants user:password-style credentials; anything else a token.
	p.Auth, p.Scheme = "token", "Bearer"
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(challenge)), "basic") {
		p.Scheme = "Basic"
	}
	if !strings.Contains(derr.Error(), "does not say how to sign in") {
		p.Note = "It asks for credentials, but its sign-in could not be read (" + derr.Error() + "), so a token is offered instead."
	}
	return p, nil
}

// firstAnswer sends the request every client starts with, no credentials, and returns the status and the server's
// WWW-Authenticate header.
func firstAnswer(ctx context.Context, hc *http.Client, serverURL string) (int, string, error) {
	if !secureURL(serverURL) {
		return 0, "", errors.New("the address must be https (plain http only for this machine)")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, serverURL, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"forgeline","version":"1"}}}`))
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	res, err := hc.Do(req)
	if err != nil {
		return 0, "", fmt.Errorf("could not reach %s: %v", hostOf(serverURL), err)
	}
	defer res.Body.Close()
	io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
	return res.StatusCode, strings.Join(res.Header.Values("WWW-Authenticate"), ", "), nil
}
