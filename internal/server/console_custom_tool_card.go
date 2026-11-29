package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/forgelinehq/forgeline/internal/authn"
)

// The assistant writes a tool (design note 055, slice 3) the way it writes anything in Forgeline: as a card that shows
// all of it. Confirm saves it and starts its build and tests, which the card then follows. Approving it stays an
// administrator's, on the tool's page; the assistant has no way to do that.

const actSaveTool = "save_tool"

// prepareSaveTool fills in the card for a new tool, or a new version of tool id.
func (s *Server) prepareSaveTool(ctx context.Context, p Principal, id string, spec json.RawMessage, act *AssistAction) error {
	st := s.loadCustomToolSettings(ctx)
	if !st.Enabled {
		return errors.New("tools are off, so you cannot write one. An administrator turns them on under Agents → Tools; meanwhile do what you can in your sandbox")
	}
	var req customToolRequest
	dec := json.NewDecoder(strings.NewReader(string(spec)))
	dec.DisallowUnknownFields()
	if len(spec) == 0 || len(spec) > maxActionYAML || dec.Decode(&req) != nil {
		return errors.New(`spec: {"name","description","note","definition": {"base","files": [{"path","content"}],"install","run": [program, arguments],"args": [{"name","type","description","required"}],"hosts": [],"secrets": [],"tests": [{"name","args": {},"contains": [text]}]}}, no other fields`)
	}
	n := 1
	if id != "" {
		old, err := s.customTool(ctx, id)
		if err != nil {
			return fmt.Errorf("no tool %q (GET /v1/ai/custom-tools lists them); leave \"tool\" out to make a new one", id)
		}
		if req.Name == "" {
			req.Name = old.Name
		}
		n = old.Versions[len(old.Versions)-1].N + 1
	}
	if m := req.check(); m != "" {
		return errors.New("this is not valid, fix it first: " + m)
	}
	d := req.Definition
	what := fmt.Sprintf("Saves a new tool %q", req.Name)
	if id != "" {
		what = fmt.Sprintf("Saves version %d of the tool %q", n, req.Name)
	}
	effects := []string{what + "."}
	other := !p.Role.AtLeast(authn.Admin) && !slices.Contains(toolBases, d.Base)
	switch {
	case other:
		effects = append(effects, "It is built from "+d.Base+", so an administrator has to build it; nothing is built now.")
	case d.Install != "":
		effects = append(effects, fmt.Sprintf("Builds it from %s now: the install command below runs in a container that can reach only %s.", d.Base, strings.Join(st.Registries, ", ")), "Then runs its tests with no network and no secrets.")
	default:
		effects = append(effects, fmt.Sprintf("Builds it from %s now, installing nothing, and runs its tests with no network and no secrets.", d.Base))
	}
	if len(d.Hosts)+len(d.Secrets) > 0 {
		effects = append(effects, fmt.Sprintf("It asks to reach %s and to be given %s. It gets nothing until an administrator grants it.", firstOf(strings.Join(d.Hosts, ", "), "no host"), firstOf(strings.Join(d.Secrets, ", "), "no secret")))
	}
	effects = append(effects, "Nothing can call it until an administrator approves it on its page.")
	// The card shows everything that will be saved, in a form a person can read.
	var b strings.Builder
	fmt.Fprintf(&b, "Base image: %s\nInstall: %s\nRun: %s\n", d.Base, firstOf(d.Install, "(nothing)"), strings.Join(d.Run, " "))
	for _, a := range d.Args {
		fmt.Fprintf(&b, "Argument %s (%s, required: %v): %s\n", a.Name, a.Type, a.Required, a.Description)
	}
	for _, f := range d.Files {
		fmt.Fprintf(&b, "\n----- %s -----\n%s\n", f.Path, f.Content)
	}
	for _, t := range d.Tests {
		args, _ := json.Marshal(t.Args)
		fmt.Fprintf(&b, "\nTest %s: %s must give %q", t.Name, args, t.Contains)
	}
	act.Spec, _ = json.Marshal(req)
	act.Pipeline, act.Detail, act.Effects = id, b.String(), effects
	if act.Title == "" {
		act.Title = "Save the tool " + req.Name
	}
	return nil
}

// buildDownloads says whether confirming a tool card fetches code from outside: an install command, or a base image
// that is not one of those offered. Autopilot leaves such a card to the person.
func buildDownloads(spec json.RawMessage) bool {
	var req customToolRequest
	return json.Unmarshal(spec, &req) != nil || req.Definition.Install != "" || !slices.Contains(toolBases, req.Definition.Base)
}

// doSaveTool saves what the card showed, as the person, and starts its build. A build that cannot start leaves the tool
// saved and says why.
func (s *Server) doSaveTool(ctx context.Context, p Principal, ip string, a AssistAction) (string, string, *apiError) {
	if !s.loadCustomToolSettings(ctx).Enabled {
		return "", "", &apiError{http.StatusConflict, ErrorJSON{Error: "tools were turned off after this card was prepared"}}
	}
	var req customToolRequest
	if json.Unmarshal(a.Spec, &req) != nil {
		return "", "", badRequest("this is no longer valid")
	}
	t, apiErr := s.saveCustomTool(ctx, p, ip, a.Pipeline, req, ", written by the assistant, confirmed by the person")
	if apiErr != nil {
		return "", "", apiErr
	}
	n := t.Versions[len(t.Versions)-1].N
	result := fmt.Sprintf("Saved the tool %q (id %s, version %d)", t.Name, t.ID, n)
	if _, apiErr := s.startToolCheck(ctx, p, ip, t.ID, n); apiErr != nil {
		result += "; it was not built: " + apiErr.body.Error
	} else {
		result += " and started its build and tests. Read them with GET /v1/ai/custom-tools/" + t.ID
	}
	result += fmt.Sprintf(". Once an administrator approves it, it is called %s%s", customToolPrefix, slugUnderscore(t.ID))
	return result + ".", fmt.Sprintf("/tools/%s?version=%d", t.ID, n), nil
}

// toolCheckView is a saved tool's build and tests as its card shows them.
func (s *Server) toolCheckView(ctx context.Context, link string) (RunViewJSON, error) {
	path, q, _ := strings.Cut(link, "?version=")
	n, err := strconv.Atoi(q)
	if err != nil {
		return RunViewJSON{}, err
	}
	t, err := s.customTool(ctx, path[strings.LastIndex(path, "/")+1:])
	if err != nil {
		return RunViewJSON{}, err
	}
	for _, v := range t.Versions {
		if v.N != n {
			continue
		}
		out := RunViewJSON{Title: fmt.Sprintf("%s v%d: build and tests", t.Name, n), Status: "waiting", Waiting: "It has not been built. Open the tool to build it."}
		c := v.Check
		if c == nil {
			return out, nil
		}
		out.Waiting = ""
		out.Status = map[string]string{toolBuilding: "running", toolPassed: "succeeded", toolFailed: "failed"}[c.Status]
		for _, r := range c.Results {
			status := "failed"
			if r.OK {
				status = "succeeded"
			}
			out.Steps = append(out.Steps, RunViewStep{Name: r.Name, Status: status})
			if !r.OK && out.Output == "" {
				out.Output = lastOf(r.Name+": "+r.Error, runViewOutput)
			}
		}
		if c.Error != "" {
			out.Output = lastOf(c.Error+"\n"+c.Log, runViewOutput)
		}
		return out, nil
	}
	return RunViewJSON{}, errors.New("no such version")
}
