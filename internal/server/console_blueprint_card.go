package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/forgelinehq/forgeline/internal/blueprint"
	"github.com/forgelinehq/forgeline/internal/docstore"
)

// The assistant writes a blueprint (design note 035) as a card that shows all of it. Confirm saves it as the person
// and starts a preview, which the card then follows. A preview reads the account and changes nothing. Sending it for
// approval stays on the canvas, and building it still needs a different administrator.

const actSaveBlueprint = "save_blueprint"

const blueprintCardChecks = 12

// lookupBlueprintFormat tells the assistant how a blueprint is written and which services it may not use.
func (s *Server) lookupBlueprintFormat(ctx context.Context, _ json.RawMessage) (string, error) {
	off, readOnly, err := s.awsServiceLevels(ctx)
	if err != nil {
		return "", errors.New("the access policy could not be read, so no blueprint can be drafted until it can")
	}
	return `Save one with prepare_action, action "save_blueprint", spec {"name","description","target":{"cloud":"aws","account": an id from aws_accounts,"region"},"blocks":[...],"links":[...]}. To change a saved one add "blueprint": its id, and give the whole new list of blocks and links (read it first with GET /v1/blueprints/{id}); leave x and y out.

` + blueprintFormat + switchesNote(off, readOnly), nil
}

// blueprintDraft is what a card holds: the design, with the revision it changes (0 for a new one).
func (s *Server) blueprintDraft(ctx context.Context, id string, body blueprintBody) (cur, next blueprint.Blueprint, e *httpErr) {
	if id == "" {
		next, e = s.newBlueprint(ctx, body)
	} else {
		var saved StoredBlueprint
		saved, next, e = s.changedBlueprint(ctx, id, body)
		cur = saved.Blueprint
	}
	if e != nil {
		return cur, next, e
	}
	off, readOnly, err := s.awsServiceLevels(ctx)
	if err != nil {
		return cur, next, refusal(http.StatusServiceUnavailable, "the access policy could not be read")
	}
	if why := aiMayChange(cur, next, off, readOnly); why != "" {
		return cur, next, refusal(http.StatusForbidden, why)
	}
	return cur, next, nil
}

func (s *Server) prepareSaveBlueprint(ctx context.Context, id string, spec json.RawMessage, act *AssistAction) error {
	var body blueprintBody
	dec := json.NewDecoder(strings.NewReader(string(spec)))
	dec.DisallowUnknownFields()
	if len(spec) == 0 || len(spec) > maxActionYAML || dec.Decode(&body) != nil {
		return errors.New("spec is not a blueprint; call blueprint_format and use only the fields it names")
	}
	body.Revision = 0
	if id != "" {
		cur, err := s.loadBlueprint(ctx, id)
		if errors.Is(err, docstore.ErrNotFound) {
			return fmt.Errorf("no blueprint %q (GET /v1/blueprints lists them); leave \"blueprint\" out to make a new one", id)
		} else if err != nil {
			return errors.New("could not read the blueprint")
		}
		// What is not said stays as it is, and the card changes the revision read now.
		body.Revision = cur.Revision
		if body.Name == "" {
			body.Name = cur.Name
		}
		if body.Description == "" {
			body.Description = cur.Description
		}
		if body.Target == (blueprint.Target{}) {
			body.Target = cur.Target
		}
		if body.Target != cur.Target {
			return errors.New("the assistant does not move a blueprint to another account or region; leave target out, or make a new blueprint")
		}
		keepPlaces(cur.Blueprint, body.Blocks)
	}
	cur, next, e := s.blueprintDraft(ctx, id, body)
	if e != nil {
		return errors.New("this is not valid, fix it first: " + e.msg)
	}
	where := fmt.Sprintf("AWS account %s, %s", next.Target.Account, next.Target.Region)
	var effects []string
	if id == "" {
		effects = []string{fmt.Sprintf("Saves a new blueprint %q for %s, with %d block(s).", next.Name, where, len(next.Blocks))}
	} else {
		effects = []string{fmt.Sprintf("Changes the saved blueprint %q (%s), now at revision %d.", cur.Name, where, body.Revision)}
		effects = append(effects, blueprint.Diff(cur, next)...)
	}
	for i, c := range next.Checks() {
		if i == blueprintCardChecks {
			effects = append(effects, "More checks are on the canvas.")
			break
		}
		effects = append(effects, "Check: "+c.Text)
	}
	effects = append(effects, "Then previews it: OpenTofu reads the account and says what building it would add, change or remove. Nothing in AWS changes.",
		"Building it takes Send for approval on the canvas, and a different administrator.")
	detail, _ := json.MarshalIndent(map[string]any{"name": next.Name, "description": next.Description, "target": next.Target, "blocks": next.Blocks, "links": next.Links}, "", "  ")
	act.Spec, _ = json.Marshal(body)
	act.Pipeline, act.Detail, act.Effects = id, string(detail), effects
	if act.Title == "" {
		act.Title = "Save the blueprint " + next.Name
	}
	return nil
}

