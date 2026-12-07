package server

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/forgelinehq/forgeline/internal/docstore"
)

// Per-person connections (design note 060 decision 3, note 062 slice 5).
//
// An administrator sets a server's identity: org (the one connection the administrator made; the default), personal (each
// person signs in with their own account) or either (people may link their own, which the assistant uses for them, while
// agents and unattended runs keep the org connection).
//
// The rules, each with a test that breaks it:
//   - a person's token is kept under their own name and read only when that person is the asker in an interactive assistant
//     run; never by an agent, a workflow, a schedule or a runbook, and never for another person;
//   - a call with no link of the asker's own fails and asks them to connect; it never falls back to the org token or to
//     someone else's;
//   - removing the server or the person, or disconnecting, deletes the link.
const (
	identityOrg      = "org"
	identityPersonal = "personal"
	identityEither   = "either"
)

func mcpPersonalID(server, person string) string { return server + ".u." + person }
func mcpPersonalTokenName(server, person string) string {
	return mcpTokenName(server) + ".u." + person
}

type personalKey struct{}

// withPersonalAllowed marks a context as one where the asker is a signed-in person talking to the assistant, so their own
// connections may be used. Only the assistant's interactive run and a person's own discover set it.
func withPersonalAllowed(ctx context.Context) context.Context {
	return context.WithValue(ctx, personalKey{}, true)
}

// personalAllowed is true only for such a context, with a real person as the asker and no agent running: an agent called
// from the assistant carries a scope, and gets the org connection only.
func personalAllowed(ctx context.Context) (string, bool) {
	ok, _ := ctx.Value(personalKey{}).(bool)
	p := principalFrom(ctx)
	if !ok || p.UserID == "" || scopeFrom(ctx) != nil {
		return "", false
	}
	return p.UserID, true
}

// mcpBearerFor says which token a call to an OAuth server carries.
func (s *Server) mcpBearerFor(ctx context.Context, srv MCPServer) (string, error) {
	switch srv.Identity {
	case "", identityOrg:
		return s.mcpOAuthToken(ctx, srv)
	}
	person, ok := personalAllowed(ctx)
	if !ok {
		if srv.Identity == identityEither {
			return s.mcpOAuthToken(ctx, srv) // an agent or an unattended run: the org connection
		}
		return "", errMCPSignIn{"this server uses each person's own account, so an agent or an unattended run cannot use it"}
	}
	return s.mcpOAuthTokenFor(ctx, srv, person)
}

// forgetPersonalLinks deletes one person's links to a server (or everyone's when person is empty).
func (s *Server) forgetPersonalLinks(ctx context.Context, server, person string) {
	docs, err := s.docs.List(ctx, kindMCPOAuth, docstore.ListOptions{})
	if err != nil {
		return
	}
	for _, d := range docs {
		if !strings.HasPrefix(d.ID, server+".u.") {
			continue
		}
		who := strings.TrimPrefix(d.ID, server+".u.")
		if person != "" && who != person {
			continue
		}
		s.docs.Delete(ctx, kindSecret, mcpPersonalTokenName(server, who))
		s.docs.Delete(ctx, kindMCPOAuth, d.ID)
	}
}

// forgetPersonLinks deletes every link a person made, when the person is removed.
func (s *Server) forgetPersonLinks(ctx context.Context, person string) {
	docs, err := s.docs.List(ctx, kindMCPOAuth, docstore.ListOptions{})
	if err != nil {
		return
	}
	suffix := ".u." + person
	for _, d := range docs {
		if i := strings.LastIndex(d.ID, ".u."); i > 0 && d.ID[i:] == suffix {
			server := d.ID[:i]
			s.docs.Delete(ctx, kindSecret, mcpPersonalTokenName(server, person))
			s.docs.Delete(ctx, kindMCPOAuth, d.ID)
		}
	}
}

type myConnection struct {
	ID       string     `json:"id"`
	Name     string     `json:"name"`
	Identity string     `json:"identity"`
	Linked   bool       `json:"linked"`
	LinkedAt *time.Time `json:"linked_at,omitempty"`
}

// handleMyConnections lists the servers a person may link their own account to, and whether they have. Only the
// person's own links are shown, with no account name or token.
func (s *Server) handleMyConnections(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	p := principalFrom(ctx)
	servers, err := s.listMCPServers(ctx)
	if err != nil {
		s.internalError(w, "listing the MCP servers", err)
		return
	}
	out := []myConnection{}
	for _, srv := range servers {
		if srv.Kind != mcpRemote || !srv.OAuth || (srv.Identity != identityPersonal && srv.Identity != identityEither) {
			continue
		}
		c := myConnection{ID: srv.ID, Name: srv.Name, Identity: srv.Identity}
		if p.UserID != "" {
			var conn mcpConnection
			if s.docs.Get(ctx, kindMCPOAuth, mcpPersonalID(srv.ID, p.UserID), &conn) == nil {
				c.Linked = true
				at := conn.At
				c.LinkedAt = &at
			}
		}
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	writeJSON(w, http.StatusOK, out)
}

// handleMCPOAuthStartMine starts a person's own sign-in to a server whose identity allows it.
func (s *Server) handleMCPOAuthStartMine(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r.Context())
	if p.UserID == "" {
		writeError(w, http.StatusForbidden, "sign in with your own account to connect yours; the shared token has no person behind it")
		return
	}
	s.mcpOAuthStart(w, r, p.UserID)
}

// handleMCPOAuthDisconnectMine removes the asker's own link, and nobody else's.
func (s *Server) handleMCPOAuthDisconnectMine(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r.Context())
	id := r.PathValue("id")
	if p.UserID == "" {
		writeError(w, http.StatusForbidden, "only a person's own account has connections")
		return
	}
	var conn mcpConnection
	if err := s.docs.Get(r.Context(), kindMCPOAuth, mcpPersonalID(id, p.UserID), &conn); errors.Is(err, docstore.ErrNotFound) {
		writeError(w, http.StatusNotFound, "you have not connected this server")
		return
	}
	s.forgetPersonalLinks(r.Context(), id, p.UserID)
	s.auditReq(r, "mcp.server.signout", "mcpserver/"+id, "own account disconnected", true)
	w.WriteHeader(http.StatusNoContent)
}
