package server

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/forgelinehq/forgeline/internal/docstore"
	"github.com/forgelinehq/forgeline/internal/mcp"
)

// OAuth sign-in for remote MCP servers (design note 060, slice 3): one shared connection an administrator makes. The
// access and refresh tokens live in the vault under an internal name (a dot in it keeps every step and the secrets list
// away from it); they are never shown, logged or sent to a model. Forgeline is the OAuth client: PKCE, the resource
// named, and a one-use state bound to the browser that began the sign-in.

const (
	kindMCPOAuth    = "mcpoauth"
	mcpOAuthWindow  = 10 * time.Minute
	mcpOAuthCookie  = "forgeline_mcp_oauth"
	mcpOAuthPath    = "/v1/mcp/oauth/callback"
	mcpOAuthTimeout = 30 * time.Second
)

// mcpConnection is what is kept about a signed-in server besides its tokens.
type mcpConnection struct {
	Meta     mcp.OAuthMeta `json:"meta"`
	ClientID string        `json:"client_id"`
	By       string        `json:"by"`
	At       time.Time     `json:"at"`
}

type mcpFlow struct {
	id, verifier, by, binding, redirect, clientID, secretName string
	person                                                    string // the person's own sign-in (their user id); empty for the org connection
	meta                                                      mcp.OAuthMeta
	expires                                                   time.Time
}

type mcpOAuthState struct {
	flows sync.Map // state -> mcpFlow
	locks sync.Map // server id -> *sync.Mutex, so two calls do not refresh at once
}

// errMCPSignIn is a failure that only signing in again fixes.
type errMCPSignIn struct{ msg string }

func (e errMCPSignIn) Error() string { return e.msg }

func mcpTokenName(id string) string { return "mcp.oauth." + id }

func randHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *Server) mcpOAuthHTTP(srv MCPServer) *http.Client {
	u, _ := url.Parse(srv.URL)
	c := mcpHTTPClient(srv.AllowPrivate, u != nil && u.Scheme == "http")
	c.Timeout = mcpOAuthTimeout
	return c
}

// mcpOAuthBase is the address the vendor sends the person back to: the console's own origin.
func mcpOAuthBase(r *http.Request) string {
	o := r.Header.Get("Origin")
	if u, err := url.Parse(o); err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || u.Path != "" {
		return ""
	}
	return o
}

func (s *Server) handleMCPOAuthStart(w http.ResponseWriter, r *http.Request) {
	s.mcpOAuthStart(w, r, "")
}

