package server

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestMyActivityShowsOnlyTheAskersOwnEvents(t *testing.T) {
	m := newMCPHarness(t)
	ctx := m.t.Context()
	s := m.harness.srv
	s.audit(ctx, Principal{Name: "dev"}, "203.0.113.9", "ai.agent.create", "agent/mine", "made it", true)
	s.audit(ctx, Principal{Name: "grace"}, "203.0.113.10", "secret.create", "secret/theirs", "their secret", true)
	s.audit(ctx, Principal{Name: "dev"}, "203.0.113.9", "access.denied", "aws/prod", "no", false)

	var got struct {
		Events []activityEvent
		Next   string
	}
	raw := m.dev.expect(200, "GET", "/v1/activity", nil)
	json.Unmarshal(raw, &got)
	if len(got.Events) == 0 {
		t.Fatalf("no events: %s", raw)
	}
	var sawMine, sawDenied bool
	for _, e := range got.Events {
		if strings.Contains(e.Target+e.Detail, "theirs") {
			t.Errorf("another person's event: %+v", e)
		}
		sawMine = sawMine || e.Action == "ai.agent.create"
		sawDenied = sawDenied || e.Action == "access.denied" && !e.Allowed
	}
	if !sawMine || !sawDenied {
		t.Errorf("own events missing (mine %v, denied %v): %s", sawMine, sawDenied, raw)
	}
	if strings.Contains(string(raw), "203.0.113") {
		t.Errorf("an address in the answer: %s", raw)
	}
	// A parameter cannot widen it to someone else.
	raw = m.dev.expect(200, "GET", "/v1/activity?actor=grace", nil)
	if strings.Contains(string(raw), "theirs") {
		t.Errorf("?actor= widened it: %s", raw)
	}
	m.v.expect(403, "GET", "/v1/activity", nil)
	m.dev.expect(400, "GET", "/v1/activity?limit=9999", nil)
	m.dev.expect(400, "GET", "/v1/activity?before=../x", nil)
}
