package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Each case states what the harness protects.
func TestACutOffReplyIsNeitherACallNorAnAnswer(t *testing.T) {
	// A tool call that was cut off has half its arguments, so it must not run.
	if _, err := finishReply("max_tokens", "", []string{"x"}); !errors.Is(err, errCallCutOff) {
		t.Errorf("a cut-off call: %v", err)
	}
	if _, err := finishReply("length", "", []string{"x"}); !errors.Is(err, errCallCutOff) {
		t.Errorf("OpenAI's word for cut off: %v", err)
	}
	if r, err := finishReply("max_tokens", "Half an ans", nil); err != nil || !strings.Contains(r, "cut off") {
		t.Errorf("a cut-off answer must say so: %q %v", r, err)
	}
	if r, err := finishReply("end_turn", "All of it.", nil); err != nil || r != "All of it." {
		t.Errorf("a whole answer: %q %v", r, err)
	}
	for stop, want := range map[string]string{"max_tokens": "length limit", "refusal": "declined", "end_turn": "empty"} {
		if _, err := finishReply(stop, "  ", nil); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s with no text: %v", stop, err)
		}
	}

	m := newMCPHarness(t)
	cut := `RAW:{"stop_reason":"max_tokens","content":[{"type":"tool_use","id":"t","name":"list_pipelines","input":{}}],"usage":{"input_tokens":1,"output_tokens":1}}`
	m.run(m.dev, map[string]any{"message": "go"}, cut, "Done.")
	if m.llm.count() != 2 || !strings.Contains(m.llm.lastUser(1), "nothing ran") || strings.Contains(m.llm.lastUser(1), "Result of lookup") {
		t.Errorf("the cut-off call was run or not asked again: %d calls, %s", m.llm.count(), m.llm.lastUser(1))
	}
}

func TestRealToolCallsRunTogetherWhenTheyOnlyLook(t *testing.T) {
	m := newMCPHarness(t)
	both := `RAW:{"stop_reason":"tool_use","content":[{"type":"tool_use","id":"a","name":"list_pipelines","input":{}},{"type":"tool_use","id":"b","name":"list_runs","input":{"limit":3}}],"usage":{"input_tokens":1,"output_tokens":1}}`
	m.run(m.dev, map[string]any{"message": "go"}, both, "Done.")
	if last := m.llm.lastUser(1); m.llm.count() != 2 || !strings.Contains(last, "Result of lookup list_pipelines") || !strings.Contains(last, "Result of lookup list_runs") {
		t.Errorf("both calls should have run in one step: %d calls, %s", m.llm.count(), last)
	}
}

func TestWhatRunsFromOneReply(t *testing.T) {
	look := func(tool string) lookupCall { return lookupCall{Tool: tool, Args: json.RawMessage(`{}`)} }
	for name, c := range map[string]struct {
		calls       []string
		run, notRun string
	}{
		"looks together":            {[]string{"list_runs", "get_run"}, "list_runs get_run", ""},
		"a change goes alone":       {[]string{runRunbookTool, "list_runs"}, runRunbookTool, "list_runs"},
		"an unknown tool too":       {[]string{"made_up", "list_runs"}, "made_up", "list_runs"},
		"nothing passes a change":   {[]string{"list_runs", "prepare_action", "get_run"}, "list_runs", "prepare_action get_run"},
		"a question goes alone":     {[]string{"list_runs", askUserTool}, "list_runs", askUserTool},
		"the plan goes with others": {[]string{updatePlanTool, "list_runs"}, updatePlanTool + " list_runs", ""},
	} {
		first := look(c.calls[0])
		for _, x := range c.calls[1:] {
			first.More = append(first.More, look(x))
		}
		run, notRun := batchCalls(first)
		var names []string
		for _, r := range run {
			names = append(names, r.Tool)
		}
		if strings.Join(names, " ") != c.run || strings.Join(notRun, " ") != c.notRun {
			t.Errorf("%s: ran %v, not %v", name, names, notRun)
		}
	}
	many := look("list_runs")
	for range 2 * maxBatch {
		many.More = append(many.More, look("list_runs"))
	}
	if run, notRun := batchCalls(many); len(run) != maxBatch || len(notRun) != maxBatch+1 {
		t.Errorf("a batch is not bounded: %d run, %d not", len(run), len(notRun))
	}
}

