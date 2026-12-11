package server

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// Autopilot switched on while the assistant waits on a question answers it, and while autopilot is on nobody is asked:
// the assistant chooses. A question in another of the person's chats keeps waiting. A chat you come back to can read
// whether autopilot is still on there.
func TestAutopilotAnswersTheAssistantsQuestionsAndAChatRemembersIt(t *testing.T) {
	m := newMCPHarness(t)
	const other = "fedcba9876543210fedcba9876543210"
	state := func(conv string) bool {
		var out struct {
			Allowed bool `json:"allowed"`
			On      bool `json:"on"`
		}
		json.Unmarshal(m.dev.expect(200, "GET", "/v1/assistant/autopilot?conversation="+conv, nil), &out)
		return out.On
	}
	question := lookupReply(askUserTool, map[string]any{"question": "Delete it or pause it?", "options": []string{"Delete", "Pause"}})

	// A question in another chat is waiting; it must not be answered by autopilot in this one.
	elsewhere := m.streamWith(m.dev, map[string]any{"conversationId": other}, question)
	waitingThere := m.waitPending(t)

	if state(apConv) {
		t.Fatal("autopilot reads as on before anyone switched it on")
	}
	m.llm.mu.Lock()
	m.llm.replies, m.llm.reqs = []string{question, "Chose pause."}, nil
	m.llm.mu.Unlock()
	body := map[string]any{"message": "switch them off", "conversationId": apConv}
	st := &streamed{done: make(chan struct{})}
	go func() {
		defer close(st.done)
		resp, b := m.dev.do("POST", "/v1/assistant/runs", body)
		st.code, st.body = resp.StatusCode, b
	}()
	here := ""
	for i := 0; here == "" && i < 500; i++ {
		time.Sleep(10 * time.Millisecond)
		m.srv.approvals.mu.Lock()
		for id, p := range m.srv.approvals.pending {
			if p.conv == apConv {
				here = id
			}
		}
		m.srv.approvals.mu.Unlock()
	}
	if here == "" {
		m.srv.approvals.mu.Lock()
		for id, p := range m.srv.approvals.pending {
			t.Logf("pending %s conv=%q kind=%s", id, p.conv, p.kind)
		}
		m.srv.approvals.mu.Unlock()
		select {
		case <-st.done:
			t.Logf("run ended: %d %s", st.code, st.body)
		default:
		}
		t.Fatal("the question in this chat never waited")
	}

	// Switched on mid-question: this chat's question is answered for the person, the other chat's is not.
	m.dev.expect(200, "POST", "/v1/assistant/autopilot/start", map[string]any{"conversation": apConv})
	_, res := answerOf(t, st)
	if res == nil || !strings.Contains(res["content"].(string), "the person was not asked") {
		t.Fatalf("the waiting question was not answered by autopilot: %v", res)
	}
	if !m.srv.approvals.stillWaiting(waitingThere) {
		t.Error("autopilot in one chat answered a question in another")
	}
	if !state(apConv) || state(other) {
		t.Error("a chat does not read back whether autopilot is on there")
	}

	// While it is on, a question is not put to the person at all.
	events, res := answerOf(t, m.streamWith(m.dev, map[string]any{"autopilot": map[string]any{}}, question, "Chose delete."))
	if len(eventsNamed(events, "forgeline.question")) != 0 {
		t.Error("the person was asked although autopilot is on")
	}
	if res == nil || !strings.Contains(res["content"].(string), "the person was not asked") {
		t.Errorf("the model was not told to choose: %v", res)
	}

	m.dev.expect(200, "POST", "/v1/assistant/autopilot/stop", map[string]any{"conversation": apConv})
	if state(apConv) {
		t.Error("autopilot reads as on after it was stopped")
	}
	m.llm.mu.Lock()
	m.llm.replies, m.llm.reqs = []string{"Waited."}, nil
	m.llm.mu.Unlock()
	m.dev.expect(200, "POST", "/v1/assistant/questions/"+waitingThere, map[string]any{"answer": "Pause"})
	answerOf(t, elsewhere)
}
