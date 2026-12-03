package mcp

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// OAuth for remote MCP servers (design note 060), following the MCP authorization specification: the server's
// protected-resource metadata names its authorization server, whose metadata gives the endpoints; the client is
// registered dynamically when the server allows it (otherwise the administrator brings a client id); the sign-in uses
// PKCE (S256) and names the resource the token is for. Every request goes through the http.Client the caller gives,
// which decides where connections may go.

const maxOAuthBody = 256 << 10

// OAuthMeta is what Forgeline needs to know about an authorization server.
type OAuthMeta struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	RegistrationEndpoint  string `json:"registration_endpoint,omitempty"`
	Resource              string `json:"resource"`         // what the token is for (the MCP server's canonical address)
	Scopes                string `json:"scopes,omitempty"` // space separated, from the server's metadata
}

// Token is a signed-in session with a server.
type Token struct {
	Access  string    `json:"access_token"`
	Refresh string    `json:"refresh_token,omitempty"`
	Expires time.Time `json:"expires,omitempty"`
	Scope   string    `json:"scope,omitempty"`
}

// Expiring says whether the access token is gone or about to be.
func (t Token) Expiring(now time.Time) bool {
	return t.Access == "" || !t.Expires.IsZero() && now.Add(60*time.Second).After(t.Expires)
}

func getJSON(ctx context.Context, hc *http.Client, u string, out any) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Accept", "application/json")
	res, err := hc.Do(req)
	if err != nil {
		return 0, fmt.Errorf("could not reach %s: %v", hostOf(u), err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
		return res.StatusCode, nil
	}
	return res.StatusCode, json.NewDecoder(io.LimitReader(res.Body, maxOAuthBody)).Decode(out)
}

func hostOf(u string) string {
	p, err := url.Parse(u)
	if err != nil {
		return "the server"
	}
	return p.Host
}

// secureURL accepts an https address, or http only for this machine (for tests and local servers).
func secureURL(u string) bool {
	p, err := url.Parse(u)
	if err != nil || p.Host == "" || p.User != nil || p.Fragment != "" {
		return false
	}
	if p.Scheme == "https" {
		return true
	}
	h := p.Hostname()
	return p.Scheme == "http" && (h == "localhost" || h == "127.0.0.1" || h == "::1")
}

// wellKnown builds the metadata address for an issuer or resource: the well-known part goes between the host and the path.
func wellKnown(base, suffix string) string {
	p, err := url.Parse(base)
	if err != nil {
		return ""
	}
	path := strings.TrimRight(p.Path, "/")
	return p.Scheme + "://" + p.Host + "/.well-known/" + suffix + path
}

