package server

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
)

// The assistant's harness: what keeps a task going until it is finished, around the loop that runs one call at a time
// (lookupLoop). A reply that was cut off is not mistaken for an answer or a call, several calls that only look run in one
// step, a call that keeps failing is stopped, and an answer given while the model's own plan has open steps is questioned
// once.

const (
	// apiMaxTokens is the most one reply may be on the Anthropic API. Thinking counts towards it on current models, and a
	// runbook or a pipeline written in one call is long, so a small figure cuts work off halfway.
	apiMaxTokens = 16000
	maxBatch     = 8 // calls run from one reply
	maxCutOffs   = 2 // times a cut-off call is asked again before the person is told
)

var errCallCutOff = errors.New("the model's reply was cut off at its length limit before the call was complete, so nothing ran")

const (
	cutOffReply = "(my reply was cut off)"
	cutOffNudge = "Your reply was cut off at the length limit before the call was complete, so nothing ran. Send it again and keep it shorter: split large content into several calls, or write the file in parts."
)

// finishReply turns what a model sent into the reply the loop reads. stop is why it ended, in Anthropic's or OpenAI's
// words; calls are its tool calls, already written as blocks. A call that was cut off is never run: its arguments are
// incomplete. An answer that was cut off says so.
func finishReply(stop, text string, calls []string) (string, error) {
	cut := stop == "max_tokens" || stop == "length" || stop == "model_context_window_exceeded"
	if len(calls) > 0 {
		if cut {
			return "", errCallCutOff
		}
		return strings.Join(calls, "\n"), nil
	}
	if strings.TrimSpace(text) == "" {
		switch {
		case cut:
			return "", errors.New("the model used up its length limit before it answered; ask for less at once")
		case stop == "refusal" || stop == "content_filter":
			return "", errors.New("the model declined to answer this")
		}
		return "", errors.New("the model sent an empty reply")
	}
	if cut {
		text += "\n\n(This answer was cut off at the model's length limit. Say \"continue\" for the rest.)"
	}
	return text, nil
}

// inputPrice is the input tokens of a call weighted by what each kind costs, in plain input tokens: a read from the
// prompt cache is a fraction of the price and a write a quarter more (Anthropic's price list, December 2026).
func inputPrice(model string, u modelUsage) float64 {
	read := 0.1
	switch {
	case strings.Contains(model, "fable-5-1"), strings.Contains(model, "fable-5-2"):
		read = 0.025
	case strings.Contains(model, "sonnet-5-5"), strings.Contains(model, "sonnet-5-6"), strings.Contains(model, "opus-5-5"), strings.Contains(model, "opus-5-6"):
		read = 0.05
	}
	plain := u.Input - u.CacheRead - u.CacheWrite
	return float64(plain) + 1.25*float64(u.CacheWrite) + read*float64(u.CacheRead)
}

// batchCalls splits a reply's calls into those that run now and the names of those that do not. The first always runs.
// Further calls run with it while every one only looks: a change waits for the model to have seen what came before it, and
// a question to the person is asked on its own.
func batchCalls(first lookupCall) (run []lookupCall, notRun []string) {
	run = []lookupCall{first}
	alone := func(c lookupCall) bool { return !onlyLooks(c) }
	open := !alone(first)
	for _, c := range first.More {
		if open && len(run) < maxBatch && !alone(c) {
			run = append(run, c)
			continue
		}
		open = false // order matters: nothing after a held call runs either
		notRun = append(notRun, c.Tool)
	}
	return run, notRun
}

// lookTools are the tools that only look and are not named list_, get_ or search_.
var lookTools = map[string]bool{"run_failure": true, "blueprint_format": true, "blueprints_built": true, "aws_accounts": true, "aws_resources": true,
	"k8s_clusters": true, "k8s_resources": true, "gcp_resources": true, "azure_resources": true, "morning_check": true, "github_repos": true,
	"github_files": true, "guard_findings": true, "inspector_findings": true, "aws_summary": true, "service_map": true,
	"environment_templates": true, "doctor": true, "aws_search_documentation": true, "aws_read_documentation": true,
	"aws_retrieve_skill": true, "aws_list_regions": true, "aws_get_regional_availability": true}

// onlyLooks says a call is known to change nothing, so it may run in the same step as another. It is a list of what is
// known: a tool nobody thought about goes on its own.
func onlyLooks(c lookupCall) bool {
	switch {
	case c.Tool == updatePlanTool:
		return true // the list the person watches; nothing else changes
	case c.Tool == forgelineAPITool, c.Tool == memoryTool:
		return !changesInPlanMode(c) // only reading ones
	case c.Tool == "call_aws":
		return !isCLIChange(c)
	}
	return lookTools[c.Tool] || strings.HasPrefix(c.Tool, "list_") || strings.HasPrefix(c.Tool, "get_") || strings.HasPrefix(c.Tool, "search_")
}

// loopProgress is what the harness remembers about one question.
type loopProgress struct {
	open     []string // steps of the model's plan that are not done
	prepared bool     // a card waits for the person, so stopping is right
	asked    bool     // the plan has been questioned once
	failed   map[string]int
}

func callKey(c lookupCall) string { return c.Tool + " " + string(c.Args) }

// stuck refuses a call that already failed three times with the same arguments.
func (p *loopProgress) stuck(c lookupCall) error {
	if p.failed[callKey(c)] >= 3 {
		return errors.New("not run: this exact call already failed three times. Change the arguments or try another way, or say what you could not do")
	}
	return nil
}

// note records what a call did, and says whether this exact call has now failed exactly twice.
func (p *loopProgress) note(c lookupCall, err error) bool {
	k := callKey(c)
	if err != nil {
		if p.failed == nil {
			p.failed = map[string]int{}
		}
		p.failed[k]++
		return p.failed[k] == 2
	}
	delete(p.failed, k)
	switch c.Tool {
	case "prepare_action":
		p.prepared = true
	case updatePlanTool:
		var a struct {
			Items []planItem `json:"items"`
		}
		if json.Unmarshal(c.Args, &a) == nil {
			p.open = p.open[:0]
			for _, it := range a.Items {
				if it.Status != "done" {
					p.open = append(p.open, strings.TrimSpace(it.Text))
				}
			}
		}
	}
	return false
}

// unfinished is what to say to a model that answers while its own plan has open steps, or "" when the answer stands. It is
// said once. An answer that asks the person something, or waits on a card or in Plan mode, is meant to stop there.
func (p *loopProgress) unfinished(ctx context.Context, reply string) string {
	if p.asked || p.prepared || len(p.open) == 0 || scopeFrom(ctx) != nil || modeFrom(ctx) == modePlan || strings.HasSuffix(strings.TrimSpace(reply), "?") {
		return ""
	}
	p.asked = true
	return "Your plan still has open steps: " + truncate(strings.Join(p.open, "; "), 600) + ". The person has not seen your last reply. If you can do the next step now, send its call. If they are done, cannot be done or wait for the person, send your complete answer and say which and why."
}
