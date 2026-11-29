package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/forgelinehq/forgeline/internal/authn"
	"github.com/forgelinehq/forgeline/internal/docstore"
	"github.com/forgelinehq/forgeline/internal/plugin"
)

// Tools people and the assistant write (design note 055). A tool is saved as versions that never change; a version is
// built into an image and its tests run in it, with no network and no secrets. Approving and calling one is in
// console_custom_tool_use.go.

const (
	kindCustomTool = "customtool"
	idCustomTools  = "custom-tools"

	maxCustomTools  = 100
	maxToolVersions = 20 // each one that was built has an image on the host
	maxToolTests    = 10
	maxToolArgs     = 12
	maxToolExpect   = 5
	maxToolSecrets  = 8

	toolBuilding = "building"
	toolPassed   = "passed"
	toolFailed   = "failed"
)

// toolBases are the base images a developer may build from. Another image is an administrator's to build: building pulls
// it from whatever registry it names.
var toolBases = []string{"python:3.14-slim", "node:26-slim", "golang:1.27-alpine", "debian:trixie-slim"}

// toolRegistries are where an install may download libraries from, unless an administrator says otherwise.
var toolRegistries = []string{"pypi.org", "files.pythonhosted.org", "registry.npmjs.org", "proxy.golang.org", "sum.golang.org", "deb.debian.org", "deb.debian.org:80"}

var toolArgRE = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)

type customToolSettings struct {
	Enabled    bool     `json:"enabled"`
	Registries []string `json:"registries"`
}

// CustomTool is one tool with its history.
type CustomTool struct {
	ID          string              `json:"id"`
	Name        string              `json:"name"`
	Description string              `json:"description"`
	Versions    []CustomToolVersion `json:"versions"`
	// Approval is the one version that may be called, if any.
	Approval *ToolApproval `json:"approval,omitempty"`
}

func (t CustomTool) creator() string {
	if len(t.Versions) == 0 {
		return ""
	}
	return t.Versions[0].By
}

// ToolDefinition is what a version is: everything its hash covers.
type ToolDefinition struct {
	plugin.ToolSource
	Args    []ToolArg  `json:"args,omitempty"`
	Hosts   []string   `json:"hosts,omitempty"`   // the network it asks for, granted when approved
	Secrets []string   `json:"secrets,omitempty"` // the secrets it asks for, by name
	Tests   []ToolTest `json:"tests"`
}

// ToolArg is one argument a call takes.
type ToolArg struct {
	Name        string `json:"name"`
	Type        string `json:"type"` // string, number or boolean
	Description string `json:"description"`
	Required    bool   `json:"required,omitempty"`
}

// ToolTest is a call and what its output must contain.
type ToolTest struct {
	Name     string         `json:"name"`
	Args     map[string]any `json:"args"`
	Contains []string       `json:"contains"`
}

// CustomToolVersion is one saved definition and how its last build and tests went.
type CustomToolVersion struct {
	N      int            `json:"n"`
	Def    ToolDefinition `json:"definition"`
	Note   string         `json:"note,omitempty"`
	By     string         `json:"by"`
	ByRole string         `json:"by_role"`
	At     time.Time      `json:"at"`
	Hash   string         `json:"hash"`
	Check  *ToolCheck     `json:"check,omitempty"`
}

// ToolCheck is a build of a version and the run of its tests.
type ToolCheck struct {
	Status  string           `json:"status"` // building, passed or failed
	By      string           `json:"by"`
	At      time.Time        `json:"at"`
	Image   string           `json:"image,omitempty"`
	Base    string           `json:"base,omitempty"` // the base image as pinned
	Log     string           `json:"log,omitempty"`
	Error   string           `json:"error,omitempty"`
	Results []ToolTestResult `json:"results,omitempty"`
}

// ToolTestResult is one test's outcome. Output is what the tool printed: text to show, never to act on.
type ToolTestResult struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Output string `json:"output,omitempty"`
	Error  string `json:"error,omitempty"`
}

func (d ToolDefinition) hash(id string, n int) string {
	b, _ := json.Marshal(d)
	return sha("customtool", id, fmt.Sprint(n), string(b))
}

