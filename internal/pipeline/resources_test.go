package pipeline

import (
	"strings"
	"testing"
)

func TestValidateResources(t *testing.T) {
	tests := []struct {
		name string
		res  Resources
		want string // the field the error names; empty for valid
	}{
		{"all set", Resources{Memory: "512m", CPUs: 2, PIDs: 100}, ""},
		{"gigabytes", Resources{Memory: "8g"}, ""},
		{"no unit", Resources{Memory: "512"}, "steps[0].resources.memory"},
		{"under Docker's minimum", Resources{Memory: "1m"}, "steps[0].resources.memory"},
		{"negative cpus", Resources{CPUs: -1}, "steps[0].resources.cpus"},
		{"too few pids", Resources{PIDs: 3}, "steps[0].resources.pids"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := &Pipeline{Version: VersionV1Alpha1, Name: "r", Steps: []Step{{ID: "a", Image: "alpine:3", Run: "true", Resources: &tc.res}}}
			err := p.Validate()
			switch {
			case tc.want == "" && err != nil:
				t.Fatal(err)
			case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
				t.Fatalf("err = %v, want it to name %s", err, tc.want)
			}
		})
	}
	if mb, err := ParseMemory("8g"); err != nil || mb != 8192 {
		t.Errorf("8g = %d, %v", mb, err)
	}
}
