package server

import (
	"context"
	"os"
	"strings"
	"testing"
)

// Checked against a real Jenkins only when FORGELINE_TEST_JENKINS names one (a job "build it" whose last build failed and
// logged "FAILED: boom"), for example: docker run -d -p 127.0.0.1:18080:8080 -e JAVA_OPTS=-Djenkins.install.runSetupWizard=false
// jenkins/jenkins:2.346.3-lts-jdk11, then FORGELINE_TEST_JENKINS=http://127.0.0.1:18080 go test ./internal/server -run TestRealJenkins.
func TestRealJenkins(t *testing.T) {
	base := os.Getenv("FORGELINE_TEST_JENKINS")
	if base == "" {
		t.Skip("FORGELINE_TEST_JENKINS is not set")
	}
	j, err := newJenkinsSession(MCPServer{URL: base, AllowPrivate: true}, "user:token")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for tool, want := range map[string]struct {
		args map[string]any
		has  string
	}{
		"status":    {nil, "Jenkins version"},
		"list_jobs": {nil, "build it"},
		"get_job":   {map[string]any{"job": "build it"}, "lastBuild"},
		"get_build": {map[string]any{"job": "build it", "build": "lastFailedBuild"}, "FAILURE"},
		"build_log": {map[string]any{"job": "build it", "build": "lastBuild", "lines": float64(4)}, "FAILED: boom"},
		"queue":     {nil, "items"},
	} {
		out, err := j.Call(ctx, tool, want.args)
		if err != nil || !strings.Contains(out, want.has) {
			t.Errorf("%s: %v\n%s", tool, err, out)
		}
		t.Logf("%s:\n%s", tool, out)
	}
}
