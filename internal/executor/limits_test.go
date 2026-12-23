package executor

import (
	"bytes"
	"context"
	"slices"
	"strings"
	"testing"
)

func TestLimitsBecomeDockerArguments(t *testing.T) {
	args, err := dockerArgs("n", StepRun{ID: "a", Image: "alpine:3", Script: "true", Limits: Limits{MemoryMB: 512, CPUs: 2, PIDs: 100}}, "")
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(args, " ")
	for _, want := range []string{"--memory 512m --memory-swap 512m", "--cpus 2", "--pids-limit 100"} {
		if !strings.Contains(joined, want) {
			t.Errorf("args lack %q: %s", want, joined)
		}
	}
	args, _ = dockerArgs("n", StepRun{ID: "a", Image: "alpine:3", Script: "true"}, "")
	for _, not := range []string{"--memory", "--cpus", "--pids-limit"} {
		if slices.Contains(args, not) {
			t.Errorf("no limit asked, but %s is set", not)
		}
	}
}

// Runs real containers: a memory hog and a process storm are stopped.
func TestDockerLimitsAreEnforced(t *testing.T) {
	dockerOrSkip(t)
	run := func(script string, l Limits) (int, string) {
		var logs bytes.Buffer
		res, err := Docker{}.Run(context.Background(), StepRun{ID: "a", Image: "alpine:3.24", Script: script, Limits: l}, &logs)
		if err != nil {
			t.Fatal(err)
		}
		return res.ExitCode, logs.String()
	}
	// tail holds its whole input in memory while it looks for the last line.
	if code, logs := run("head -c 200m /dev/zero | tail", Limits{MemoryMB: 32}); code != 137 || !strings.Contains(logs, "memory limit of 32m") {
		t.Errorf("memory hog: exit %d, logs %q", code, logs)
	}
	if _, logs := run("for i in $(seq 1 60); do sleep 2 & done; wait", Limits{PIDs: 16}); !strings.Contains(logs, "can't fork") {
		t.Errorf("process storm was not stopped: %q", logs)
	}
}