// check says what is wrong with a definition.
func (d ToolDefinition) check() error {
	if err := d.ToolSource.Check(); err != nil {
		return err
	}
	if len(d.Args) > maxToolArgs {
		return fmt.Errorf("args: at most %d", maxToolArgs)
	}
	args := map[string]ToolArg{}
	for i, a := range d.Args {
		switch {
		case !toolArgRE.MatchString(a.Name):
			return fmt.Errorf("args[%d].name: lower-case letters, digits and underscores", i)
		case args[a.Name].Name != "":
			return fmt.Errorf("args[%d].name: %s is listed twice", i, a.Name)
		case a.Type != "string" && a.Type != "number" && a.Type != "boolean":
			return fmt.Errorf("args[%d].type: string, number or boolean", i)
		case strings.TrimSpace(a.Description) == "" || len(a.Description) > maxDefDesc:
			return fmt.Errorf("args[%d].description: say what it is, in at most %d characters", i, maxDefDesc)
		}
		args[a.Name] = a
	}
	if _, err := plugin.ParseHosts(d.Hosts); err != nil {
		return fmt.Errorf("hosts: %w", err)
	}
	if len(d.Secrets) > maxToolSecrets {
		return fmt.Errorf("secrets: at most %d", maxToolSecrets)
	}
	for i, n := range d.Secrets {
		if !pluginEnvRE.MatchString(n) {
			return fmt.Errorf("secrets[%d]: a name such as TICKETS_TOKEN", i)
		}
		if slices.Index(d.Secrets, n) != i {
			return fmt.Errorf("secrets[%d]: %s is listed twice", i, n)
		}
	}
	if len(d.Tests) == 0 || len(d.Tests) > maxToolTests {
		return fmt.Errorf("tests: 1 to %d, each a call and what its output must contain", maxToolTests)
	}
	for i, t := range d.Tests {
		if strings.TrimSpace(t.Name) == "" || len(t.Name) > maxDefName {
			return fmt.Errorf("tests[%d].name: 1 to %d characters", i, maxDefName)
		}
		if len(t.Contains) == 0 || len(t.Contains) > maxToolExpect {
			return fmt.Errorf("tests[%d].contains: 1 to %d texts the output must contain", i, maxToolExpect)
		}
		for _, c := range t.Contains {
			if c == "" || len(c) > maxDefDesc {
				return fmt.Errorf("tests[%d].contains: each 1 to %d characters", i, maxDefDesc)
			}
		}
		for name, v := range t.Args {
			a, ok := args[name]
			if !ok {
				return fmt.Errorf("tests[%d].args: %q is not one of the tool's arguments", i, name)
			}
			switch v.(type) {
			case string:
				ok = a.Type == "string"
			case float64:
				ok = a.Type == "number"
			case bool:
				ok = a.Type == "boolean"
			default:
				ok = false
			}
			if !ok {
				return fmt.Errorf("tests[%d].args.%s: it takes a %s", i, name, a.Type)
			}
		}
		for name, a := range args {
			if _, given := t.Args[name]; a.Required && !given {
				return fmt.Errorf("tests[%d].args: %q is required", i, name)
			}
		}
		if b, _ := json.Marshal(t.Args); len(b) > maxPluginArgs {
			return fmt.Errorf("tests[%d].args: at most %d bytes", i, maxPluginArgs)
		}
	}
	return nil
}

// --- the container runner ---

// toolRunner is what the server needs to build and test a tool; tests replace it.
type toolRunner interface {
	Ping(ctx context.Context) error
	Build(ctx context.Context, id string, src plugin.ToolSource, hosts []string) (plugin.BuildResult, error)
	RunTool(ctx context.Context, s plugin.Spec, command []string, input []byte) (string, error)
	RemoveImage(ctx context.Context, image string) error
}

type customToolState struct {
	mu      sync.Mutex      // guards the tool documents and the map
	running map[string]bool // tool ids being built now
}

func (s *Server) toolRunner() toolRunner {
	if s.toolsRun != nil {
		return s.toolsRun
	}
	s.pluginRunner() // makes the one real runner
	if s.realRunner != nil {
		return s.realRunner
	}
	docker := os.Getenv("FORGELINE_DOCKER")
	if docker == "" {
		docker = "docker"
	}
	return &plugin.Runner{Docker: docker}
}