// doSaveBlueprint saves what the card showed, checking it again, and starts a preview. A preview that cannot start
// leaves the blueprint saved and says why.
func (s *Server) doSaveBlueprint(ctx context.Context, p Principal, ip string, a AssistAction) (string, string, *apiError) {
	var body blueprintBody
	if json.Unmarshal(a.Spec, &body) != nil {
		return "", "", badRequest("this is no longer valid")
	}
	refused := func(e *httpErr) (string, string, *apiError) {
		return "", "", &apiError{e.status, ErrorJSON{Error: e.msg}}
	}
	if _, _, e := s.blueprintDraft(ctx, a.Pipeline, body); e != nil {
		return refused(e)
	}
	const how = ", written by the assistant, confirmed by the person"
	var b StoredBlueprint
	var e *httpErr
	if a.Pipeline == "" {
		b, e = s.createBlueprint(ctx, p, ip, body, how)
	} else {
		b, e = s.updateBlueprint(ctx, p, ip, a.Pipeline, body, how)
	}
	if e != nil {
		return refused(e)
	}
	result := fmt.Sprintf("Saved the blueprint %q (id %s, revision %d)", b.Name, b.ID, b.Revision)
	if _, e := s.startBlueprintPlan(ctx, p, ip, b.ID, planRequest{}); e != nil {
		result += "; no preview was started: " + e.msg
	} else {
		result += fmt.Sprintf(" and started its preview. Read it with GET /v1/blueprints/%s/plan", b.ID)
	}
	return result + ".", fmt.Sprintf("/design/%s?revision=%d", b.ID, b.Revision), nil
}

// blueprintPlanView is the preview of a saved blueprint as its card shows it.
func (s *Server) blueprintPlanView(ctx context.Context, link string) (RunViewJSON, error) {
	path, q, _ := strings.Cut(link, "?revision=")
	rev, err := strconv.Atoi(q)
	if err != nil {
		return RunViewJSON{}, err
	}
	b, err := s.loadBlueprint(ctx, path[strings.LastIndex(path, "/")+1:])
	if err != nil {
		return RunViewJSON{}, err
	}
	out := RunViewJSON{Title: b.Name + ": preview", Status: "waiting", Waiting: "There is no preview of this version. Open the canvas and choose Preview changes."}
	var p storedPlan
	if err := s.docs.Get(ctx, kindBPPlan, b.ID, &p); errors.Is(err, docstore.ErrNotFound) {
		return out, nil
	} else if err != nil {
		return RunViewJSON{}, err
	}
	// A removal preview, or one of another version, is not what this card saved.
	if p.Revision != rev || p.Removal != "" {
		return out, nil
	}
	out.Waiting = ""
	switch p.Status {
	case planPlanning:
		out.Status = "running"
	case planFailed:
		out.Status, out.Output = "failed", lastOf(p.Error, runViewOutput)
	default:
		out.Status = "succeeded"
		out.Title = fmt.Sprintf("%s: preview, %d to add, %d to change, %d to remove (nothing built)", b.Name, p.Add, p.Change, p.Remove)
		for _, c := range p.Changes {
			out.Steps = append(out.Steps, RunViewStep{Name: c.Address, Status: "to " + c.Action})
		}
		var found []string
		for _, f := range p.Guardrails {
			found = append(found, fmt.Sprintf("%s %s: %s", f.Level, f.Address, f.Rule))
		}
		out.Output = lastOf(strings.Join(found, "\n"), runViewOutput)
	}
	return out, nil
}
