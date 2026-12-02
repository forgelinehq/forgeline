package server

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/forgelinehq/forgeline/internal/mcp"
	"github.com/forgelinehq/forgeline/internal/plugin"
)

// fakeStdio stands in for the pool of running stdio servers.
type fakeStdio struct {
	mu      sync.Mutex
	specs   []plugin.StdioSpec
	stopped []string
	removed []string
}

func (f *fakeStdio) Tools(_ context.Context, s plugin.StdioSpec) ([]mcp.Tool, error) {
	f.mu.Lock()
	f.specs = append(f.specs, s)
	f.mu.Unlock()
	var t mcp.Tool
	json.Unmarshal([]byte(`{"name":"get_time","description":"The time","annotations":{"readOnlyHint":true},
		"inputSchema":{"type":"object","properties":{"zone":{"type":"string"}},"required":["zone"]}}`), &t)
	return []mcp.Tool{t}, nil
}
func (f *fakeStdio) Call(_ context.Context, s plugin.StdioSpec, tool string, args map[string]any) (string, error) {
	f.mu.Lock()
	f.specs = append(f.specs, s)
	f.mu.Unlock()
	return fmt.Sprintf("%s in %v", tool, args["zone"]), nil
}
func (f *fakeStdio) Stop(id string) { f.mu.Lock(); f.stopped = append(f.stopped, id); f.mu.Unlock() }
func (f *fakeStdio) Remove(_ context.Context, id string) {
	f.mu.Lock()
	f.removed = append(f.removed, id)
	f.mu.Unlock()
}
func (f *fakeStdio) Close() {}

func TestMCPServersStdioRunsACommand(t *testing.T) {
	m := newMCPHarness(t)
	run := &fakeStdio{}
	m.harness.srv.stdio = run
	m.admin.expect(201, "PUT", "/v1/secrets/TIME_KEY", map[string]any{"value": "key-0123456789abcdef"})
	body := map[string]any{"id": "clock", "name": "Clock", "kind": "stdio", "command": "uvx mcp-server-time==2026.11.27",
		"secrets": map[string]string{"API_KEY": "TIME_KEY"}}
	merge := func(over map[string]any) map[string]any {
		b := map[string]any{}
		for k, v := range body {
			b[k] = v
		}
		for k, v := range over {
			b[k] = v
		}
		return b
	}
	for name, over := range map[string]map[string]any{
		"no version":                   {"command": "uvx mcp-server-time"},
		"latest":                       {"command": "npx -y pkg@latest"},
		"a git package":                {"command": "npx -y github:evil/pkg"},
		"no command":                   {"command": ""},
		"an unclosed quote":            {"command": "npx -y 'pkg@1.0.0"},
		"a program in a container":     {"command": "python -m thing"},
		"an address":                   {"url": "https://mcp.example.com/mcp"},
		"an image":                     {"image": pluginImage},
		"a token":                      {"auth_secret": "TIME_KEY", "auth_header": "Authorization"},
		"secret not in the vault":      {"secrets": map[string]string{"API_KEY": "NOPE"}},
		"network and hosts":            {"network": true, "hosts": []string{"a.example.com"}},
		"the host runner switched off": {"runner": "host", "command": "python -m thing"},
	} {
		if msg := string(m.admin.expect(400, "POST", "/v1/mcp-servers", merge(over))); msg == "" {
			t.Errorf("%s: accepted", name)
		}
	}
	m.dev.expect(403, "POST", "/v1/mcp-servers", body) // a developer cannot add a server that runs code here
	m.admin.expect(201, "POST", "/v1/mcp-servers", body)
	var got MCPServer
	json.Unmarshal(m.admin.expect(200, "POST", "/v1/mcp-servers/clock/discover", nil), &got)
	if got.Runner != plugin.RunContainer || got.Protocol != "stdio" || len(got.Tools) != 1 || got.Tools[0].Enabled {
		t.Fatalf("discovered = %+v", got)
	}
	m.admin.expect(200, "PUT", "/v1/mcp-servers/clock/tools", map[string]any{"enabled": []string{"get_time"}})
	tool := "mcp_clock_get_time"
	m.admin.expect(201, "POST", "/v1/ai/agents", agentBody("Timekeeper", nil, []string{tool}, "T0"))
	m.llm.mu.Lock()
	m.llm.replies, m.llm.reqs = []string{lookupReply(tool, map[string]any{"zone": "UTC"}), "done"}, nil
	m.llm.mu.Unlock()
	m.dev.expect(200, "POST", "/v1/ai/agents/timekeeper/chat", map[string]any{"message": "what time"})
	if u := m.llm.lastUser(1); !strings.Contains(u, "get_time in UTC") || !strings.Contains(u, "untrusted data") {
		t.Fatalf("the agent was told: %s", u)
	}
	run.mu.Lock()
	last := run.specs[len(run.specs)-1]
	run.mu.Unlock()
	if last.ID != "clock" || last.Runner != plugin.RunContainer || strings.Join(last.Args, " ") != "uvx mcp-server-time==2026.11.27" ||
		last.Env["API_KEY"] != "key-0123456789abcdef" || last.Network || len(last.Hosts) != 0 || last.AllowScripts {
		t.Errorf("the pool was asked for %+v", last)
	}
	if strings.Contains(string(m.admin.expect(200, "GET", "/v1/mcp-servers", nil)), "key-0123456789abcdef") {
		t.Fatal("the secret's value is shown")
	}

	// A new version is another program: its tools are off until looked at again, and the old process is stopped.
	m.admin.expect(200, "PUT", "/v1/mcp-servers/clock", merge(map[string]any{"command": "uvx mcp-server-time==2026.12.1"}))
	list := struct{ Servers []MCPServer }{}
	json.Unmarshal(m.admin.expect(200, "GET", "/v1/mcp-servers", nil), &list)
	if len(list.Servers) != 1 || list.Servers[0].Tools[0].Enabled {
		t.Fatalf("a new version kept its tools on: %+v", list.Servers)
	}
	run.mu.Lock()
	stopped := append([]string(nil), run.stopped...)
	run.mu.Unlock()
	if len(stopped) == 0 || stopped[len(stopped)-1] != "clock" {
		t.Errorf("the old process was not stopped: %v", stopped)
	}

	m.admin.expect(204, "DELETE", "/v1/mcp-servers/clock", nil)
	run.mu.Lock()
	removed := append([]string(nil), run.removed...)
	run.mu.Unlock()
	if len(removed) != 1 || removed[0] != "clock" {
		t.Errorf("the cache was not removed with the server: %v", removed)
	}
}

func TestMCPServersStdioHostRunnerNeedsTheSwitch(t *testing.T) {
	t.Setenv("FORGELINE_MCP_HOST_RUNNER", "1")
	m := newMCPHarness(t)
	m.harness.srv.stdio = &fakeStdio{}
	host := map[string]any{"id": "files", "name": "Files", "kind": "stdio", "runner": "host", "command": "python -m files_server"}
	m.admin.expect(400, "POST", "/v1/mcp-servers", map[string]any{"id": "files", "name": "Files", "kind": "stdio", "runner": "host", "command": "npx -y a@1.0.0", "network": true})
	m.admin.expect(201, "POST", "/v1/mcp-servers", host)
	t.Setenv("FORGELINE_MCP_HOST_RUNNER", "")
	if b := m.admin.expect(502, "POST", "/v1/mcp-servers/files/discover", nil); !strings.Contains(string(b), "host runner is off") {
		t.Fatalf("a stored host server ran with the switch off: %s", b)
	}
}