func (s *Server) loadCustomToolSettings(ctx context.Context) customToolSettings {
	var st customToolSettings
	if err := s.docs.Get(ctx, kindSettings, idCustomTools, &st); err != nil || st.Registries == nil {
		st.Registries = slices.Clone(toolRegistries)
	}
	return st
}

func (s *Server) loadCustomTool(ctx context.Context, id string) (CustomTool, error) {
	var t CustomTool
	err := s.docs.Get(ctx, kindCustomTool, id, &t)
	if err != nil {
		return t, err
	}
	// A build that nobody is running was cut off by a restart.
	if !s.custom.running[t.ID] {
		for i := range t.Versions {
			if c := t.Versions[i].Check; c != nil && c.Status == toolBuilding {
				c.Status, c.Error = toolFailed, "interrupted by a restart; build it again"
			}
		}
	}
	return t, nil
}

// view is loadCustomTool for a request: it takes the lock the loader relies on.
func (s *Server) customTool(ctx context.Context, id string) (CustomTool, error) {
	s.custom.mu.Lock()
	defer s.custom.mu.Unlock()
	return s.loadCustomTool(ctx, id)
}

// --- the API ---

func (s *Server) handleListCustomTools(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	docs, err := s.docs.List(ctx, kindCustomTool, docstore.ListOptions{Limit: maxCustomTools})
	if err != nil {
		s.internalError(w, "reading the tools", err)
		return
	}
	all, err := docstore.Decode[CustomTool](docs)
	if err != nil {
		s.internalError(w, "reading the tools", err)
		return
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Name < all[j].Name })
	list := []map[string]any{}
	for _, x := range all {
		t, err := s.customTool(ctx, x.ID)
		if err != nil {
			continue
		}
		v := t.Versions[len(t.Versions)-1]
		status := ""
		if v.Check != nil {
			status = v.Check.Status
		}
		approved := 0
		if t.Approval != nil {
			approved = t.Approval.N
		}
		list = append(list, map[string]any{"approved": approved, "id": t.ID, "name": t.Name, "description": t.Description, "current": v.N, "status": status, "base": v.Def.Base, "by": t.creator()})
	}
	st := s.loadCustomToolSettings(ctx)
	writeJSON(w, http.StatusOK, map[string]any{"enabled": st.Enabled, "registries": st.Registries, "bases": toolBases, "tools": list})
}

