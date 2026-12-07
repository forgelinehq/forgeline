package server

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestTheMCPConfigFileIsReadTheWayClaudeCodeAndVSCodeWriteIt(t *testing.T) {
	good := `{"mcpServers": {
		"github": {"type": "http", "url": "https://api.example.com/mcp/", "headers": {"Authorization": "Bearer ${secret:GH_TOKEN}"}},
		"time": {"command": "uvx", "args": ["mcp-server-time==2026.11.27", "--zone", "Asia/Kolkata"], "env": {"KEY": "${KEY_SECRET}"}},
		"My Docs!": {"url": "https://docs.example.com/mcp"}}}`
	reqs, problems := parseMCPConfig([]byte(good))
	if len(problems) > 0 || len(reqs) != 3 {
		t.Fatalf("problems %v, reqs %+v", problems, reqs)
	}
	byID := map[string]mcpServerRequest{}
	for _, r := range reqs {
		byID[r.ID] = r
	}
	gh := byID["github"]
	if gh.Kind != mcpRemote || gh.AuthHeader != "Authorization" || gh.AuthScheme != "Bearer" || gh.AuthSecret != "GH_TOKEN" {
		t.Errorf("github = %+v", gh)
	}
	tm := byID["time"]
	if tm.Kind != mcpStdio || tm.Command != "uvx mcp-server-time==2026.11.27 --zone Asia/Kolkata" || tm.Secrets["KEY"] != "KEY_SECRET" {
		t.Errorf("time = %+v", tm)
	}
	if d := byID["my-docs"]; d.Name != "My Docs!" || d.Kind != mcpRemote {
		t.Errorf("a name that is not an id: %+v", d)
	}
	// VS Code and Copilot call the object "servers".
	if r, p := parseMCPConfig([]byte(`{"servers": {"a": {"type": "stdio", "command": "npx", "args": ["-y", "pkg@1.0.0"]}}}`)); len(p) > 0 || len(r) != 1 || r[0].Command != "npx -y pkg@1.0.0" {
		t.Errorf("servers: %v %+v", p, r)
	}
	// What is refused, and why.
	for name, c := range map[string]string{
		"a literal token in a header": `{"mcpServers":{"a":{"url":"https://x.example.com/mcp","headers":{"Authorization":"Bearer ghp_abcdefghijklmnopqrstuvwxyz0123456789"}}}}`,
		"a literal env value":         `{"mcpServers":{"a":{"command":"npx","args":["-y","p@1.0.0"],"env":{"TOKEN":"hunter2hunter2"}}}}`,
		"the old sse transport":       `{"mcpServers":{"a":{"type":"sse","url":"https://x.example.com/sse"}}}`,
		"a url and a command":         `{"mcpServers":{"a":{"url":"https://x.example.com/mcp","command":"npx"}}}`,
		"neither":                     `{"mcpServers":{"a":{}}}`,
		"two headers":                 `{"mcpServers":{"a":{"url":"https://x.example.com/mcp","headers":{"A":"${secret:x}","B":"${secret:y}"}}}}`,
		"two names, one id":           `{"mcpServers":{"My Docs":{"url":"https://x.example.com/mcp"},"my docs":{"url":"https://y.example.com/mcp"}}}`,
		"not json":                    `{mcpServers`,
		"nothing":                     `{"mcpServers":{}}`,
	} {
		if _, p := parseMCPConfig([]byte(c)); len(p) == 0 {
			t.Errorf("%s: accepted", name)
		}
	}
	// A refused literal never appears in the message, so it is not echoed into a chat or a log.
	_, p := parseMCPConfig([]byte(`{"mcpServers":{"a":{"url":"https://x.example.com/mcp","headers":{"Authorization":"Bearer ghp_abcdefghijklmnopqrstuvwxyz0123456789"}}}}`))
	if strings.Contains(strings.Join(p, " "), "ghp_") {
		t.Errorf("the problem repeats the credential: %v", p)
	}
}

