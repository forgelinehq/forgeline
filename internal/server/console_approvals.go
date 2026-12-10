package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Needs approval for read tools (design note 026, slice 2). When the access policy says a read tool needs
// approval, a run that has a person on its stream stops before the tool, shows them the call as a card, and
// waits. Only the person who asked can answer, only over their own signed-in session, and only for the
// question that is waiting; no answer in two minutes is a denial. A run that has nobody present (an agent, an
// MCP client, a plain chat request) cannot ask, so the tool is refused there.

var approvalTimeout = 2 * time.Minute

type approver func(c lookupCall) error
type approverKey struct{}

// approverFrom is the way to ask a person, or nil where nobody is present. An agent run never has one, even
// when it was started from a chat that does: an agent acts on its own tool list and cannot borrow the
// person's presence for a tool they did not see.
func approverFrom(ctx context.Context) approver {
	if scopeFrom(ctx) != nil {
		return nil
	}
	a, _ := ctx.Value(approverKey{}).(approver)
	return a
}

type pendingApproval struct {
	who    string
	tool   string
	conv   string      // for a question: the conversation it was asked in
	kind   string      // "" for a read that needs approval, "permission" for a change the assistant asks to make, "question" for ask_user (note 052)
	always bool        // a permission the person may answer "always" to
	answer chan string // approve or deny; for a question, the person's answer
	note   string      // what the person wrote with a no; set before the answer is sent
}

type approvalBook struct {
	mu      sync.Mutex
	pending map[string]*pendingApproval
}

func (b *approvalBook) add(p *pendingApproval) string {
	id := randomID()
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.pending == nil {
		b.pending = map[string]*pendingApproval{}
	}
	b.pending[id] = p
	return id
}

func (b *approvalBook) remove(id string) {
	b.mu.Lock()
	delete(b.pending, id)
	b.mu.Unlock()
}

// resolve hands an answer to the waiting call. It reports whether there was one for this person.
func (b *approvalBook) resolve(id, who, decision string) bool {
	return b.resolveKind(id, who, "", decision)
}

// offersAlways says whether this person has a waiting permission that may be answered "always".
func (b *approvalBook) waiting(id, who string) (exists, always bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	p, ok := b.pending[id]
	if !ok || p.who != who {
		return false, false
	}
	return true, p.kind == "permission" && p.always
}

// resolveApproval answers an approval or a permission (never a question). "always" is only for a permission that
// offered it.
func (b *approvalBook) resolveApproval(id, who, decision, note string) bool {
	b.mu.Lock()
	p, ok := b.pending[id]
	if ok && p.who == who && (p.kind == "" || p.kind == "permission") && (decision != decisionAlways || p.kind == "permission" && p.always) {
		delete(b.pending, id)
		p.note = note
	} else {
		ok = false
	}
	b.mu.Unlock()
	if ok {
		p.answer <- decision
	}
	return ok
}

// resolveKind is resolve for one kind of waiting call: an approval id cannot be answered as a question, or the
// other way round, so a typed answer can never stand in for an approval.
func (b *approvalBook) resolveKind(id, who, kind, decision string) bool {
	b.mu.Lock()
	p, ok := b.pending[id]
	if ok && p.who == who && p.kind == kind {
		delete(b.pending, id)
	} else {
		ok = false
	}
	b.mu.Unlock()
	if ok {
		p.answer <- decision // buffered: the waiter may already have given up
	}
	return ok
}

// askToApprove shows the call to the person and waits for their answer. It returns nil only for an approval.
func (s *Server) askToApprove(ctx context.Context, p Principal, c lookupCall, shown func(id string, wait time.Duration), decided func(id, decision string)) error {
	pa := &pendingApproval{who: p.Name, tool: c.Tool, answer: make(chan string, 1)}
	id := s.approvals.add(pa)
	defer s.approvals.remove(id)
	shown(id, approvalTimeout)
	t := time.NewTimer(approvalTimeout)
	defer t.Stop()
	select {
	case d := <-pa.answer:
		decided(id, d)
		if d == "approve" {
			return nil
		}
		return errors.New(c.Tool + " was denied by " + p.Name + " when asked")
	case <-t.C:
		decided(id, "expired")
		return errors.New("nobody approved " + c.Tool + " in time, so it did not run")
	case <-ctx.Done():
		decided(id, "expired")
		return errors.New("the run ended, or the person left, before approving " + c.Tool + ", so it did not run")
	}
}

func (s *Server) handleAssistantApproval(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Decision string `json:"decision"`
		Feedback string `json:"feedback"` // with a no: what to do instead
	}
	if !readJSON(w, r, &req) {
		return
	}
	if req.Decision != "approve" && req.Decision != "deny" && req.Decision != decisionAlways {
		writeError(w, http.StatusBadRequest, "decision must be approve, always or deny")
		return
	}
	p := principalFrom(r.Context())
	if req.Decision == decisionAlways {
		if exists, always := s.approvals.waiting(r.PathValue("id"), p.Name); exists && !always {
			writeError(w, http.StatusBadRequest, "this cannot be allowed ahead of time; answer once or deny")
			return
		}
	}
	note := strings.TrimSpace(req.Feedback)
	if note != "" && req.Decision != "deny" || len(note) > maxAnswerLen {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("feedback goes with a no, in at most %d characters", maxAnswerLen))
		return
	}
	if !s.approvals.resolveApproval(r.PathValue("id"), p.Name, req.Decision, note) {
		writeError(w, http.StatusNotFound, "no question of yours is waiting for that answer (it may have expired)")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"decision": req.Decision})
}

// approveWaitingEngine answers yes to the permission cards the agent is waiting on for this person, which is what switching
// autopilot on while it waits means. It reports how many.
func (b *approvalBook) approveWaitingEngine(who string) int {
	b.mu.Lock()
	var ids []string
	for id, p := range b.pending {
		if p.who == who && p.kind == "permission" && (engineTools[p.tool] || p.tool == shellCardTool) {
			ids = append(ids, id)
		}
	}
	b.mu.Unlock()
	n := 0
	for _, id := range ids {
		if b.resolveKind(id, who, "permission", decisionOnce) {
			n++
		}
	}
	return n
}

// answerWaitingQuestions answers the person's questions waiting in one conversation with text, for autopilot switched on
// while the assistant waits. It returns how many it answered.
func (b *approvalBook) answerWaitingQuestions(who, conv, text string) int {
	b.mu.Lock()
	var ids []string
	for id, p := range b.pending {
		if p.who == who && p.kind == "question" && conv != "" && p.conv == conv {
			ids = append(ids, id)
		}
	}
	b.mu.Unlock()
	n := 0
	for _, id := range ids {
		if b.resolveKind(id, who, "question", text) {
			n++
		}
	}
	return n
}

// stillWaiting says whether a request is still waiting for an answer.
func (b *approvalBook) stillWaiting(id string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	_, ok := b.pending[id]
	return ok
}