func (s *Server) handleGetCustomTool(w http.ResponseWriter, r *http.Request) {
	t, err := s.customTool(r.Context(), r.PathValue("id"))
	if err != nil {
		s.defError(w, "tool", err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (s *Server) handleCustomToolSettings(w http.ResponseWriter, r *http.Request) {
	var req customToolSettings
	if !readJSON(w, r, &req) {
		return
	}
	ctx := r.Context()
	if req.Registries == nil {
		req.Registries = slices.Clone(toolRegistries)
	}
	if _, err := plugin.ParseHosts(req.Registries); err != nil {
		writeError(w, http.StatusBadRequest, "registries: "+err.Error())
		return
	}
	if req.Enabled {
		if err := s.toolRunner().Ping(ctx); err != nil {
			writeError(w, http.StatusConflict, "tools run in containers and "+err.Error())
			return
		}
	}
	if err := s.docs.Put(ctx, kindSettings, idCustomTools, req); err != nil {
		s.internalError(w, "saving the setting", err)
		return
	}
	s.auditReq(r, "ai.tool.settings", "tools", fmt.Sprintf("on: %v, registries: %s", req.Enabled, truncate(strings.Join(req.Registries, " "), 300)), true)
	writeJSON(w, http.StatusOK, req)
}

type customToolRequest struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Definition  ToolDefinition `json:"definition"`
	Note        string         `json:"note"`
}

// readToolRequest reads and checks a new tool or version.
func (s *Server) readToolRequest(w http.ResponseWriter, r *http.Request, name string) (customToolRequest, bool) {
	var req customToolRequest
	if !s.loadCustomToolSettings(r.Context()).Enabled {
		writeError(w, http.StatusConflict, "tools are off; an administrator turns them on")
		return req, false
	}
	if !readJSON(w, r, &req) {
		return req, false
	}
	if req.Name == "" {
		req.Name = name
	}
	if m := req.check(); m != "" {
		writeError(w, http.StatusBadRequest, m)
		return req, false
	}
	return req, true
}

func newToolVersion(p Principal, id string, n int, req customToolRequest) CustomToolVersion {
	return CustomToolVersion{N: n, Def: req.Definition, Note: req.Note, By: p.Name, ByRole: string(p.Role), At: time.Now().UTC(), Hash: req.Definition.hash(id, n)}
}

func (s *Server) handleCreateCustomTool(w http.ResponseWriter, r *http.Request) {
	req, ok := s.readToolRequest(w, r, "")
	if !ok {
		return
	}
	t, apiErr := s.saveCustomTool(r.Context(), principalFrom(r.Context()), clientIP(r), "", req, "")
	if apiErr != nil {
		apiErr.write(w)
		return
	}
	writeJSON(w, http.StatusCreated, t)
}

func (s *Server) handleCustomToolVersion(w http.ResponseWriter, r *http.Request) {
	old, err := s.customTool(r.Context(), r.PathValue("id"))
	if err != nil {
		s.defError(w, "tool", err)
		return
	}
	req, ok := s.readToolRequest(w, r, old.Name)
	if !ok {
		return
	}
	t, apiErr := s.saveCustomTool(r.Context(), principalFrom(r.Context()), clientIP(r), old.ID, req, "")
	if apiErr != nil {
		apiErr.write(w)
		return
	}
	writeJSON(w, http.StatusCreated, t)
}

// check says what is wrong with a new tool or version.
func (req *customToolRequest) check() string {
	req.Name = strings.TrimSpace(req.Name)
	if m := checkNameDesc(req.Name, req.Description); m != "" {
		return m
	}
	if strings.TrimSpace(req.Description) == "" || len(req.Note) > 200 {
		return "say what the tool does (description); a note is at most 200 characters"
	}
	if err := req.Definition.check(); err != nil {
		return "definition: " + err.Error()
	}
	return ""
}

// saveCustomTool saves a checked request as a new tool (id empty) or as the next version of one. how says who wrote it,
// for the audit log.
func (s *Server) saveCustomTool(ctx context.Context, p Principal, ip, id string, req customToolRequest, how string) (CustomTool, *apiError) {
	var none CustomTool
	refuse := func(code int, msg string) (CustomTool, *apiError) {
		return none, &apiError{code, ErrorJSON{Error: msg}}
	}
	fail := func(err error) (CustomTool, *apiError) {
		s.log.Error("saving a tool", "err", err)
		return refuse(http.StatusInternalServerError, "could not save the tool")
	}
	s.custom.mu.Lock()
	defer s.custom.mu.Unlock()
	t, action := none, "ai.tool.version"
	if id == "" {
		action = "ai.tool.create"
		docs, err := s.docs.List(ctx, kindCustomTool, docstore.ListOptions{Limit: maxCustomTools})
		if err != nil {
			return fail(err)
		}
		if len(docs) >= maxCustomTools {
			return refuse(http.StatusConflict, fmt.Sprintf("there are %d tools, the most Forgeline keeps; remove one", maxCustomTools))
		}
		if id, err = s.newDefID(ctx, kindCustomTool, req.Name); err != nil {
			return fail(err)
		}
		t = CustomTool{ID: id, Name: req.Name, Description: req.Description, Versions: []CustomToolVersion{newToolVersion(p, id, 1, req)}}
	} else {
		var err error
		if t, err = s.loadCustomTool(ctx, id); errors.Is(err, docstore.ErrNotFound) {
			return refuse(http.StatusNotFound, "no such tool")
		} else if err != nil {
			return fail(err)
		}
		last := t.Versions[len(t.Versions)-1]
		if last.N >= maxToolVersions {
			return refuse(http.StatusConflict, fmt.Sprintf("a tool keeps at most %d versions", maxToolVersions))
		}
		v := newToolVersion(p, t.ID, last.N+1, req)
		// An administrator may save a developer's definition unchanged: that makes it theirs.
		adopts := byDeveloper(last.ByRole) && p.Role.AtLeast(authn.Admin)
		if !adopts && last.Def.hash(t.ID, v.N) == v.Hash && t.Name == req.Name && t.Description == req.Description {
			return refuse(http.StatusConflict, "nothing changed since the latest version")
		}
		t.Name, t.Description = req.Name, req.Description
		t.Versions = append(t.Versions, v)
	}
	if err := s.docs.Put(ctx, kindCustomTool, t.ID, t); err != nil {
		return fail(err)
	}
	v := t.Versions[len(t.Versions)-1]
	_ = s.audit(ctx, p, ip, action, "tool/"+t.ID, fmt.Sprintf("%s v%d %s%s", t.Name, v.N, v.Hash[:12], how), true)
	return t, nil
}

// handleTestCustomTool is POST /v1/ai/custom-tools/{id}/versions/{n}/test: build the version and run its tests. It
// answers at once; the version says how it is going.
func (s *Server) handleTestCustomTool(w http.ResponseWriter, r *http.Request) {
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil {
		writeError(w, http.StatusNotFound, "no such version")
		return
	}
	t, apiErr := s.startToolCheck(r.Context(), principalFrom(r.Context()), clientIP(r), r.PathValue("id"), n)
	if apiErr != nil {
		apiErr.write(w)
		return
	}
	writeJSON(w, http.StatusAccepted, t)
}

// startToolCheck starts the build and tests of one version, and answers with the tool as it then stands.
func (s *Server) startToolCheck(ctx context.Context, p Principal, ip, id string, n int) (CustomTool, *apiError) {
	var none CustomTool
	refuse := func(code int, msg string) (CustomTool, *apiError) {
		return none, &apiError{code, ErrorJSON{Error: msg}}
	}
	st := s.loadCustomToolSettings(ctx)
	if !st.Enabled {
		return refuse(http.StatusConflict, "tools are off; an administrator turns them on")
	}
	s.custom.mu.Lock()
	defer s.custom.mu.Unlock()
	t, err := s.loadCustomTool(ctx, id)
	if errors.Is(err, docstore.ErrNotFound) {
		return refuse(http.StatusNotFound, "no such tool")
	} else if err != nil {
		s.log.Error("reading a tool", "err", err)
		return refuse(http.StatusInternalServerError, "could not read the tool")
	}
	i := slices.IndexFunc(t.Versions, func(v CustomToolVersion) bool { return v.N == n })
	if i < 0 {
		return refuse(http.StatusNotFound, "no such version")
	}
	v := t.Versions[i]
	// Building runs the install command and pulls the base image, so it needs the rights the choice needs.
	if !p.Role.AtLeast(authn.Admin) && !slices.Contains(toolBases, v.Def.Base) {
		_ = s.audit(ctx, p, ip, "ai.tool.test", "tool/"+t.ID, "refused: another base image", false)
		return refuse(http.StatusForbidden, "an administrator builds a tool from an image other than "+strings.Join(toolBases, ", "))
	}
	if len(s.custom.running) > 0 {
		return refuse(http.StatusConflict, "another tool is being built; try again when it is done")
	}
	check := &ToolCheck{Status: toolBuilding, By: p.Name, At: time.Now().UTC()}
	replaced := ""
	if v.Check != nil {
		replaced = v.Check.Image
	}
	t.Versions[i].Check = check
	if err := s.docs.Put(ctx, kindCustomTool, t.ID, t); err != nil {
		s.log.Error("saving a tool", "err", err)
		return refuse(http.StatusInternalServerError, "could not save the tool")
	}
	if s.custom.running == nil {
		s.custom.running = map[string]bool{}
	}
	s.custom.running[t.ID] = true
	_ = s.audit(ctx, p, ip, "ai.tool.test", "tool/"+t.ID, fmt.Sprintf("v%d %s", v.N, v.Hash[:12]), true)
	base := s.baseCtx
	if base == nil {
		base = context.Background()
	}
	s.wg.Add(1)
	started := *check
	go func() {
		defer s.wg.Done()
		s.finishToolCheck(base, t.ID, v, started, st.Registries, replaced)
	}()
	return t, nil
}

// finishToolCheck builds a version, runs its tests in the built image and records how it went.
func (s *Server) finishToolCheck(ctx context.Context, id string, v CustomToolVersion, check ToolCheck, registries []string, replaced string) {
	run := s.toolRunner()
	built, err := run.Build(ctx, id, v.Def.ToolSource, registries)
	check.Image, check.Base, check.Log = built.Image, built.Base, built.Log
	check.Status = toolFailed
	if err != nil {
		check.Error = truncate(err.Error(), 1000)
	} else {
		passed := true
		for _, test := range v.Def.Tests {
			input, _ := json.Marshal(test.Args)
			res := ToolTestResult{Name: test.Name}
			// No hosts and no secrets: a test runs with nothing a call would be granted.
			out, err := run.RunTool(ctx, plugin.Spec{ID: id, Image: built.Image}, v.Def.Run, input)
			res.Output = truncate(out, 2000)
			if err != nil {
				res.Error = truncate(err.Error(), 1000)
			} else {
				res.OK = true
				for _, want := range test.Contains {
					if !strings.Contains(out, want) {
						res.OK, res.Error = false, fmt.Sprintf("the output does not contain %q", want)
						break
					}
				}
			}
			passed = passed && res.OK
			check.Results = append(check.Results, res)
		}
		if passed {
			check.Status = toolPassed
		}
	}
	save := context.WithoutCancel(ctx)
	s.custom.mu.Lock()
	defer s.custom.mu.Unlock()
	delete(s.custom.running, id)
	var t CustomTool
	if err := s.docs.Get(save, kindCustomTool, id, &t); errors.Is(err, docstore.ErrNotFound) {
		s.removeToolImages(save, check.Image) // removed while it was building
		return
	} else if err != nil {
		s.log.Error("recording a tool's tests", "tool", id, "err", err)
		return
	}
	for i := range t.Versions {
		if t.Versions[i].N == v.N && t.Versions[i].Hash == v.Hash {
			t.Versions[i].Check = &check
		}
	}
	if err := s.docs.Put(save, kindCustomTool, id, t); err != nil {
		s.log.Error("recording a tool's tests", "tool", id, "err", err)
		return
	}
	if replaced != "" && replaced != check.Image {
		s.removeUnusedToolImage(save, replaced)
	}
}

func (s *Server) removeToolImages(ctx context.Context, images ...string) {
	for _, im := range images {
		if im != "" {
			s.removeUnusedToolImage(ctx, im)
		}
	}
}

// removeUnusedToolImage removes an image unless a saved version still names it: two builds of the same source can be the
// same image.
func (s *Server) removeUnusedToolImage(ctx context.Context, image string) {
	docs, err := s.docs.List(ctx, kindCustomTool, docstore.ListOptions{Limit: maxCustomTools})
	if err != nil {
		return
	}
	all, err := docstore.Decode[CustomTool](docs)
	if err != nil {
		return
	}
	for _, t := range all {
		if t.Approval != nil && t.Approval.Image == image {
			return
		}
		for _, v := range t.Versions {
			if v.Check != nil && v.Check.Image == image {
				return
			}
		}
	}
	if err := s.toolRunner().RemoveImage(ctx, image); err != nil {
		s.log.Warn("removing a tool's image", "err", err)
	}
}

func (s *Server) handleDeleteCustomTool(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, err := s.customTool(ctx, r.PathValue("id"))
	if err != nil {
		s.defError(w, "tool", err)
		return
	}
	if !s.mayDelete(w, r, "ai.tool.delete", "tool/"+t.ID, t.Name, t.creator()) {
		return
	}
	s.custom.mu.Lock()
	defer s.custom.mu.Unlock()
	if err := s.docs.Delete(ctx, kindCustomTool, t.ID); err != nil {
		s.internalError(w, "removing the tool", err)
		return
	}
	for _, v := range t.Versions {
		if v.Check != nil {
			s.removeToolImages(ctx, v.Check.Image)
		}
	}
	if t.Approval != nil {
		s.removeToolImages(ctx, t.Approval.Image)
	}
	s.auditReq(r, "ai.tool.delete", "tool/"+t.ID, t.Name, true)
	w.WriteHeader(http.StatusNoContent)
}
