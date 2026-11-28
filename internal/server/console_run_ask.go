package server

import (
	"context"

	"github.com/forgelinehq/forgeline/internal/authn"
)

// What a waiting workflow run asks, as its card shows it: the question or the stage to release, and whether this person
// may answer. The card sends the answer to the same routes the run's page uses, which decide again; the assistant can call
// neither.

// RunViewAsk is one thing a run waits for a person to do. Node and Visit name a graph's question; Stage names a staged
// run's approval.
type RunViewAsk struct {
	Run      string   `json:"run"`
	Node     string   `json:"node,omitempty"`
	Visit    int      `json:"visit,omitempty"`
	Stage    *int     `json:"stage,omitempty"`
	Question string   `json:"question"`
	Choices  []string `json:"choices,omitempty"`
	// May says this person may answer; Who says who may, when they may not.
	May bool   `json:"may"`
	Who string `json:"who,omitempty"`
}

func (s *Server) workflowRunAsk(ctx context.Context, p Principal, run WFRun) *RunViewAsk {
	if run.Status != wfWaiting {
		return nil
	}
	if !run.Graph {
		for i, st := range run.Stages {
			if st.Status != wfWaiting {
				continue
			}
			ask := &RunViewAsk{Run: run.ID, Stage: &i, Question: "Release the stage " + st.Name + "?", May: p.Role.AtLeast(authn.Admin)}
			if !ask.May {
				ask.Who = "an administrator releases this stage"
			}
			return ask
		}
		return nil
	}
	g := s.graphOfRun(ctx, run)
	if g == nil {
		return nil
	}
	n, ok := g.node(run.Waiting)
	if !ok {
		return nil
	}
	why := whyNotAnswer(n, p)
	// Answering needs at least a developer, as the route does, even for someone the question names.
	if why == "" && !p.Role.AtLeast(authn.Developer) {
		why = "answering needs the developer role"
	}
	return &RunViewAsk{Run: run.ID, Node: n.ID, Visit: askedVisit(run, n.ID), Question: n.Question, Choices: n.Choices, May: why == "", Who: why}
}
