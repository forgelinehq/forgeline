package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/forgelinehq/forgeline/internal/docstore"
	"github.com/forgelinehq/forgeline/internal/plugin"
)

// The MCP config file (design note 063). MCP servers are written the way Claude Code (.mcp.json) and VS Code/Copilot
// (mcp.json) write them, so a file from either works here and an export works there:
//
//	{"mcpServers": {"name": {"type": "http", "url": "https://…", "headers": {"Authorization": "Bearer ${secret:gh}"}},
//	                "other": {"command": "npx", "args": ["-y", "pkg@1.2.3"], "env": {"KEY": "${secret:key}"}}}}
//
// A credential is never written in the file: a header or environment value that is a credential names a secret in the vault,
// `${secret:name}`, and the file holds only the name. A literal value is refused, so a file pasted into a chat or committed to
// a repository carries nothing to steal. What the file cannot say (the runner, the network hosts, OAuth, whose account) goes
// in an optional "forgeline" object that other clients ignore. The same file is read and written by the console, the API, and
// the assistant (through forgeline_api), so there is one set of checks.

const maxMCPConfigBytes = 128 << 10

var (
	secretRefRE  = regexp.MustCompile(`^\$\{(?:secret:)?([A-Za-z0-9_.-]{1,64})\}$`)
	mcpEnvNameRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
	slugBadRE    = regexp.MustCompile(`[^a-z0-9]+`)
)

type mcpConfigFile struct {
	Servers map[string]mcpConfigEntry `json:"mcpServers"`
	VSCode  map[string]mcpConfigEntry `json:"servers"` // VS Code and Copilot call the same object "servers"
}

type mcpConfigEntry struct {
	Type      string            `json:"type,omitempty"`
	URL       string            `json:"url,omitempty"`
	Headers   map[string]string `json:"headers,omitempty"`
	Command   string            `json:"command,omitempty"`
	Args      []string          `json:"args,omitempty"`
	Env       map[string]string `json:"env,omitempty"`
	Forgeline *mcpConfigExtra   `json:"forgeline,omitempty"`
}

// mcpConfigExtra is what the common format has no place for.
type mcpConfigExtra struct {
	Name              string   `json:"name,omitempty"`
	Runner            string   `json:"runner,omitempty"` // stdio: container (default) or host
	Network           bool     `json:"network,omitempty"`
	Hosts             []string `json:"hosts,omitempty"`
	AllowScripts      bool     `json:"allow_scripts,omitempty"`
	AllowPrivate      bool     `json:"allow_private,omitempty"`
	OAuth             bool     `json:"oauth,omitempty"`
	OAuthClientID     string   `json:"oauth_client_id,omitempty"`
	OAuthClientSecret string   `json:"oauth_client_secret,omitempty"` // a vault secret name
	OAuthScopes       string   `json:"oauth_scopes,omitempty"`
	Identity          string   `json:"identity,omitempty"`
}

// parseMCPConfig reads a config file into server requests, in name order. A problem names the entry and says what to do; any
// problem means nothing is applied.
func parseMCPConfig(raw []byte) ([]mcpServerRequest, []string) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil, []string{"the config is empty: write {\"mcpServers\": {\"name\": {…}}}"}
	}
	if len(raw) > maxMCPConfigBytes {
		return nil, []string{"the config is too large"}
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	var f mcpConfigFile
	if err := dec.Decode(&f); err != nil {
		return nil, []string{"the config is not valid JSON: " + err.Error()}
	}
	if dec.More() {
		return nil, []string{"the config has more than one JSON value"}
	}
	entries := f.Servers
	if len(entries) == 0 {
		entries = f.VSCode
	}
	if len(entries) == 0 {
		return nil, []string{`no servers: the file holds {"mcpServers": {"name": {"type": "http", "url": "https://…"}}}`}
	}
	names := make([]string, 0, len(entries))
	for n := range entries {
		names = append(names, n)
	}
	sort.Strings(names)
	var out []mcpServerRequest
	var problems []string
	seen := map[string]string{}
	for _, name := range names {
		req, err := entries[name].request(name)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: %v", name, err))
			continue
		}
		if other, dup := seen[req.ID]; dup {
			problems = append(problems, fmt.Sprintf("%s: becomes the id %q, which %q already has; rename one", name, req.ID, other))
			continue
		}
		seen[req.ID] = name
		out = append(out, req)
	}
	return out, problems
}

