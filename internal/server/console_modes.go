package server

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
)

// How the assistant works on a message, as other coding agents offer it (design note 053): it asks before it changes
// anything; or file changes in the sandbox are accepted without asking; or it only plans, and nothing is changed until the
// person says to carry the plan out. Autopilot is the fourth way and has its own switch. Plan only is enforced here, at the
// places every tool call passes, so it does not depend on the model doing as it is told.

const (
	modeAsk   = ""
	modeEdits = "edits"
	modePlan  = "plan"
	// modeAuto is what the person chooses so that the assistant picks one of the three for each message (design note
	// 057). It is never a mode in force: the one in force is always ask, edits or plan.
	modeAuto = "auto"

	setModeTool = "set_mode"
)

type modeKey struct{}

// modeState is the way of working in force for one message. It can change during the message only when the person
// chose Auto or turned autopilot on, and then only among ask, edits and plan: each of those is enforced by the server
// where every call passes, so a choice never widens what the assistant may do beyond what that mode allows.
type modeState struct {
	mu         sync.Mutex
	cur        string
	choosable  bool
	lastChoice string
}

func newModeState(requested string, autopilot bool) *modeState {
	if requested == modeAuto {
		return &modeState{cur: modeAsk, choosable: true}
	}
	return &modeState{cur: requested, choosable: autopilot && requested == modeAsk}
}

func modeStateFrom(ctx context.Context) *modeState {
	m, _ := ctx.Value(modeKey{}).(*modeState)
	return m
}

func modeFrom(ctx context.Context) string {
	m := modeStateFrom(ctx)
	if m == nil {
		return modeAsk
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cur
}

// modeChoosable says whether the assistant may choose how to work on this message.
func modeChoosable(ctx context.Context) bool {
	m := modeStateFrom(ctx)
	return m != nil && m.choosable
}

// lookupSetMode is the assistant choosing how to work (ask, edits or plan), where the person has left that to it.
func (s *Server) lookupSetMode(ctx context.Context, raw json.RawMessage) (string, error) {
	m := modeStateFrom(ctx)
	if m == nil || !m.choosable {
		return "", errors.New("the person chooses how you work here; set_mode is for Auto mode and autopilot")
	}
	var a struct {
		Mode string `json:"mode"`
		Why  string `json:"why"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return "", err
	}
	want := a.Mode
	switch want {
	case "ask":
		want = modeAsk
	case modeEdits, modePlan:
	default:
		return "", errors.New(`mode: "ask", "edits" or "plan"`)
	}
	why := truncate(strings.TrimSpace(a.Why), 200)
	if why == "" {
		return "", errors.New("why: say in a few words why this way of working fits")
	}
	m.mu.Lock()
	m.cur, m.lastChoice = want, a.Mode
	m.mu.Unlock()
	_ = s.audit(ctx, principalFrom(ctx), "", "assistant.mode.choose", "assistant", a.Mode+": "+why, true)
	return map[string]string{
		"ask":   "Working in Ask mode: every change asks the person first.",
		"edits": "Working in Accept edits mode: file changes under /work in the sandbox run without asking; commands and every other change still ask.",
		"plan":  "Working in Plan mode: nothing is changed. Look things up, then answer with the plan. When the person says to carry it out, choose ask or edits.",
	}[a.Mode], nil
}

var errPlanOnly = errors.New("plan mode is on: nothing is changed. Look things up as you need to, then answer with the plan, step by step; the person chooses to have it carried out")

// changesInPlanMode says whether a tool call would change something and so does not run while only planning. What is not
// known to only look is refused: a plugin's tool, whatever it does.
func changesInPlanMode(c lookupCall) bool {
	var a struct {
		Command string   `json:"command"`
		Method  string   `json:"method"`
		Secrets []string `json:"secrets"`
	}
	_ = json.Unmarshal(c.Args, &a)
	switch {
	case strings.HasPrefix(c.Tool, pluginToolPrefix), c.Tool == approvePlanTool:
		return true
	case c.Tool == forgelineAPITool:
		return !strings.EqualFold(strings.TrimSpace(a.Method), "GET")
	case c.Tool == runShellTool, c.Tool == runHostTool:
		return len(a.Secrets) > 0 || !readOnlyCommand(a.Command)
	case c.Tool == memoryTool:
		return a.Command != "view" && a.Command != "search" && a.Command != "related"
	}
	return changesSomething(c.Tool) || isCLIChange(c)
}

// planModeReads are the program's own tools that still go to their usual card while planning: they reach out to read.
var planModeReads = map[string]bool{"WebFetch": true, "WebSearch": true}

func modeGuidance(ctx context.Context) string {
	if modeChoosable(ctx) {
		return "\n\nThe person has left it to you how to work on each message: call set_mode before you act. Choose plan for work that is large, risky, spans several systems or is unclear: then change nothing, look things up, and answer with a short numbered plan. Choose edits for routine file work in your sandbox. Choose ask for everything else, and when the person says to carry out a plan, choose ask or edits. Say in one line why. You start in ask. Choosing a mode never lets you do more than that mode allows, and what always asks still asks."
	}
	if modeFrom(ctx) != modePlan {
		return ""
	}
	return "\n\nPlan mode is on. Change nothing: no file writes, no commands beyond ones that only look, no cards, no proposals, no changes to Forgeline or any cloud; such calls are refused. Find out what you need by reading, then answer with a short numbered plan of what you would do, naming the files, commands and changes, and what you could not check. Do not ask for approval: the person gets a button to have the plan carried out."
}
