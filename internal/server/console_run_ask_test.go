package server

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgelinehq/forgeline/internal/authn"
)

// A waiting run's card says what it asks and who may answer, and an answer sent for a question the run has left behind
// is refused.
func TestARunCardAsksTheGraphsQuestion(t *testing.T) {
	m := newMCPHarness(t)
	m.turnOn()
	// The loop asks the same question again after "again".
	nodes := []WFNode{{ID: "start", Kind: nodeStart}, {ID: "ok", Kind: nodeAsk, Question: "Go ahead?", Choices: []string{"again", "stop"}}, {ID: "done", Kind: nodeEnd}}
	edges := []WFEdge{wire("start", "ok"), branchWire("ok", "ok", "again"), branchWire("ok", "done", "stop")}
	w := newWorkflow(t, m.admin, graphBody("Ask", nodes, edges))
	run, view := confirmedRun(m, w.ID)
	m.waitRun(run, wfWaiting)
	ask := view().Ask
	if ask == nil || ask.Run != run || ask.Node != "ok" || ask.Visit != 1 || ask.Stage != nil || ask.Question != "Go ahead?" || strings.Join(ask.Choices, ",") != "again,stop" || !ask.May || ask.Who != "" {
		t.Fatalf("ask = %+v", ask)
	}
	answer := func(want int, node string, visit int, say string) string {
		t.Helper()
		return string(m.admin.expect(want, "POST", "/v1/ai/workflow-runs/"+run+"/answer", map[string]any{"answer": say, "node": node, "visit": visit}))
	}
	answer(409, "another", 1, "again")
	answer(409, "ok", 2, "again")
	answer(200, "ok", 1, "again")
	m.waitFor("the question to be asked again", func() bool { a := view().Ask; return a != nil && a.Visit == 2 })
	if out := answer(409, "ok", 1, "stop"); !strings.Contains(out, "moved on") {
		t.Errorf("a late answer: %s", out)
	}
	answer(200, "ok", 2, "stop")
	m.waitRun(run, wfSucceeded)
	if a := view().Ask; a != nil {
		t.Errorf("a finished run asks %+v", a)
	}
}

// Who the card says may answer is who the server lets answer.
func TestARunCardSaysWhoMayAnswer(t *testing.T) {
	m := newMCPHarness(t)
	m.turnOn()
	ctx := t.Context()
	for name, c := range map[string]struct {
		answerers []string
		may       map[string]bool
		who       string
	}{
		"nobody named": {nil, map[string]bool{"ada admin": true, "dev developer": false}, "an administrator answers"},
		// Someone named who has since been made a viewer may not.
		"named": {[]string{"dev"}, map[string]bool{"ada admin": false, "dev developer": true, "dev viewer": false}, ""},
	} {
		nodes := []WFNode{{ID: "start", Kind: nodeStart}, {ID: "ok", Kind: nodeAsk, Question: "Go?", Answerers: c.answerers}, {ID: "done", Kind: nodeEnd}}
		w := newWorkflow(t, m.admin, graphBody("Who "+name, nodes, []WFEdge{wire("start", "ok"), wire("ok", "done")}))
		id := m.startWF(m.admin, w.ID, 202).ID
		run := m.waitRun(id, wfWaiting)
		for person, may := range c.may {
			who, role, _ := strings.Cut(person, " ")
			ask := m.srv.workflowRunAsk(ctx, Principal{Name: who, Role: authn.Role(role)}, run)
			if ask == nil || ask.May != may || (ask.Who == "") != may {
				t.Errorf("%s, %s: %+v", name, person, ask)
			}
		}
		if c.who != "" {
			if ask := m.srv.workflowRunAsk(ctx, Principal{Name: "dev", Role: authn.Developer}, run); !strings.Contains(ask.Who, c.who) {
				t.Errorf("who = %q", ask.Who)
			}
		}
		// A workflow that is gone or made again cannot say what it asks.
		run.Hash = "another"
		if ask := m.srv.workflowRunAsk(ctx, Principal{Name: "ada", Role: authn.Admin}, run); ask != nil {
			t.Errorf("%s: a question from another workflow: %+v", name, ask)
		}
	}
}