// mcpOAuthStart begins a sign-in: the org connection, or (person set) that person's own.
func (s *Server) mcpOAuthStart(w http.ResponseWriter, r *http.Request, person string) {
	ctx := r.Context()
	var srv MCPServer
	if err := s.docs.Get(ctx, kindMCPServer, r.PathValue("id"), &srv); err != nil {
		writeError(w, http.StatusNotFound, "no such MCP server")
		return
	}
	if srv.Kind != mcpRemote || !srv.OAuth {
		writeError(w, http.StatusBadRequest, "this server does not sign in with OAuth")
		return
	}
	if person != "" && srv.Identity != identityPersonal && srv.Identity != identityEither {
		writeError(w, http.StatusBadRequest, "an administrator has not allowed people to connect their own account to this server")
		return
	}
	if person == "" && srv.Identity == identityPersonal {
		writeError(w, http.StatusBadRequest, "this server uses each person's own account: there is no shared connection to make")
		return
	}
	base := mcpOAuthBase(r)
	if base == "" {
		writeError(w, http.StatusBadRequest, "the sign-in could not tell which address this console is reached at; open it in a browser")
		return
	}
	redirect := base + mcpOAuthPath
	hc := s.mcpOAuthHTTP(srv)
	dctx, cancel := context.WithTimeout(ctx, mcpOAuthTimeout)
	defer cancel()
	meta, err := mcp.Discover(dctx, hc, srv.URL)
	if err != nil {
		s.auditReq(r, "mcp.server.signin", "mcpserver/"+srv.ID, truncate(err.Error(), 200), false)
		writeError(w, http.StatusBadGateway, truncate(err.Error(), 300))
		return
	}
	clientID := srv.OAuthClientID
	if clientID == "" {
		if clientID, err = mcp.Register(dctx, hc, meta, redirect, "Forgeline"); err != nil {
			s.auditReq(r, "mcp.server.signin", "mcpserver/"+srv.ID, truncate(err.Error(), 200), false)
			writeError(w, http.StatusBadGateway, truncate(err.Error(), 300))
			return
		}
	}
	scope := srv.OAuthScopes
	if scope == "" && meta.ChallengeScope != "" {
		scope = meta.ChallengeScope // the server named what it wants when it refused the first request; clients prefer that
	}
	if scope == "" {
		scope = meta.Scopes // everything the server advertises, as MCP clients do: the administrator decides what is turned on
	}
	verifier, challenge := mcp.PKCE()
	state, binding := randHex(24), randHex(24)
	s.mcpOAuth.flows.Store(state, mcpFlow{person: person, id: srv.ID, verifier: verifier, by: principalFrom(ctx).Name, binding: binding, redirect: redirect,
		clientID: clientID, secretName: srv.OAuthClientSecret, meta: meta, expires: time.Now().Add(mcpOAuthWindow)})
	// The session cookie is strict, so it does not come back with the vendor's redirect; this one does, and ties the
	// callback to the browser that started the sign-in.
	http.SetCookie(w, &http.Cookie{Name: mcpOAuthCookie, Value: binding, Path: mcpOAuthPath, HttpOnly: true, Secure: strings.HasPrefix(base, "https://"),
		SameSite: http.SameSiteLaxMode, MaxAge: int(mcpOAuthWindow / time.Second)})
	s.auditReq(r, "mcp.server.signin", "mcpserver/"+srv.ID, "started with "+hostOfURL(meta.AuthorizationEndpoint), true)
	writeJSON(w, http.StatusOK, map[string]string{"url": mcp.AuthURL(meta, clientID, redirect, state, challenge, scope)})
}

func hostOfURL(u string) string {
	p, err := url.Parse(u)
	if err != nil {
		return ""
	}
	return p.Host
}