func TestAnAnswerWithTheOwnPlanOpenIsQuestionedOnce(t *testing.T) {
	m := newMCPHarness(t)
	plan := lookupReply(updatePlanTool, map[string]any{"items": []map[string]string{{"text": "read the runs", "status": "done"}, {"text": "fix the pipeline", "status": "todo"}}})
	evs := m.run(m.dev, map[string]any{"message": "fix it"}, plan, "All done.", "I did not fix the pipeline: you are not allowed to.")
	var said string
	for _, f := range evs {
		if f["type"] == "TEXT_MESSAGE_CONTENT" {
			said += f["delta"].(string)
		}
	}
	if m.llm.count() != 3 || !strings.Contains(m.llm.lastUser(2), "fix the pipeline") || strings.Contains(said, "All done.") || !strings.Contains(said, "did not fix") {
		t.Errorf("an unfinished plan was accepted: %d calls, said %q", m.llm.count(), said)
	}
	// It is asked once: a model that insists is believed. A question to the person is not questioned at all.
	m.run(m.dev, map[string]any{"message": "fix it"}, plan, "All done.", "Really all done.")
	if m.llm.count() != 3 {
		t.Errorf("asked again and again: %d calls", m.llm.count())
	}
	m.run(m.dev, map[string]any{"message": "fix it"}, plan, "Which pipeline do you mean?")
	if m.llm.count() != 2 {
		t.Errorf("a question was questioned: %d calls", m.llm.count())
	}
}

func TestTheSameFailingCallIsStopped(t *testing.T) {
	m := newMCPHarness(t)
	bad := lookupReply("get_run", map[string]string{"id": "nope"})
	m.run(m.dev, map[string]any{"message": "go"}, bad, bad, bad, bad, "I give up.")
	if !strings.Contains(m.llm.lastUser(2), "failed twice") {
		t.Errorf("no warning after the second failure: %s", m.llm.lastUser(2))
	}
	if !strings.Contains(m.llm.lastUser(4), "not run") {
		t.Errorf("the fourth identical call ran: %s", m.llm.lastUser(4))
	}
}

func TestABusyProviderIsTriedAgainAndTheRequestAsksForCaching(t *testing.T) {
	old := providerRetryWait
	providerRetryWait = []time.Duration{time.Millisecond, time.Millisecond}
	defer func() { providerRetryWait = old }()
	m := newMCPHarness(t)
	m.run(m.dev, map[string]any{"message": "go"}, "STATUS:529", "Here.")
	if m.llm.count() != 2 {
		t.Errorf("an overloaded API was not tried again: %d calls", m.llm.count())
	}
	m.llm.mu.Lock()
	req := m.llm.reqs[0]
	m.llm.mu.Unlock()
	if cc, _ := req["cache_control"].(map[string]any); cc["type"] != "ephemeral" {
		t.Errorf("no caching asked for: %v", req["cache_control"])
	}
	if req["max_tokens"].(float64) != apiMaxTokens {
		t.Errorf("max_tokens: %v", req["max_tokens"])
	}

}

// A gateway that speaks the API but refuses the caching field is asked again without it; any other refusal is not.
func TestAServerWithoutCachingIsAskedWithoutIt(t *testing.T) {
	refusal := `{"error":{"message":"cache_control: Extra inputs are not permitted"}}`
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m map[string]any
		json.NewDecoder(r.Body).Decode(&m)
		bodies = append(bodies, m)
		if _, asked := m["cache_control"]; asked {
			w.WriteHeader(400)
			io.WriteString(w, refusal)
			return
		}
		io.WriteString(w, `{"content":[{"type":"text","text":"fine"}],"usage":{}}`)
	}))
	defer srv.Close()
	ask := func() (string, error) {
		reply, _, _, err := anthropicMessages(context.Background(), srv.Client(), srv.URL, "k", "m", "s", []chatTurn{{Role: "user", Content: "hi"}}, 10)
		return reply, err
	}
	if reply, err := ask(); err != nil || reply != "fine" || len(bodies) != 2 {
		t.Errorf("not asked again without caching: %q %v after %d", reply, err, len(bodies))
	}
	bodies, refusal = nil, `{"error":{"message":"messages: at least one message is required"}}`
	if _, err := ask(); err == nil || len(bodies) != 1 {
		t.Errorf("an unrelated refusal was retried: %v after %d", err, len(bodies))
	}
}

func TestCachedInputIsPricedAsTheProviderCharges(t *testing.T) {
	u := modelUsage{Input: 1000, CacheRead: 800, CacheWrite: 100}
	for model, want := range map[string]float64{
		"claude-sonnet-5-6": 100 + 125 + 40, // reads at a twentieth
		"claude-haiku-5-5":  100 + 125 + 80, // at a tenth
		"claude-fable-5-2":  100 + 125 + 20, // at a fortieth
	} {
		if got := inputPrice(model, u); got != want {
			t.Errorf("%s: %v, want %v", model, got, want)
		}
	}
}