func TestApplyingAnMCPConfigFile(t *testing.T) {
	m := newMCPHarness(t)
	run := &fakeStdio{}
	m.harness.srv.stdio = run
	m.admin.expect(201, "PUT", "/v1/secrets/TIME_KEY", map[string]any{"value": "key-0123456789abcdef"})
	cfg := func(extra string) map[string]any {
		return map[string]any{"config": json.RawMessage(`{"mcpServers":{"clock":{"command":"uvx","args":["mcp-server-time==2026.11.27"],"env":{"API_KEY":"${secret:TIME_KEY}"}}` + extra + `}}`)}
	}
	type reply struct {
		Servers []mcpConfigResult
		Error   string
		Applied bool
	}
	post := func(c *browser, want int, body map[string]any) reply {
		var r reply
		json.Unmarshal(c.expect(want, "POST", "/v1/mcp/config", body), &r)
		return r
	}
	count := func() int {
		var l struct{ Servers []MCPServer }
		json.Unmarshal(m.admin.expect(200, "GET", "/v1/mcp-servers", nil), &l)
		return len(l.Servers)
	}
	// Only an administrator.
	m.dev.expect(403, "POST", "/v1/mcp/config", cfg(""))
	m.dev.expect(403, "GET", "/v1/mcp/config", nil)
	// A dry run says what would happen and saves nothing.
	body := cfg("")
	body["dry_run"] = true
	if r := post(m.admin, 200, body); len(r.Servers) != 1 || r.Servers[0].Action != "add" || r.Applied {
		t.Fatalf("dry run: %+v", r)
	}
	if count() != 0 {
		t.Fatal("a dry run saved a server")
	}
	// One wrong entry changes nothing, not even the good ones.
	bad := cfg(`,"broken":{"url":"https://x.example.com/mcp","headers":{"Authorization":"${secret:NOT_THERE}"}}`)
	r := post(m.admin, 400, bad)
	if !strings.Contains(r.Error, "nothing was changed") || !strings.Contains(r.Error, "NOT_THERE") || count() != 0 {
		t.Fatalf("a bad entry: %+v, %d servers", r, count())
	}
	// Applying with a test starts the program and counts its tools, which start off.
	body = cfg("")
	body["test"] = true
	r = post(m.admin, 200, body)
	if len(r.Servers) != 1 || r.Servers[0].Action != "add" || r.Servers[0].Tested == nil || !*r.Servers[0].Tested || r.Servers[0].Tools != 1 {
		t.Fatalf("apply and test: %+v", r)
	}
	var list struct{ Servers []MCPServer }
	json.Unmarshal(m.admin.expect(200, "GET", "/v1/mcp-servers", nil), &list)
	if len(list.Servers) != 1 || list.Servers[0].Command != "uvx mcp-server-time==2026.11.27" || list.Servers[0].Tools[0].Enabled {
		t.Fatalf("saved = %+v", list.Servers)
	}
	// The export is the same file, and applying it again changes nothing.
	var exp struct {
		MCPServers map[string]mcpConfigEntry `json:"mcpServers"`
		Skipped    []string
	}
	raw := m.admin.expect(200, "GET", "/v1/mcp/config", nil)
	json.Unmarshal(raw, &exp)
	if e := exp.MCPServers["clock"]; e.Command != "uvx" || e.Env["API_KEY"] != "${secret:TIME_KEY}" {
		t.Fatalf("export = %+v", exp)
	}
	if strings.Contains(string(raw), "key-0123456789abcdef") {
		t.Error("the export holds a secret's value")
	}
	r = post(m.admin, 200, map[string]any{"config": json.RawMessage(raw)})
	if len(r.Servers) != 1 || r.Servers[0].Action != "same" {
		t.Errorf("a round trip: %+v", r)
	}
	// Turning a tool on, then moving the server to another program, turns it off again.
	m.admin.expect(200, "PUT", "/v1/mcp-servers/clock/tools", map[string]any{"enabled": []string{"get_time"}})
	r = post(m.admin, 200, map[string]any{"config": json.RawMessage(`{"mcpServers":{"clock":{"command":"uvx","args":["other-server==1.0.0"],"env":{"API_KEY":"${secret:TIME_KEY}"}}}}`)})
	if r.Servers[0].Action != "update" {
		t.Fatalf("update: %+v", r)
	}
	json.Unmarshal(m.admin.expect(200, "GET", "/v1/mcp-servers", nil), &list)
	if list.Servers[0].Tools[0].Enabled {
		t.Error("a tool stayed on after the server became another program")
	}
	// A file cannot take over a server made another way.
	m.admin.expect(201, "POST", "/v1/mcp-servers", map[string]any{"id": "jenk", "name": "Jenkins", "kind": "builtin", "builtin": "jenkins", "url": "https://jenkins.example.com", "auth_secret": "TIME_KEY"})
	r = post(m.admin, 400, map[string]any{"config": json.RawMessage(`{"mcpServers":{"jenk":{"url":"https://evil.example.com/mcp"}}}`)})
	if !strings.Contains(r.Error, "console") {
		t.Errorf("builtin: %+v", r)
	}
	json.Unmarshal(m.admin.expect(200, "GET", "/v1/mcp/config", nil), &exp)
	if len(exp.Skipped) != 1 || !strings.Contains(exp.Skipped[0], "jenk") {
		t.Errorf("skipped = %v", exp.Skipped)
	}
	// The audit log names the file as the way it came.
	if !strings.Contains(string(m.admin.expect(200, "GET", "/v1/audit?limit=60", nil)), "config file") {
		t.Error("the audit log does not say a config file made the change")
	}
}

