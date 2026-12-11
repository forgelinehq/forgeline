package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// Working like a colleague (design note 052, slice 1): the assistant can ask the person a question and wait, and
// keep a visible plan. Both exist only where a person is watching the run (the console's chat stream); an agent run,
// an MCP client or a plain request has nobody to ask, so the tools are not offered there.

const (
	askUserTool    = "ask_user"
	updatePlanTool = "update_plan"
	maxQuestionLen = 400
	maxOptionLen   = 80
	maxOptions     = 4
	maxAnswerLen   = 1000
	maxPlanItems   = 12
	maxPlanText    = 120
)

// The wall time one question may take (not counting the time spent waiting for the person); and how long it waits for an answer.
var assistantWall = 5 * time.Minute

// How long the assistant waits for an answer; time spent waiting does not count against its budget.
var questionTimeout = 10 * time.Minute

// autopilotChooses is the answer to a question while autopilot is on: the person is not asked.
const autopilotChooses = "Autopilot is on, so the person was not asked. Choose the option you would recommend, say in your answer which one you chose and why, and carry on with the task."

type asker func(question string, options []string) (string, error)
type askerKey struct{}

// askerFrom is the way to ask the person a question, or nil where nobody is present. An agent never has one.
func askerFrom(ctx context.Context) asker {
	if scopeFrom(ctx) != nil {
		return nil
	}
	a, _ := ctx.Value(askerKey{}).(asker)
	return a
}

// A question is shown and waited for through the same book as approvals, as a different kind.
func (s *Server) askPerson(ctx context.Context, p Principal, question string, options []string, shown func(id string, wait time.Duration), answered func(id, answer string)) (string, error) {
	conv, _ := ctx.Value(autopilotConvKey{}).(string)
	pa := &pendingApproval{who: p.Name, tool: askUserTool, kind: "question", conv: conv, answer: make(chan string, 1)}
	id := s.approvals.add(pa)
	defer s.approvals.remove(id)
	shown(id, questionTimeout)
	t := time.NewTimer(questionTimeout)
	defer t.Stop()
	select {
	case a := <-pa.answer:
		answered(id, a)
		return a, nil
	case <-t.C:
		answered(id, "")
		return "", errors.New("nobody answered in time")
	case <-ctx.Done():
		return "", errors.New("the person left before answering")
	}
}

func (s *Server) handleAssistantQuestion(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Answer string `json:"answer"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	req.Answer = strings.TrimSpace(req.Answer)
	if req.Answer == "" || len(req.Answer) > maxAnswerLen {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("answer: 1 to %d characters", maxAnswerLen))
		return
	}
	if !s.approvals.resolveKind(r.PathValue("id"), principalFrom(r.Context()).Name, "question", req.Answer) {
		writeError(w, http.StatusNotFound, "no question of yours is waiting for that answer (it may have expired)")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"answer": req.Answer})
}

// lookupAskUser stops the run on a question and returns the answer to the model as data.
func (s *Server) lookupAskUser(ctx context.Context, raw json.RawMessage) (string, error) {
	var a struct {
		Question string   `json:"question"`
		Options  []string `json:"options"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return "", err
	}
	a.Question = strings.TrimSpace(a.Question)
	if a.Question == "" || len(a.Question) > maxQuestionLen {
		return "", fmt.Errorf("question: 1 to %d characters", maxQuestionLen)
	}
	if len(a.Options) > maxOptions {
		return "", fmt.Errorf("options: at most %d (the person can always type their own answer)", maxOptions)
	}
	for i, o := range a.Options {
		a.Options[i] = strings.TrimSpace(o)
		if a.Options[i] == "" || len(a.Options[i]) > maxOptionLen {
			return "", fmt.Errorf("options[%d]: 1 to %d characters", i, maxOptionLen)
		}
	}
	ask := askerFrom(ctx)
	if ask == nil {
		return "", errors.New("nobody is here to answer; make the most reasonable assumption, say that you assumed it, and carry on")
	}
	ans, err := ask(a.Question, a.Options)
	if err != nil {
		return "", fmt.Errorf("%v; carry on with the most reasonable assumption and say what you assumed, or stop and say what you need", err)
	}
	if ans == autopilotChooses {
		return ans, nil
	}
	return "The person answered: " + ans, nil
}

type planItem struct {
	Text   string `json:"text"`
	Status string `json:"status"` // todo, doing or done
}

