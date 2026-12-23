package scheduler

import (
	"testing"

	"github.com/forgelinehq/forgeline/internal/executor"
	"github.com/forgelinehq/forgeline/internal/pipeline"
)

func TestLimitsFor(t *testing.T) {
	def := executor.Limits{MemoryMB: 4096, PIDs: 4096}
	tests := []struct {
		name    string
		res     *pipeline.Resources
		maximum bool
		want    executor.Limits
		raised  bool
		held    int
	}{
		{"nothing asked", nil, false, def, false, 0},
		{"lower", &pipeline.Resources{Memory: "512m", PIDs: 100}, true, executor.Limits{MemoryMB: 512, PIDs: 100}, false, 0},
		{"raise, trusted", &pipeline.Resources{Memory: "8g", PIDs: 9000}, false, executor.Limits{MemoryMB: 8192, PIDs: 9000}, true, 0},
		{"raise, untrusted", &pipeline.Resources{Memory: "8g", PIDs: 9000}, true, def, false, 2},
		{"a limit with no default is not a raise", &pipeline.Resources{CPUs: 2}, true, executor.Limits{MemoryMB: 4096, CPUs: 2, PIDs: 4096}, false, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, raised, held := limitsFor(&pipeline.Step{Resources: tc.res}, def, tc.maximum)
			if got != tc.want || raised != tc.raised || len(held) != tc.held {
				t.Fatalf("got %+v raised=%v held=%v", got, raised, held)
			}
		})
	}
}