// Discover finds the authorization server of an MCP server. serverURL is the address the administrator gave.
func Discover(ctx context.Context, hc *http.Client, serverURL string) (OAuthMeta, error) {
	var m OAuthMeta
	if !secureURL(serverURL) {
		return m, errors.New("the server's address must be https")
	}
	// The server says where its metadata is when it refuses an unsigned request; otherwise use the standard place.
	prmURL := ""
	if req, err := http.NewRequestWithContext(ctx, http.MethodPost, serverURL, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"forgeline","version":"1"}}}`)); err == nil {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if res, err := hc.Do(req); err == nil {
			io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
			res.Body.Close()
			if res.StatusCode == http.StatusUnauthorized {
				prmURL = paramOf(res.Header.Get("WWW-Authenticate"), "resource_metadata")
			}
		}
	}
	var prm struct {
		Resource             string   `json:"resource"`
		AuthorizationServers []string `json:"authorization_servers"`
		Scopes               []string `json:"scopes_supported"`
	}
	candidates := []string{prmURL, wellKnown(serverURL, "oauth-protected-resource")}
	found := false
	for _, c := range candidates {
		if c == "" || !secureURL(c) {
			continue
		}
		if st, err := getJSON(ctx, hc, c, &prm); err != nil {
			return m, err
		} else if st == http.StatusOK && len(prm.AuthorizationServers) > 0 {
			found = true
			break
		}
	}
	if !found {
		return m, errors.New("this server does not say how to sign in (no protected-resource metadata); it may use a token instead")
	}
	issuer := prm.AuthorizationServers[0]
	if !secureURL(issuer) {
		return m, errors.New("the server's authorization server is not an https address")
	}
	m.Resource = prm.Resource
	if m.Resource == "" {
		m.Resource = serverURL
	}
	m.Scopes = strings.Join(prm.Scopes, " ")
	var as struct {
		OAuthMeta
		Methods []string `json:"code_challenge_methods_supported"`
	}
	ok := false
	for _, c := range []string{wellKnown(issuer, "oauth-authorization-server"), wellKnown(issuer, "openid-configuration"), strings.TrimRight(issuer, "/") + "/.well-known/openid-configuration"} {
		if st, err := getJSON(ctx, hc, c, &as); err != nil {
			return m, err
		} else if st == http.StatusOK && as.AuthorizationEndpoint != "" && as.TokenEndpoint != "" {
			ok = true
			break
		}
	}
	if !ok {
		return m, errors.New("the authorization server's metadata could not be read")
	}
	s256 := false
	for _, x := range as.Methods {
		s256 = s256 || x == "S256"
	}
	if !s256 {
		return m, errors.New("the authorization server does not offer PKCE (S256), which Forgeline requires")
	}
	for _, u := range []string{as.AuthorizationEndpoint, as.TokenEndpoint} {
		if !secureURL(u) {
			return m, fmt.Errorf("the authorization server uses an address that is not https: %s", hostOf(u))
		}
	}
	if as.RegistrationEndpoint != "" && !secureURL(as.RegistrationEndpoint) {
		as.RegistrationEndpoint = ""
	}
	m.Issuer, m.AuthorizationEndpoint, m.TokenEndpoint, m.RegistrationEndpoint = as.Issuer, as.AuthorizationEndpoint, as.TokenEndpoint, as.RegistrationEndpoint
	return m, nil
}

// paramOf reads one quoted parameter from a WWW-Authenticate header.
func paramOf(header, name string) string {
	i := strings.Index(header, name+"=\"")
	if i < 0 {
		return ""
	}
	rest := header[i+len(name)+2:]
	if j := strings.IndexByte(rest, '"'); j >= 0 {
		return rest[:j]
	}
	return ""
}

// Register creates a public client with the authorization server (RFC 7591).
func Register(ctx context.Context, hc *http.Client, m OAuthMeta, redirect, name string) (string, error) {
	if m.RegistrationEndpoint == "" {
		return "", errors.New("this authorization server does not register clients automatically; create an app with the vendor and give its client id")
	}
	body, _ := json.Marshal(map[string]any{"client_name": name, "redirect_uris": []string{redirect}, "grant_types": []string{"authorization_code", "refresh_token"},
		"response_types": []string{"code"}, "token_endpoint_auth_method": "none"})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.RegistrationEndpoint, strings.NewReader(string(body)))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	res, err := hc.Do(req)
	if err != nil {
		return "", fmt.Errorf("could not reach %s: %v", hostOf(m.RegistrationEndpoint), err)
	}
	defer res.Body.Close()
	var out struct {
		ClientID string `json:"client_id"`
	}
	if res.StatusCode/100 != 2 || json.NewDecoder(io.LimitReader(res.Body, maxOAuthBody)).Decode(&out) != nil || out.ClientID == "" {
		return "", fmt.Errorf("the authorization server refused to register Forgeline (status %d)", res.StatusCode)
	}
	return out.ClientID, nil
}

// PKCE makes a verifier and its S256 challenge.
func PKCE() (verifier, challenge string) {
	b := make([]byte, 32)
	rand.Read(b)
	verifier = base64.RawURLEncoding.EncodeToString(b)
	h := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(h[:])
}

// AuthURL is where the administrator signs in.
func AuthURL(m OAuthMeta, clientID, redirect, state, challenge, scope string) string {
	q := url.Values{"response_type": {"code"}, "client_id": {clientID}, "redirect_uri": {redirect}, "state": {state},
		"code_challenge": {challenge}, "code_challenge_method": {"S256"}, "resource": {m.Resource}}
	if scope != "" {
		q.Set("scope", scope)
	}
	sep := "?"
	if strings.Contains(m.AuthorizationEndpoint, "?") {
		sep = "&"
	}
	return m.AuthorizationEndpoint + sep + q.Encode()
}

func tokenRequest(ctx context.Context, hc *http.Client, m OAuthMeta, form url.Values, clientSecret string, now time.Time) (Token, error) {
	form.Set("resource", m.Resource)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return Token{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if clientSecret != "" {
		req.SetBasicAuth(url.QueryEscape(form.Get("client_id")), url.QueryEscape(clientSecret))
		form.Del("client_id")
		req.Body = io.NopCloser(strings.NewReader(form.Encode()))
		req.ContentLength = int64(len(form.Encode()))
	}
	res, err := hc.Do(req)
	if err != nil {
		return Token{}, fmt.Errorf("could not reach %s: %v", hostOf(m.TokenEndpoint), err)
	}
	defer res.Body.Close()
	var out struct {
		Access  string `json:"access_token"`
		Refresh string `json:"refresh_token"`
		Expires int    `json:"expires_in"`
		Scope   string `json:"scope"`
		Type    string `json:"token_type"`
		Error   string `json:"error"`
	}
	err = json.NewDecoder(io.LimitReader(res.Body, maxOAuthBody)).Decode(&out)
	if res.StatusCode != http.StatusOK || err != nil || out.Access == "" {
		reason := out.Error
		if reason == "" {
			reason = fmt.Sprintf("status %d", res.StatusCode)
		}
		return Token{}, fmt.Errorf("the authorization server refused the sign-in: %s", reason)
	}
	if t := strings.ToLower(out.Type); t != "" && t != "bearer" {
		return Token{}, fmt.Errorf("the authorization server issued a %q token; only bearer tokens are supported", out.Type)
	}
	t := Token{Access: out.Access, Refresh: out.Refresh, Scope: out.Scope}
	if out.Expires > 0 {
		t.Expires = now.Add(time.Duration(out.Expires) * time.Second)
	}
	return t, nil
}

var changesWords = map[string]bool{"write": true, "delete": true, "manage": true, "admin": true, "update": true, "create": true, "edit": true,
	"modify": true, "remove": true, "post": true, "send": true, "publish": true, "full": true, "all": false}

// ReadScopes keeps, from a space-separated list of scopes a server advertises, the ones that do not change anything:
// a scope is dropped when any word in its name (split on : . _ - /) says write, delete, manage, admin, update, create,
// edit, modify, remove, post, send, publish or full. Forgeline asks for these when nobody chose scopes, so a sign-in
// never grants more than the read-only tools can use (note 060). It is a filter by name, so it can keep a scope that does
// write under a name that does not say so; the administrator sets the scopes by hand where that matters.
func ReadScopes(advertised string) string {
	var keep []string
	for _, sc := range strings.Fields(advertised) {
		drop := false
		for _, w := range strings.FieldsFunc(strings.ToLower(sc), func(r rune) bool { return strings.ContainsRune(":._-/", r) }) {
			if changesWords[w] {
				drop = true
			}
		}
		if !drop {
			keep = append(keep, sc)
		}
	}
	return strings.Join(keep, " ")
}

// Exchange trades the code from the redirect for a token.
func Exchange(ctx context.Context, hc *http.Client, m OAuthMeta, clientID, clientSecret, code, verifier, redirect string, now time.Time) (Token, error) {
	return tokenRequest(ctx, hc, m, url.Values{"grant_type": {"authorization_code"}, "code": {code}, "code_verifier": {verifier},
		"redirect_uri": {redirect}, "client_id": {clientID}}, clientSecret, now)
}

// Refresh gets a new access token. A server that does not send a new refresh token keeps the old one.
func Refresh(ctx context.Context, hc *http.Client, m OAuthMeta, clientID, clientSecret string, old Token, now time.Time) (Token, error) {
	if old.Refresh == "" {
		return Token{}, errors.New("the sign-in has expired and cannot be renewed")
	}
	t, err := tokenRequest(ctx, hc, m, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {old.Refresh}, "client_id": {clientID}}, clientSecret, now)
	if err != nil {
		return Token{}, err
	}
	if t.Refresh == "" {
		t.Refresh = old.Refresh
	}
	return t, nil
}
