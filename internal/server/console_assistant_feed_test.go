package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A finished run takes no more events, and a viewer who joins late is given everything from the start.
func TestAFeedReplaysFromTheStartAndIgnoresEventsAfterTheEnd(t *testing.T) {
	var book feedBook
	f, ok := book.start("ada", "c1", "what is running?", func() {})
	if !ok {
		t.Fatal("could not start")
	}
	f.send("RUN_STARTED", map[string]any{"threadId": "c1"})
	f.send("TEXT_MESSAGE_CONTENT", map[string]any{"delta": "hello"})
	if _, again := book.start("ada", "c1", "again", func() {}); again {
		t.Error("a second run started while the first is working")
	}
	if _, other := book.start("ada", "c2", "other conversation", func() {}); !other {
		t.Error("another conversation was refused")
	}
	f.finish()
	f.send("CUSTOM", map[string]any{"name": "late"})
	w := httptest.NewRecorder()
	f.follow(t.Context(), w)
	body := w.Body.String()
	if !strings.Contains(body, "RUN_STARTED") || !strings.Contains(body, "hello") || strings.Contains(body, "late") {
		t.Errorf("replay: %q", body)
	}
	if _, again := book.start("ada", "c1", "after", func() {}); !again {
		t.Error("a conversation whose run ended could not start another")
	}
	if got := book.activeFor("bob"); len(got) != 0 {
		t.Errorf("someone else's runs: %v", got)
	}
}

// postRun starts a run the way the console does and returns what it reads, until its context ends.
func (m *mcpHarness) postRun(ctx context.Context, c *browser, body map[string]any) (<-chan string, *http.Response) {
	m.t.Helper()
	j, _ := json.Marshal(body)
	req, _ := http.NewRequestWithContext(ctx, "POST", c.h.http.URL+"/v1/assistant/runs", bytes.NewReader(j))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(csrfHeader, "1")
	resp, err := c.c.Do(req)
	if err != nil {
		m.t.Fatal(err)
	}
	return readBody(resp), resp
}

func readBody(resp *http.Response) <-chan string {
	out := make(chan string, 1)
	go func() {
		defer resp.Body.Close()
		var b strings.Builder
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 1<<20), 8<<20)
		for sc.Scan() {
			b.WriteString(sc.Text() + "\n")
		}
		out <- b.String()
	}()
	return out
}

func (c *browser) stream(ctx context.Context, path string) (<-chan string, int) {
	c.t.Helper()
	req, _ := http.NewRequestWithContext(ctx, "GET", c.h.http.URL+path, nil)
	req.Header.Set(csrfHeader, "1")
	resp, err := c.c.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	if resp.StatusCode != 200 {
		resp.Body.Close()
		done := make(chan string, 1)
		done <- ""
		return done, resp.StatusCode
	}
	return readBody(resp), 200
}

