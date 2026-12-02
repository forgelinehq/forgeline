package server

import (
	"context"
	"strings"
	"testing"
)

// Note 059: every backend is told how to finish a job, from one text, so the assistant stops at "you do it" nowhere.
func TestEveryBackendIsToldHowToFinishAJob(t *testing.T) {
	wants := []string{"How you finish a job", "Never answer \"I can't, you do it\"", "make it, then use it", "make a runbook of kind check", "Check your work", "Report results, not intentions"}
	has := func(where, text string) {
		t.Helper()
		for _, w := range wants {
			if !strings.Contains(text, w) {
				t.Errorf("%s lacks %q", where, w)
			}
		}
	}
	// The API backends (and the claude and copilot programs) get it through workGuidance.
	m := newMCPHarness(t)
	m.ask(m.dev, "hello")
	has("the chat prompt", m.lastSystem())
	// The Claude Code engine and every ACP agent get it from one builder.
	s := &Server{}
	has("the engine prompt", s.engineBaseText(context.Background(), "the page"))
	has("an ACP agent's instructions", s.engineInstructions(context.Background(), "the page"))
	// An agent has its own instructions and is told none of it.
	ctx := context.WithValue(context.Background(), agentScopeKey{}, &agentScope{})
	if strings.Contains(s.engineBaseText(ctx, ""), "How you finish a job") || workGuidance(ctx) != "" {
		t.Error("an agent was given the assistant's working rules")
	}
}

// The two ways of building the engine text cannot drift: the ACP wrapper is the engine text and nothing else.
func TestACPInstructionsAreTheEngineText(t *testing.T) {
	s := &Server{}
	ctx := context.Background()
	if got, want := s.engineInstructions(ctx, "p"), "<forgeline_instructions>\n"+s.engineBaseText(ctx, "p")+"\n</forgeline_instructions>"; got != want {
		t.Errorf("instructions differ from the engine text")
	}
}