// mcpIDFor turns a name in a config file into an id.
func mcpIDFor(name string) string {
	if mcpServerIDRE.MatchString(name) {
		return name
	}
	id := strings.Trim(slugBadRE.ReplaceAllString(strings.ToLower(name), "-"), "-")
	if id == "" || id[0] < 'a' || id[0] > 'z' {
		id = "s-" + id
	}
	if len(id) > 30 {
		id = strings.TrimRight(id[:30], "-")
	}
	return id
}

func secretRef(v string) (string, bool) {
	m := secretRefRE.FindStringSubmatch(strings.TrimSpace(v))
	if m == nil {
		return "", false
	}
	return m[1], true
}

const literalHint = `put the value in Settings › Secrets and write it here as ${secret:name}: a config file never holds a credential`

func (e mcpConfigEntry) request(name string) (mcpServerRequest, error) {
	req := mcpServerRequest{ID: mcpIDFor(name), Name: name}
	x := e.Forgeline
	if x == nil {
		x = &mcpConfigExtra{}
	}
	if x.Name != "" {
		req.Name = x.Name
	}
	switch strings.ToLower(e.Type) {
	case "", "http", "streamable-http", "streamablehttp", "stdio":
	case "sse":
		return req, errors.New(`type "sse" is the old transport; give the server's streamable HTTP address (often ending in /mcp) with type "http"`)
	default:
		return req, fmt.Errorf(`type %q: "http" or "stdio"`, e.Type)
	}
	hasURL, stdio := e.URL != "", e.Command != ""
	if hasURL == stdio {
		return req, errors.New(`give either a url (a remote server) or a command (a program), not both and not neither`)
	}
	if t := strings.ToLower(e.Type); t == "stdio" && hasURL || t != "" && t != "stdio" && stdio {
		return req, fmt.Errorf("type %q does not fit what the entry holds (a url is %q, a command is %q)", e.Type, "http", "stdio")
	}
	if !stdio {
		req.Kind, req.URL = mcpRemote, strings.TrimSpace(e.URL)
		req.AllowPrivate = x.AllowPrivate
		req.OAuth, req.OAuthClientID, req.OAuthClientSecret, req.OAuthScopes, req.Identity = x.OAuth, x.OAuthClientID, x.OAuthClientSecret, x.OAuthScopes, x.Identity
		if len(e.Args) > 0 || len(e.Env) > 0 || x.Runner != "" || x.Network || len(x.Hosts) > 0 || x.AllowScripts {
			return req, errors.New("a remote server has no command, args, env or runner")
		}
		if len(e.Headers) > 1 {
			return req, errors.New("only one header is kept (the one that carries the credential); this server asks for several")
		}
		for h, v := range e.Headers {
			ref, ok := secretRef(strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(v, "Bearer "), "Basic ")))
			if !ok {
				return req, fmt.Errorf("header %s: %s", h, literalHint)
			}
			req.AuthHeader, req.AuthSecret = h, ref
			if strings.HasPrefix(v, "Bearer ") {
				req.AuthScheme = "Bearer"
			} else if strings.HasPrefix(v, "Basic ") {
				req.AuthScheme = "Basic"
			}
		}
		return req, nil
	}
	req.Kind, req.Runner = mcpStdio, x.Runner
	req.Network, req.Hosts, req.AllowScripts = x.Network, x.Hosts, x.AllowScripts
	if len(e.Headers) > 0 || x.OAuth || x.AllowPrivate || x.Identity != "" {
		return req, errors.New("a program has no headers, sign-in or address")
	}
	cmd, err := joinCommand(e.Command, e.Args)
	if err != nil {
		return req, err
	}
	req.Command = cmd
	if len(e.Env) > 0 {
		req.Secrets = map[string]string{}
	}
	for k, v := range e.Env {
		ref, ok := secretRef(v)
		if !mcpEnvNameRE.MatchString(k) {
			return req, fmt.Errorf("env %q is not an environment variable name", k)
		}
		if !ok {
			return req, fmt.Errorf("env %s: %s", k, literalHint)
		}
		req.Secrets[k] = ref
	}
	return req, nil
}