// handleMCPOAuthCallback is where the vendor sends the person back. It is bound by the one-use state and the cookie, not
// by the session (which does not travel on a redirect from another site).
func (s *Server) handleMCPOAuthCallback(w http.ResponseWriter, r *http.Request) {
	// why is shown on the page, so a person can see what went wrong; it never carries a token (errors from the token
	// request name the vendor's error code or status only).
	home := "/#/connectors"
	back := func(msg string, why ...string) {
		to := home + "?signin=" + url.QueryEscape(msg)
		if len(why) > 0 && why[0] != "" {
			to += "&why=" + url.QueryEscape(truncate(why[0], 200))
		}
		http.Redirect(w, r, to, http.StatusSeeOther)
	}
	http.SetCookie(w, &http.Cookie{Name: mcpOAuthCookie, Value: "", Path: mcpOAuthPath, MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	q := r.URL.Query()
	v, ok := s.mcpOAuth.flows.LoadAndDelete(q.Get("state"))
	if !ok {
		back("expired")
		return
	}
	f := v.(mcpFlow)
	if f.person != "" {
		home = "/#/my-connections"
	}
	c, err := r.Cookie(mcpOAuthCookie)
	if time.Now().After(f.expires) || err != nil || subtle.ConstantTimeCompare([]byte(c.Value), []byte(f.binding)) != 1 {
		s.audit(r.Context(), Principal{Name: f.by}, clientIP(r), "mcp.server.signin", "mcpserver/"+f.id, "callback refused: wrong browser or expired", false)
		back("expired")
		return
	}
	if q.Get("error") != "" {
		s.audit(r.Context(), Principal{Name: f.by}, clientIP(r), "mcp.server.signin", "mcpserver/"+f.id, "the vendor said: "+truncate(q.Get("error"), 80), false)
		back("refused")
		return
	}
	code := q.Get("code") // Atlassian sends a signed token of about 2,300 characters; refuse only the absurd
	if code == "" || len(code) > 8192 || strings.ContainsAny(code, " \r\n") {
		back("failed", "the vendor sent no usable code")
		return
	}
	ctx := r.Context()
	actor := Principal{Name: f.by}
	var srv MCPServer
	if err := s.docs.Get(ctx, kindMCPServer, f.id, &srv); err != nil {
		back("failed", "the server was removed while you were signing in")
		return
	}
	secret := ""
	if f.secretName != "" {
		secret = s.stepSecrets(ctx)[f.secretName]
	}
	tctx, cancel := context.WithTimeout(ctx, mcpOAuthTimeout)
	defer cancel()
	tok, err := mcp.Exchange(tctx, s.mcpOAuthHTTP(srv), f.meta, f.clientID, secret, code, f.verifier, f.redirect, time.Now())
	if err != nil {
		s.audit(ctx, actor, clientIP(r), "mcp.server.signin", "mcpserver/"+f.id, truncate(err.Error(), 200), false)
		back("failed", err.Error())
		return
	}
	if f.person != "" { // one person's own account: filed under them, and the server's own state is left alone
		if err := s.putMCPTokenAs(ctx, actor.Name, mcpPersonalTokenName(f.id, f.person), tok); err != nil {
			s.log.Error("saving a personal MCP sign-in", "err", err)
			back("failed", "the vendor signed you in but Forgeline could not store the token")
			return
		}
		conn := mcpConnection{Meta: f.meta, ClientID: f.clientID, By: actor.Name, At: time.Now().UTC()}
		if err := s.docs.Put(ctx, kindMCPOAuth, mcpPersonalID(f.id, f.person), conn); err != nil {
			back("failed", "Forgeline could not save the connection: "+err.Error())
			return
		}
		s.audit(ctx, actor, clientIP(r), "mcp.server.signin", "mcpserver/"+f.id, "signed in with their own account", true)
		back("ok")
		return
	}
	if err := s.saveMCPToken(ctx, actor.Name, f.id, tok); err != nil {
		s.log.Error("saving an MCP sign-in", "err", err)
		back("failed", "the vendor signed you in but Forgeline could not store the token: "+err.Error())
		return
	}
	conn := mcpConnection{Meta: f.meta, ClientID: f.clientID, By: actor.Name, At: time.Now().UTC()}
	if err := s.docs.Put(ctx, kindMCPOAuth, f.id, conn); err != nil {
		back("failed", "Forgeline could not save the connection: "+err.Error())
		return
	}
	now := time.Now().UTC()
	srv.SignedInAt, srv.SignInProblem, srv.Error = &now, "", ""
	s.docs.Put(ctx, kindMCPServer, srv.ID, srv)
	s.audit(ctx, actor, clientIP(r), "mcp.server.signin", "mcpserver/"+f.id, "signed in", true)
	back("ok")
}

func (s *Server) saveMCPToken(ctx context.Context, actor, id string, tok mcp.Token) error {
	return s.putMCPTokenAs(ctx, actor, mcpTokenName(id), tok)
}

func (s *Server) putMCPTokenAs(ctx context.Context, actor, name string, tok mcp.Token) error {
	raw, _ := json.Marshal(tok)
	_, _, err := s.putSecret(ctx, actor, name, string(raw), "")
	return err
}

func (s *Server) handleMCPOAuthDisconnect(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var srv MCPServer
	if err := s.docs.Get(r.Context(), kindMCPServer, id, &srv); err != nil {
		writeError(w, http.StatusNotFound, "no such MCP server")
		return
	}
	s.forgetMCPSignIn(r.Context(), id)
	srv.SignedInAt, srv.SignInProblem = nil, ""
	s.docs.Put(r.Context(), kindMCPServer, id, srv)
	s.auditReq(r, "mcp.server.signout", "mcpserver/"+id, "", true)
	writeJSON(w, http.StatusOK, srv)
}

// forgetMCPSignIn removes the tokens and the connection. It does not tell the vendor; the administrator can revoke the
// app there.
func (s *Server) forgetMCPSignIn(ctx context.Context, id string) {
	s.docs.Delete(ctx, kindSecret, mcpTokenName(id))
	s.docs.Delete(ctx, kindMCPOAuth, id)
	s.forgetPersonalLinks(ctx, id, "")
}

// mcpOAuthToken returns a valid access token for a signed-in server, renewing it when it is about to expire. When it
// cannot (the sign-in was revoked, or has no refresh token), the server says so and every call fails until someone
// signs in again.
func (s *Server) mcpOAuthToken(ctx context.Context, srv MCPServer) (string, error) {
	return s.mcpOAuthTokenFor(ctx, srv, "")
}

// mcpOAuthTokenFor is mcpOAuthToken for the org connection (person is empty) or for one person's own sign-in. The
// two are kept under different names, so one can never be read as the other.
func (s *Server) mcpOAuthTokenFor(ctx context.Context, srv MCPServer, person string) (string, error) {
	again := "sign in again: press Connect on this server under Settings › Connectors"
	needs := "this server needs sign-in: press Connect on it under Settings › Connectors"
	connID, tokName := srv.ID, mcpTokenName(srv.ID)
	if person != "" {
		connID, tokName = mcpPersonalID(srv.ID, person), mcpPersonalTokenName(srv.ID, person)
		again = "your own sign-in to this server expired: connect it again under My connections"
		needs = "this server uses your own account: connect it under My connections first"
	}
	mu, _ := s.mcpOAuth.locks.LoadOrStore(connID, &sync.Mutex{})
	mu.(*sync.Mutex).Lock()
	defer mu.(*sync.Mutex).Unlock()
	var conn mcpConnection
	if err := s.docs.Get(ctx, kindMCPOAuth, connID, &conn); err != nil {
		if errors.Is(err, docstore.ErrNotFound) {
			return "", errMCPSignIn{needs}
		}
		return "", err
	}
	raw, ok := s.internalSecretValue(ctx, tokName)
	var tok mcp.Token
	if !ok || json.Unmarshal([]byte(raw), &tok) != nil {
		return "", errMCPSignIn{again}
	}
	now := time.Now()
	if !tok.Expiring(now) {
		return tok.Access, nil
	}
	secret := ""
	if srv.OAuthClientSecret != "" {
		secret = s.stepSecrets(ctx)[srv.OAuthClientSecret]
	}
	rctx, cancel := context.WithTimeout(ctx, mcpOAuthTimeout)
	defer cancel()
	nt, err := mcp.Refresh(rctx, s.mcpOAuthHTTP(srv), conn.Meta, conn.ClientID, secret, tok, now)
	if err != nil {
		var cur MCPServer
		if person == "" && s.docs.Get(ctx, kindMCPServer, srv.ID, &cur) == nil { // one person's expired link says nothing about the server
			cur.SignInProblem = truncate(err.Error(), 200)
			s.docs.Put(ctx, kindMCPServer, srv.ID, cur)
		}
		s.audit(ctx, Principal{Name: "mcp:" + srv.ID}, "", "mcp.server.refresh", "mcpserver/"+srv.ID, truncate(err.Error(), 200), false)
		return "", errMCPSignIn{fmt.Sprintf("%s (%s)", again, truncate(err.Error(), 120))}
	}
	if err := s.putMCPTokenAs(ctx, "mcp:"+srv.ID, tokName, nt); err != nil {
		return "", err
	}
	return nt.Access, nil
}