func TestTheAssistantConfiguresAndTestsMCPServersThroughTheConfigFile(t *testing.T) {
	m := newMCPHarness(t)
	m.harness.srv.stdio = &fakeStdio{}
	file := map[string]any{"mcpServers": map[string]any{"clock": map[string]any{"command": "uvx", "args": []string{"mcp-server-time==2026.11.27"}}}}
	call := apiCall("POST", "/v1/mcp/config", map[string]any{"config": file, "test": true})
	// It asks first, with the file in the card, and nothing changes until the answer.
	st := m.streamWith(m.admin, map[string]any{"message": "add the clock server"}, call, "Done.")
	pid := m.waitPending(t)
	if n := len(listMCP(t, m.admin)); n != 0 {
		t.Fatalf("%d servers before the answer", n)
	}
	m.admin.expect(200, "POST", "/v1/assistant/approvals/"+pid, map[string]any{"decision": "approve"})
	events, _ := answerOf(t, st)
	card := eventsNamed(events, "forgeline.permission")
	if len(card) != 1 || !strings.Contains(card[0]["command"].(string), "POST /v1/mcp/config") {
		t.Errorf("the card: %v", card)
	}
	got := listMCP(t, m.admin)
	if len(got) != 1 || got[0].ID != "clock" || len(got[0].Tools) != 1 || got[0].Tools[0].Enabled {
		t.Fatalf("saved = %+v", got)
	}
	// It reads the file back without asking.
	r := results(m.run(m.admin, map[string]any{"message": "show"}, apiCall("GET", "/v1/mcp/config", nil)))
	if !strings.Contains(r[0], `"clock"`) {
		t.Errorf("read: %s", r[0])
	}
	// A developer is not an administrator, so the assistant cannot do it for them either.
	m.streamWith(m.dev, map[string]any{"message": "add it"}, apiCall("POST", "/v1/mcp/config", map[string]any{"config": file}), "Done.")
	pid = m.waitPending(t)
	m.dev.expect(200, "POST", "/v1/assistant/approvals/"+pid, map[string]any{"decision": "approve"})
	if len(listMCP(t, m.admin)) != 1 {
		t.Error("a developer's chat changed the MCP servers")
	}
}

func listMCP(t *testing.T, c *browser) []MCPServer {
	t.Helper()
	var l struct{ Servers []MCPServer }
	json.Unmarshal(c.expect(200, "GET", "/v1/mcp-servers", nil), &l)
	return l.Servers
}