// joinCommand writes a command and its arguments as the one line Forgeline keeps (run without a shell, quotes group words).
func joinCommand(cmd string, args []string) (string, error) {
	parts := append([]string{cmd}, args...)
	out := make([]string, len(parts))
	for i, p := range parts {
		switch {
		case p == "":
			out[i] = `""`
		case !strings.ContainsAny(p, " \t'\""):
			out[i] = p
		case !strings.Contains(p, "'"):
			out[i] = "'" + p + "'"
		case !strings.Contains(p, `"`):
			out[i] = `"` + p + `"`
		default:
			return "", fmt.Errorf("argument %q has both kinds of quote; Forgeline cannot write it on one line", p)
		}
	}
	line := strings.Join(out, " ")
	if got, err := plugin.ParseCommand(line); err != nil || !reflect.DeepEqual(got, parts) {
		return "", errors.New("the command and its arguments cannot be written as one line without a shell")
	}
	return line, nil
}

// requestOf is a saved server as the request that would make it, or false for one a config file cannot express (a local
// image or a built-in connector, which are made in the console).
func requestOf(srv MCPServer) (mcpServerRequest, bool) {
	if srv.Kind != mcpRemote && srv.Kind != mcpStdio {
		return mcpServerRequest{}, false
	}
	r := mcpServerRequest{ID: srv.ID, Name: srv.Name, Kind: srv.Kind, URL: srv.URL, AuthHeader: srv.AuthHeader, AuthScheme: srv.AuthScheme,
		AuthSecret: srv.AuthSecret, AllowPrivate: srv.AllowPrivate, Network: srv.Network, Hosts: srv.Hosts, Secrets: srv.Secrets,
		OAuth: srv.OAuth, OAuthClientID: srv.OAuthClientID, OAuthClientSecret: srv.OAuthClientSecret, OAuthScopes: srv.OAuthScopes,
		Identity: srv.Identity, Command: srv.Command, Runner: srv.Runner, AllowScripts: srv.AllowScripts}
	return normalizeMCPRequest(r), true
}

// normalizeMCPRequest makes two requests that mean the same thing equal: empty is nil, the default runner and identity are
// spelled out.
func normalizeMCPRequest(r mcpServerRequest) mcpServerRequest {
	if len(r.Hosts) == 0 {
		r.Hosts = nil
	}
	if len(r.Secrets) == 0 {
		r.Secrets = nil
	}
	if r.Kind == mcpStdio && r.Runner == "" {
		r.Runner = plugin.RunContainer
	}
	if r.Identity == identityOrg {
		r.Identity = ""
	}
	if r.AuthSecret == "" {
		r.AuthHeader, r.AuthScheme = "", ""
	}
	r.Name = strings.TrimSpace(r.Name)
	return r
}

