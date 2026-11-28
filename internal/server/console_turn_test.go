package server

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// A finished stream is never written to again: a tool still working when the run ended must not touch the response.
func TestAClosedStreamIsNotWritten(t *testing.T) {
	w := httptest.NewRecorder()
	out := &sseStream{w: w, rc: nil}
	out.close()
	out.send("CUSTOM", map[string]any{"name": "late"})
	out.keepAlive()
	if w.Body.Len() != 0 || w.Flushed {
		t.Errorf("written after the end: %q", w.Body.String())
	}
}

// Time spent waiting for the person is not taken from the budget; overlapping waits count once, up to a limit; and when
// the budget is gone the turn is over, so nothing can still be answered.
func TestTheWorkBudgetLeavesOutWaiting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		turn := newTurn(t.Context())
		defer turn.end()
		ctx, cancel := withWorkBudget(context.WithValue(t.Context(), turnKey{}, turn), time.Minute)
		defer cancel()
		time.Sleep(30 * time.Second)
		first := turn.waiting()
		time.Sleep(5 * time.Minute)
		second := turn.waiting() // asked while the first is still open
		time.Sleep(5 * time.Minute)
		first()
		time.Sleep(10 * time.Minute)
		second()
		if w := turn.waited(); w != 20*time.Minute {
			t.Errorf("waited %s", w)
		}
		time.Sleep(29 * time.Second)
		synctest.Wait()
		if ctx.Err() != nil || turn.ctx.Err() != nil {
			t.Fatal("ended while there was still time for work")
		}
		time.Sleep(3 * time.Second)
		synctest.Wait()
		if context.Cause(ctx) != errWorkBudget || turn.ctx.Err() == nil {
			t.Errorf("not over: %v, the turn %v", context.Cause(ctx), turn.ctx.Err())
		}
	})
	synctest.Test(t, func(t *testing.T) {
		turn := newTurn(t.Context())
		defer turn.end()
		ctx, cancel := withWorkBudget(context.WithValue(t.Context(), turnKey{}, turn), time.Minute)
		defer cancel()
		turn.waiting() // never over
		time.Sleep(maxPersonWait + 59*time.Second)
		synctest.Wait()
		if ctx.Err() != nil {
			t.Fatal("ended inside the limit")
		}
		time.Sleep(3 * time.Second)
		synctest.Wait()
		if ctx.Err() == nil {
			t.Error("a turn that only waits never ends")
		}
	})
	// Without a turn, a background run has the plain budget.
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := withWorkBudget(t.Context(), time.Minute)
		defer cancel()
		time.Sleep(61 * time.Second)
		synctest.Wait()
		if ctx.Err() == nil {
			t.Error("no budget without a turn")
		}
	})
}

func shortLimits(t *testing.T, wall, wait time.Duration) {
	t.Helper()
	w, p := engineWall, maxPersonWait
	engineWall, maxPersonWait = wall, wait
	t.Cleanup(func() { engineWall, maxPersonWait = w, p })
}

// A card answered after longer than the whole time budget still runs what was approved.
func TestAnswersMayTakeLongerThanTheWork(t *testing.T) {
	m, bin := planHarness(t)
	shortLimits(t, 2*time.Second, time.Hour)
	planSteps(t, m, bin, use("Bash", map[string]any{"command": "make deploy"}))
	st := m.streamWith(m.dev, nil, "unused")
	id := m.waitPending(t)
	time.Sleep(2500 * time.Millisecond)
	m.dev.expect(200, "POST", "/v1/assistant/approvals/"+id, map[string]any{"decision": "approve"})
	events, _ := answerOf(t, st)
	b, _ := os.ReadFile(filepath.Join(m.srv.cfg.DataDir, "out.json"))
	if string(b) != `["allow"]` || len(eventsNamed(events, "forgeline.permission_decided")) != 1 {
		t.Errorf("the program got %s; %s", b, st.body)
	}
}

// So does a question answered late.
func TestAQuestionMayTakeLongerThanTheWork(t *testing.T) {
	m, bin := planHarness(t)
	shortLimits(t, 2*time.Second, time.Hour)
	planSteps(t, m, bin, [2]any{askUserTool, map[string]any{"question": "Which cluster?", "options": []string{"web", "api"}}})
	st := m.streamWith(m.dev, nil, "unused")
	id := m.waitPending(t)
	time.Sleep(2500 * time.Millisecond)
	m.dev.expect(200, "POST", "/v1/assistant/questions/"+id, map[string]any{"answer": "web"})
	answerOf(t, st)
	if b, _ := os.ReadFile(filepath.Join(m.srv.cfg.DataDir, "out.json")); !strings.Contains(string(b), "The person answered: web") {
		t.Errorf("the program got %s; %s", b, st.body)
	}
}

// When the run ends with a card open, the card is closed on the screen and can no longer be answered.
func TestARunThatEndsClosesItsCard(t *testing.T) {
	m, bin := planHarness(t)
	shortLimits(t, 1500*time.Millisecond, 100*time.Millisecond)
	planSteps(t, m, bin, use("Bash", map[string]any{"command": "make deploy"}))
	st := m.streamWith(m.dev, nil, "unused")
	id := m.waitPending(t)
	answerOf(t, st)
	if !strings.Contains(string(st.body), "took too long") {
		t.Fatalf("the run did not end on its budget: %s", string(st.body))
	}
	m.dev.expect(404, "POST", "/v1/assistant/approvals/"+id, map[string]any{"decision": "approve"})
	m.waitFor("the waiting tool to let go", func() bool {
		m.srv.approvals.mu.Lock()
		defer m.srv.approvals.mu.Unlock()
		return len(m.srv.approvals.pending) == 0
	})
}
