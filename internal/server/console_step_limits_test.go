package server

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/forgelinehq/forgeline/internal/executor"
)

const limitsPipeline = `version: v1alpha1
name: limits
steps:
  - id: plain
    image: alpine:3.24
    run: echo
  - id: big
    image: alpine:3.24
    run: echo
    resources:
      memory: 8g
`

// The server's defaults reach the container, a trusted run may raise them (and that is audited), and an administrator
// changes or removes them.
func TestStepLimitsSettingReachesTheContainer(t *testing.T) {
	var mu sync.Mutex
	seen := map[string]executor.Limits{}
	h := newHarness(t, &executor.Fake{Handler: func(_ context.Context, s executor.StepRun, _ io.Writer) (executor.Result, error) {
		mu.Lock()
		seen[s.ID] = s.Limits
		mu.Unlock()
		return executor.Result{}, nil
	}})
	runOnce := func() string {
		_, run := h.submit(limitsPipeline, nil)
		h.waitStatus(run.ID, "succeeded")
		return run.ID
	}
	put := func(body string) int {
		r, _ := h.do("PUT", "/v1/settings/step-capabilities", testToken, strings.NewReader(body), "application/json")
		return r.StatusCode
	}

	first := runOnce()
	if seen["plain"] != executor.DefaultLimits {
		t.Errorf("default: plain step has %+v", seen["plain"])
	}
	if seen["big"].MemoryMB != 8192 || seen["big"].PIDs != executor.DefaultLimits.PIDs {
		t.Errorf("default: big step has %+v", seen["big"])
	}
	_, b := h.do("GET", "/v1/audit?limit=200&action=run.limits.raised", testToken, nil, "")
	var out struct{ Events []AuditEvent }
	jsonUnmarshal(b, &out)
	if len(out.Events) != 1 || out.Events[0].Target != "run/"+first+"/big" || !strings.Contains(out.Events[0].Detail, "memory 8192m") {
		t.Errorf("raised limits audit = %+v", out.Events)
	}

	for _, bad := range []string{`{}`, `{"memory_mb":1}`, `{"pids":-1}`, `{"cpus":5000}`} {
		if c := put(bad); c != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", bad, c)
		}
	}
	if c := put(`{"memory_mb":1024,"pids":0,"cpus":2}`); c != http.StatusOK {
		t.Fatalf("saving limits: %d", c)
	}
	runOnce()
	if want := (executor.Limits{MemoryMB: 1024, CPUs: 2}); seen["plain"] != want {
		t.Errorf("after the change: %+v, want %+v", seen["plain"], want)
	}
	// Changing only the capability mode leaves the limits alone.
	if c := put(`{"mode":"strict"}`); c != http.StatusOK {
		t.Fatalf("saving the mode: %d", c)
	}
	runOnce()
	if seen["plain"].MemoryMB != 1024 || seen["plain"].PIDs != 0 {
		t.Errorf("limits lost when the mode changed: %+v", seen["plain"])
	}
}

// A pull request is code nobody has reviewed: it may not lift its own limits.
func TestPullRequestCannotRaiseItsLimits(t *testing.T) {
	gh := newFakeGitHub(t)
	gh.addCommit(ghRepo, sha2nd, map[string]string{"forgeline.yaml": limitsPipeline})
	var mu sync.Mutex
	seen := map[string]executor.Limits{}
	h := ghHarness(t, gh, &executor.Fake{Handler: func(_ context.Context, s executor.StepRun, _ io.Writer) (executor.Result, error) {
		mu.Lock()
		seen[s.ID] = s.Limits
		mu.Unlock()
		return executor.Result{}, nil
	}})
	if resp, _ := h.webhook("pull_request", "pr1", prEvent("synchronize", ghRepo, "main", ghRepo, sha2nd, 42)); resp.StatusCode != http.StatusAccepted {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	gh.waitStates(h, sha2nd, "pending", "success")
	mu.Lock()
	defer mu.Unlock()
	if seen["big"] != executor.DefaultLimits {
		t.Errorf("an untrusted run got %+v", seen["big"])
	}
}
