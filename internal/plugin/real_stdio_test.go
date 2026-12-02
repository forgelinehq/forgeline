package plugin

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// TestRealStdioPackages runs a real npx package and a real uvx package in real containers (design note 060). Set
// FORGELINE_TEST_STDIO=1; it needs Docker and reaches the package registries through the egress proxy.
func TestRealStdioPackages(t *testing.T) {
	if os.Getenv("FORGELINE_TEST_STDIO") == "" {
		t.Skip("set FORGELINE_TEST_STDIO=1 to run npx and uvx servers in real containers")
	}
	r := &Runner{Docker: "docker", Limits: Limits{Timeout: 2 * time.Minute}}
	if os.Getenv("FORGELINE_TEST_PROXY_PORTS") != "" {
		r.ProxyPorts, _ = ParsePortRange(os.Getenv("FORGELINE_TEST_PROXY_PORTS"))
	}
	p := &Pool{R: r, StartTimeout: 4 * time.Minute}
	defer p.Close()
	ctx := context.Background()
	for _, s := range []StdioSpec{
		{ID: "t-npx", Runner: RunContainer, Args: []string{"npx", "-y", "@modelcontextprotocol/server-memory@2.2.2"}},
		{ID: "t-uvx", Runner: RunContainer, Args: []string{"uvx", "mcp-server-time==2026.11.27"}},
	} {
		defer p.Remove(ctx, s.ID)
		tools, err := p.Tools(ctx, s)
		if err != nil || len(tools) == 0 {
			t.Fatalf("%s: tools = %v, %v", s.ID, tools, err)
		}
		t.Logf("%s offers %d tools, first %q", s.ID, len(tools), tools[0].Name)
		if strings.HasPrefix(s.ID, "t-uvx") {
			out, err := p.Call(ctx, s, "get_current_time", map[string]any{"timezone": "UTC"})
			if err != nil || !strings.Contains(out, "UTC") {
				t.Fatalf("get_current_time = %q, %v", out, err)
			}
		}
	}
}