// lookupUpdatePlan replaces the visible to-do list. The model owns it; the person watches it.
func (s *Server) lookupUpdatePlan(ctx context.Context, raw json.RawMessage) (string, error) {
	var a struct {
		Items []planItem `json:"items"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return "", err
	}
	if len(a.Items) == 0 || len(a.Items) > maxPlanItems {
		return "", fmt.Errorf("items: 1 to %d", maxPlanItems)
	}
	for i := range a.Items {
		a.Items[i].Text = strings.TrimSpace(a.Items[i].Text)
		if a.Items[i].Text == "" || len(a.Items[i].Text) > maxPlanText {
			return "", fmt.Errorf("items[%d].text: 1 to %d characters", i, maxPlanText)
		}
		if st := a.Items[i].Status; st != "todo" && st != "doing" && st != "done" {
			return "", fmt.Errorf("items[%d].status: todo, doing or done", i)
		}
	}
	if obs := lookupObserver(ctx); obs != nil {
		b, _ := json.Marshal(a.Items)
		obs(assistEvent{Kind: evPlan, Content: string(b)})
	}
	return "The plan is updated and the person can see it. Carry on with the step that is doing.", nil
}

// workRules is how the assistant works, whatever backend runs it (note 059): the one text every path includes, so a rule
// fixed here holds for the API, the Claude Code engine and every ACP agent. It is about finishing the job, not about tools.
const workRules = "\n\nHow you finish a job:" +
	"\n- Do what you are asked with the tools you have. Never answer \"I can't, you do it\" before you have tried: the console's own API (forgeline_api) does what the person can do in the console, and the shell, AWS and runbook tools do the rest. Say you could not do something only after trying, and say what you tried." +
	"\n- When something you need does not exist yet (a runbook, a skill, an agent, a workflow, a blueprint), make it, then use it. Do not stop and send the person to a page to make it." +
	"\n- A scheduled or background run cannot ask anyone and cannot use a one-off command that needs approval. For a check that must repeat (a disk report on some servers, a status read), make a runbook of kind check that reads what is needed, then make the agent or workflow call that runbook." +
	"\n- Check your work. After you create or change something, read it back or run it (a check, a read-only run, a lookup) and look at the result before you say it is done. Say what you verified and what you could not verify." +
	"\n- Report results, not intentions. A table of \"not checked\" is not a result: if you could not get the data, say that first, then what you tried and what would make it work. Never present a guess as a finding." +
	"\n- When the person asked you to do something, do it and recommend one way, instead of listing options for them to choose between. Ask only when the answer changes the work and you cannot find it out."

// howYouWork is workRules for a person's chat. An agent has its own instructions and gets none.
func howYouWork(ctx context.Context) string {
	if scopeFrom(ctx) != nil {
		return ""
	}
	return workRules
}

// workGuidance is how the assistant is told to behave (note 052): plan, find out before asking, ask when the answer
// changes the work, and try another way before saying it cannot.
func workGuidance(ctx context.Context) string {
	if scopeFrom(ctx) != nil {
		return ""
	}
	var b strings.Builder
	b.WriteString(workRules)
	b.WriteString("\n\nHow to work: act like a careful colleague, not a menu. Find things out with lookups before you ask. When a lookup is cut off, fails or finds nothing, try another way (a narrower filter, another lookup) before you say you cannot, and say what you could not check. Answer what was asked, at the level asked: if the person names a service, an account or a breakdown (per service, by repo), give exactly that, not a different scope you found easier. Read what a lookup says before you repeat it; ask the summarising lookup for the one thing needed (a filter, a severity, a name) instead of fetching everything and being cut off. If you could only cover part of it, say which part and carry on with the rest in the same turn.")
	if lookupObserver(ctx) != nil {
		b.WriteString(" For anything that takes several steps, call " + updatePlanTool + " first and keep it current as you go; it costs nothing.")
		b.WriteString(" When you prepare a card, say what it will do and stop there: the person's answer (confirmed or dismissed) arrives as their next message, so never ask them to tell you, and carry on with the rest of the plan when it does.")
	}
	if askerFrom(ctx) != nil {
		b.WriteString(" When the answer changes what you would do and you cannot find it out (two clusters match, which account, which time range), call " + askUserTool + " with two to four options instead of guessing. Never ask permission to read.")
	}
	if a := autopilotFrom(ctx); a != nil && a.active() {
		b.WriteString(autopilotGuidance(a))
	}
	b.WriteString(" To change something in Forgeline that already exists (update an agent or a skill, archive or delete one, edit a team or workflow), use " + forgelineAPITool + " rather than creating a copy: it calls the console's own API as the person. Look at what is there first with a GET.")
	b.WriteString(" Look after your own setup. When something you need is held back (the shell, changing AWS, memory, a model that cannot make tool calls), call " + doctorTool + ", say plainly what is holding you back and prepare the card that turns it on, so the person answers once instead of being told you cannot. What is held back can change while you talk (an administrator turns the shell on, a card is confirmed), so never say something is held back from an earlier answer or from memory: call " + doctorTool + " again first. When a tool fails and you then work out what works (a command form, an argument, a service quirk), save a short lesson with the " + memoryTool + " tool in /memories/me/lessons.md, and read that file when you start related work, so you do not make the same mistake again. Do the same when the person corrects you (\"no, that cluster is the other one\", \"I meant ...\"): once you have the right answer, save the correction as a short lesson in the same file, so you start from it next time.")
	return b.String()
}