func feedWait(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for i := 0; i < 400; i++ {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// The page going away does not end the run: it is still working, can be joined from the start, finishes, and is saved.
func TestAReloadedPageJoinsTheRunInsteadOfLosingIt(t *testing.T) {
	m := newMCPHarness(t)
	conv := "0123456789abcdef0123456789abcde5"
	m.llm.mu.Lock()
	m.llm.replies, m.llm.reqs = []string{lookupReply(askUserTool, map[string]any{"question": "Which cluster?", "options": []string{"a", "b"}}), "All done."}, nil
	m.llm.mu.Unlock()

	ctx, leave := context.WithCancel(t.Context())
	first, _ := m.postRun(ctx, m.dev, map[string]any{"message": "look at the clusters", "conversationId": conv})
	id := m.waitPending(t) // the assistant is waiting for the person, mid-run
	leave()                // the page is reloaded
	<-first

	var active struct {
		Runs []struct{ Conversation, Question string }
	}
	json.Unmarshal(m.dev.expect(200, "GET", "/v1/assistant/runs/active", nil), &active)
	if len(active.Runs) != 1 || active.Runs[0].Conversation != conv || active.Runs[0].Question != "look at the clusters" {
		t.Fatalf("the run is not still working after the page left: %+v", active)
	}
	// Nobody else can see, join or stop it, and the same conversation cannot start a second run.
	for _, b := range []*browser{m.admin, m.admin2} {
		var other struct{ Runs []any }
		json.Unmarshal(b.expect(200, "GET", "/v1/assistant/runs/active", nil), &other)
		if len(other.Runs) != 0 {
			t.Errorf("another person sees the run: %v", other.Runs)
		}
	}
	m.admin.expect(404, "GET", "/v1/assistant/runs/"+conv+"/stream", nil)
	m.admin.expect(404, "POST", "/v1/assistant/runs/"+conv+"/stop", nil)
	m.dev.expect(409, "POST", "/v1/assistant/runs", map[string]any{"message": "again", "conversationId": conv})

	// The new page joins and is shown what already happened, then what comes next.
	joined, code := m.dev.stream(t.Context(), "/v1/assistant/runs/"+conv+"/stream")
	if code != 200 {
		t.Fatalf("join: %d", code)
	}
	m.dev.expect(200, "POST", "/v1/assistant/questions/"+id, map[string]any{"answer": "a"})
	var body string
	select {
	case body = <-joined:
	case <-time.After(10 * time.Second):
		t.Fatal("the joined stream never ended")
	}
	for _, want := range []string{"RUN_STARTED", "Which cluster?", "All done.", "RUN_FINISHED"} {
		if !strings.Contains(body, want) {
			t.Errorf("the joined stream lacks %q", want)
		}
	}
	feedWait(t, "the run to leave the active list", func() bool {
		var a struct{ Runs []any }
		json.Unmarshal(m.dev.expect(200, "GET", "/v1/assistant/runs/active", nil), &a)
		return len(a.Runs) == 0
	})
	// The answer was kept as part of the conversation although nobody was reading when it was made.
	var c Conversation
	json.Unmarshal(m.dev.expect(200, "GET", "/v1/assistant/conversations/"+conv, nil), &c)
	if len(c.Messages) != 2 || !strings.Contains(c.Messages[1].Text, "All done.") {
		t.Errorf("the conversation: %+v", c.Messages)
	}
	if aud := string(m.admin.expect(200, "GET", "/v1/audit?action=assistant.chat", nil)); !strings.Contains(aud, "true") {
		t.Errorf("the finished run is not in the audit log: %s", aud)
	}
}

// Stopping is the person's act: it ends the run, and only theirs.
func TestStoppingARunEndsItAndLeavingDoesNot(t *testing.T) {
	m := newMCPHarness(t)
	conv := "0123456789abcdef0123456789abcde6"
	m.llm.mu.Lock()
	m.llm.replies, m.llm.reqs = []string{lookupReply(askUserTool, map[string]any{"question": "Which cluster?"}), "never reached"}, nil
	m.llm.mu.Unlock()
	first, _ := m.postRun(t.Context(), m.dev, map[string]any{"message": "look", "conversationId": conv})
	m.waitPending(t)
	m.dev.expect(200, "POST", "/v1/assistant/runs/"+conv+"/stop", nil)
	var body string
	select {
	case body = <-first:
	case <-time.After(10 * time.Second):
		t.Fatal("the stream did not end after stop")
	}
	if strings.Contains(body, "never reached") {
		t.Error("the run went on after it was stopped")
	}
	feedWait(t, "the run to end", func() bool {
		var a struct{ Runs []any }
		json.Unmarshal(m.dev.expect(200, "GET", "/v1/assistant/runs/active", nil), &a)
		return len(a.Runs) == 0
	})
	m.dev.expect(404, "POST", "/v1/assistant/runs/"+conv+"/stop", nil) // nothing left to stop
	if aud := string(m.admin.expect(200, "GET", "/v1/audit?action=assistant.run.stop", nil)); !strings.Contains(aud, "stopped by the person") {
		t.Errorf("the stop is not audited: %s", aud)
	}
	_ = io.Discard
}