// configOf writes saved servers as a config file. Servers a file cannot express are named in skipped.
func configOf(servers []MCPServer) (file map[string]map[string]mcpConfigEntry, skipped []string) {
	out := map[string]mcpConfigEntry{}
	for _, srv := range servers {
		r, ok := requestOf(srv)
		if !ok {
			skipped = append(skipped, srv.ID+" ("+srv.Kind+": made and edited in the console)")
			continue
		}
		x := mcpConfigExtra{}
		if r.Name != r.ID {
			x.Name = r.Name
		}
		e := mcpConfigEntry{}
		if r.Kind == mcpRemote {
			e.Type, e.URL = "http", r.URL
			if r.AuthSecret != "" {
				v := "${secret:" + r.AuthSecret + "}"
				if r.AuthScheme != "" {
					v = r.AuthScheme + " " + v
				}
				e.Headers = map[string]string{r.AuthHeader: v}
			}
			x.AllowPrivate, x.OAuth, x.OAuthClientID, x.OAuthClientSecret, x.OAuthScopes, x.Identity = r.AllowPrivate, r.OAuth, r.OAuthClientID, r.OAuthClientSecret, r.OAuthScopes, r.Identity
		} else {
			e.Type = "stdio"
			args, _ := plugin.ParseCommand(r.Command)
			if len(args) > 0 {
				e.Command, e.Args = args[0], args[1:]
			}
			if len(r.Secrets) > 0 {
				e.Env = map[string]string{}
				for k, name := range r.Secrets {
					e.Env[k] = "${secret:" + name + "}"
				}
			}
			if r.Runner != plugin.RunContainer {
				x.Runner = r.Runner
			}
			x.Network, x.Hosts, x.AllowScripts = r.Network, r.Hosts, r.AllowScripts
		}
		if !reflect.DeepEqual(x, mcpConfigExtra{}) {
			e.Forgeline = &x
		}
		out[srv.ID] = e
	}
	sort.Strings(skipped)
	return map[string]map[string]mcpConfigEntry{"mcpServers": out}, skipped
}

func (s *Server) handleGetMCPConfig(w http.ResponseWriter, r *http.Request) {
	all, err := s.listMCPServers(r.Context())
	if err != nil {
		s.internalError(w, "reading the MCP servers", err)
		return
	}
	file, skipped := configOf(all)
	writeJSON(w, http.StatusOK, map[string]any{"mcpServers": file["mcpServers"], "skipped": skipped})
}

// mcpConfigResult is what applying a config file did to one server.
type mcpConfigResult struct {
	ID      string `json:"id"`
	Action  string `json:"action"`            // add, update, same or refused
	Problem string `json:"problem,omitempty"` // why it was refused
	Tested  *bool  `json:"tested,omitempty"`  // set when asked to test: did the server answer
	Tools   int    `json:"tools,omitempty"`   // how many tools it offers (all start off)
	Error   string `json:"error,omitempty"`   // why the test failed
}