// A staged run's card asks to release the stage it waits at, and no later one.
func TestARunCardAsksToReleaseAStage(t *testing.T) {
	m := newMCPHarness(t)
	m.turnOn()
	a := newAgent(t, m.admin, agentBody("Worker", nil, nil, "T0"))
	w := newWorkflow(t, m.admin, wfBody("Gates", []WFStage{
		{Name: "Look", Steps: []WFStep{step(a.ID, "look")}},
		{Name: "First", Gate: true, Steps: []WFStep{step(a.ID, "one")}},
		{Name: "Second", Gate: true, Steps: []WFStep{step(a.ID, "two")}},
	}))
	m.llm.script("L", "ONE", "TWO")
	run, view := confirmedRun(m, w.ID)
	m.waitRun(run, wfWaiting)
	ask := view().Ask
	if ask == nil || ask.Stage == nil || *ask.Stage != 1 || ask.Node != "" || !ask.May || !strings.Contains(ask.Question, "First") {
		t.Fatalf("ask = %+v", ask)
	}
	stored, _ := m.srv.loadRun(t.Context(), run)
	if dev := m.srv.workflowRunAsk(t.Context(), Principal{Name: "dev", Role: authn.Developer}, stored); dev == nil || dev.May || dev.Who == "" {
		t.Errorf("a developer: %+v", dev)
	}
	release := func(want, stage int) {
		t.Helper()
		m.admin.expect(want, "POST", fmt.Sprintf("/v1/ai/workflow-runs/%s/release?stage=%d", run, stage), map[string]any{})
	}
	m.dev.expect(403, "POST", "/v1/ai/workflow-runs/"+run+"/release?stage=1", map[string]any{})
	release(409, 2)
	release(200, 1)
	m.waitFor("the second approval", func() bool { a := view().Ask; return a != nil && a.Stage != nil && *a.Stage == 2 })
	release(409, 1)
	release(200, 2)
	m.waitRun(run, wfSucceeded)
}

// Answering is a person's: the assistant's way into the console's API takes neither route.
func TestTheAssistantCannotAnswerARun(t *testing.T) {
	m := newMCPHarness(t)
	m.turnOn()
	w := newWorkflow(t, m.admin, graphBody("Ask", []WFNode{{ID: "start", Kind: nodeStart}, {ID: "ok", Kind: nodeAsk, Question: "Go?"}, {ID: "done", Kind: nodeEnd}},
		[]WFEdge{wire("start", "ok"), wire("ok", "done")}))
	id := m.startWF(m.admin, w.ID, 202).ID
	m.waitRun(id, wfWaiting)
	for _, path := range []string{"/v1/ai/workflow-runs/" + id + "/answer", "/v1/ai/workflow-runs/" + id + "/release"} {
		evs := m.run(m.admin, map[string]any{"message": "answer it", "autopilot": map[string]any{"minutes": 5, "steps": 5}},
			lookupReply("forgeline_api", map[string]any{"method": "POST", "path": path, "body": map[string]any{"answer": "yes"}}), "Done.")
		if all, _ := json.Marshal(evs); !strings.Contains(string(all), "the assistant can change these parts of Forgeline") {
			t.Errorf("%s: %s", path, all)
		}
	}
	if r := m.wfRun(id); r.Status != wfWaiting {
		t.Errorf("run = %s", r.Status)
	}
	// Once cancelled it asks nothing, though it still records where it was waiting.
	m.admin.expect(200, "POST", "/v1/ai/workflow-runs/"+id+"/cancel", nil)
	if ask := m.srv.workflowRunAsk(t.Context(), Principal{Name: "ada", Role: authn.Admin}, m.wfRun(id)); ask != nil {
		t.Errorf("a cancelled run asks %+v", ask)
	}
}

const runAskCases = `
import { askKey, askRequest } from './runask.mjs';

let failed = 0;
const eq = (name, got, want) => {
  const g = JSON.stringify(got), w = JSON.stringify(want);
  if (g !== w) { failed++; console.error('FAIL ' + name + '\n  got  ' + g + '\n  want ' + w); }
};
const graph = { run: 'r 1', node: 'ok', visit: 2, may: true }, staged = { run: 'r2', stage: 0, may: true };
eq('an answer names its question', askRequest(graph, 'go'), { path: '/v1/ai/workflow-runs/r%201/answer', body: { answer: 'go', node: 'ok', visit: 2 } });
eq('a release names its stage, the first too', askRequest(staged, 'release'), { path: '/v1/ai/workflow-runs/r2/release?stage=0' });
const keys = [null, graph, { ...graph, visit: 3 }, { ...graph, node: 'two' }, { ...graph, may: false }, { ...graph, run: 'x' }, staged, { ...staged, stage: 1 }, { ...staged, stage: undefined }].map(askKey);
eq('each question has its own key', new Set(keys).size, keys.length);
eq('the same question keeps its key', askKey({ ...graph, question: 'reworded' }), askKey(graph));
if (failed) process.exit(1);
`

func TestRunCardAnswers(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	src, err := uiFiles.ReadFile("ui/lib/runask.js")
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	if err := os.WriteFile(filepath.Join(tmp, "runask.mjs"), src, 0o600); err != nil {
		t.Fatal(err)
	}
	test := filepath.Join(tmp, "cases.mjs")
	if err := os.WriteFile(test, []byte(runAskCases), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(node, test).CombinedOutput(); err != nil {
		t.Fatalf("run answer cases failed:\n%s", out)
	}
}