// applyMCPConfig checks every server in a config file and, unless dry, adds or updates them (it never removes one that the
// file leaves out). It stops before changing anything if any entry is wrong. With test, each saved server is then asked for
// its tools: a local program is started, a remote one is called. The tools it offers start off.
func (s *Server) applyMCPConfig(ctx context.Context, p Principal, ip string, raw []byte, dry, test bool) ([]mcpConfigResult, int, string) {
	reqs, problems := parseMCPConfig(raw)
	if len(problems) > 0 {
		return nil, http.StatusBadRequest, strings.Join(problems, "; ")
	}
	existing, err := s.listMCPServers(ctx)
	if err != nil {
		return nil, http.StatusInternalServerError, "reading the MCP servers failed"
	}
	have := map[string]MCPServer{}
	for _, e := range existing {
		have[e.ID] = e
	}
	results := make([]mcpConfigResult, len(reqs))
	var refused []string
	added := 0
	for i, req := range reqs {
		res := mcpConfigResult{ID: req.ID}
		cur, exists := have[req.ID]
		if exists {
			if _, ok := requestOf(cur); !ok {
				res.Action, res.Problem = "refused", "this server is a "+cur.Kind+" one; a config file cannot change it. Edit it in the console"
			}
		} else {
			added++
		}
		if res.Problem == "" {
			if m := s.checkMCPServer(ctx, req); m != "" {
				res.Action, res.Problem = "refused", m
			}
		}
		switch {
		case res.Problem != "":
			refused = append(refused, req.ID+": "+res.Problem)
		case !exists:
			res.Action = "add"
		default:
			if old, _ := requestOf(cur); reflect.DeepEqual(old, normalizeMCPRequest(req)) {
				res.Action = "same"
			} else {
				res.Action = "update"
			}
		}
		results[i] = res
	}
	if len(refused) > 0 {
		return results, http.StatusBadRequest, "nothing was changed. " + strings.Join(refused, "; ")
	}
	if len(existing)+added > maxMCPServers {
		return results, http.StatusConflict, fmt.Sprintf("at most %d MCP servers", maxMCPServers)
	}
	if dry {
		return results, http.StatusOK, ""
	}
	for i, req := range reqs {
		res := &results[i]
		cur, exists := have[req.ID]
		if res.Action == "add" {
			srv := MCPServer{ID: req.ID, Tools: []MCPServerTool{}, UpdatedBy: p.Name, UpdatedAt: time.Now().UTC()}
			applyMCPRequest(&srv, req)
			if err := s.docs.Create(ctx, kindMCPServer, srv.ID, srv); errors.Is(err, docstore.ErrExists) {
				res.Action, res.Problem = "refused", "there is already an MCP server with that id"
				continue
			} else if err != nil {
				res.Action, res.Problem = "refused", "saving failed"
				continue
			}
			_ = s.audit(ctx, p, ip, "mcp.server.create", "mcpserver/"+srv.ID, srv.Kind+" "+mcpWhere(srv)+" (config file)", true)
		}
		if res.Action == "update" && exists {
			moved := mcpMoved(cur, req)
			srv := cur
			applyMCPRequest(&srv, req)
			if moved {
				for j := range srv.Tools {
					srv.Tools[j].Enabled, srv.Tools[j].Problem = false, "the server's address or image changed; discover its tools again"
				}
			}
			srv.UpdatedBy, srv.UpdatedAt = p.Name, time.Now().UTC()
			if err := s.docs.Put(ctx, kindMCPServer, srv.ID, srv); err != nil {
				res.Action, res.Problem = "refused", "saving failed"
				continue
			}
			s.stopStdio(ctx, srv.ID, false)
			if moved {
				s.forgetMCPSignIn(ctx, srv.ID)
				srv.SignedInAt, srv.SignInProblem = nil, ""
				s.docs.Put(ctx, kindMCPServer, srv.ID, srv)
			}
			_ = s.audit(ctx, p, ip, "mcp.server.update", "mcpserver/"+srv.ID, srv.Kind+" "+mcpWhere(srv)+" (config file)", true)
		}
		if test && res.Action != "refused" {
			srv, changed, status, derr := s.discoverMCP(ctx, req.ID, p.Name)
			ok := status == http.StatusOK
			res.Tested = &ok
			if ok {
				res.Tools = len(srv.Tools)
				_ = s.audit(ctx, p, ip, "mcp.server.discover", "mcpserver/"+srv.ID, fmt.Sprintf("%d tools, %d changed and turned off, %s (config file)", len(srv.Tools), changed, srv.Protocol), true)
			} else {
				res.Error = truncate(srv.Error, 300)
				if res.Error == "" && derr != nil {
					res.Error = truncate(derr.Error(), 300)
				}
				_ = s.audit(ctx, p, ip, "mcp.server.discover", "mcpserver/"+req.ID, res.Error+" (config file)", false)
			}
		}
	}
	return results, http.StatusOK, ""
}

// handleApplyMCPConfig takes {"config": <the file, as an object or a string>, "dry_run": bool, "test": bool}.
func (s *Server) handleApplyMCPConfig(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Config json.RawMessage `json:"config"`
		DryRun bool            `json:"dry_run"`
		Test   bool            `json:"test"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	raw := []byte(req.Config)
	var asText string
	if json.Unmarshal(raw, &asText) == nil { // the file pasted as text
		raw = []byte(asText)
	}
	ctx := r.Context()
	results, status, msg := s.applyMCPConfig(ctx, principalFrom(ctx), clientIP(r), raw, req.DryRun, req.Test)
	if msg != "" {
		if len(results) > 0 {
			writeJSON(w, status, map[string]any{"error": msg, "servers": results})
			return
		}
		writeError(w, status, msg)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"servers": results, "applied": !req.DryRun})
}
