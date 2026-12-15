package server

import (
	"bytes"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"context"
)

// fakeCopilotACP behaves like the real Copilot CLI 1.0.114 over ACP (checked 2026-12-15: it advertises HTTP MCP and loadSession): it
// takes Forgeline's tools as an HTTP MCP server, calls one, asks for permission to use one of its own, and answers. It writes what
// it was given to host.log in its working directory.
const fakeCopilotACP = `#!/usr/bin/env python3
import sys, json, os, urllib.request
if '--output-format' in sys.argv:  # the old text mode: one answer, no tools
    sys.stdin.read()
    print(json.dumps({'type': 'assistant.message', 'data': {'content': 'text mode answer', 'toolRequests': []}}))
    print(json.dumps({'type': 'result', 'exitCode': 0}))
    sys.exit(0)
if len(sys.argv) > 1 and sys.argv[1] == '--help':
    print('--acp --disable-builtin-mcps --no-custom-instructions --no-auto-update --disable-client-telemetry --deny-tool --disallow-temp-dir --prompt piped stdin')
    sys.exit(0)
log = open('host.log', 'a')
def note(s): log.write(s + '\n'); log.flush()
note('args ' + ' '.join(sys.argv[1:]))
note('env FORGELINE_TOKEN=' + str('FORGELINE_TOKEN' in os.environ) + ' GITHUB_TOKEN=' + str('GITHUB_TOKEN' in os.environ) + ' HOME=' + os.environ.get('HOME', ''))
if os.path.exists('die'): sys.exit(3)
def out(m): sys.stdout.write(json.dumps(m) + '\n'); sys.stdout.flush()
def rd():
    l = sys.stdin.readline()
    return json.loads(l) if l else None
mcp = None
def rpc(method, params=None, i=[0]):
    i[0] += 1
    req = urllib.request.Request(mcp[0]['url'], data=json.dumps({'jsonrpc': '2.0', 'id': i[0], 'method': method, 'params': params or {}}).encode(), headers={'Content-Type': 'application/json'})
    return json.load(urllib.request.urlopen(req))['result']
while True:
    m = rd()
    if m is None: break
    meth, i = m.get('method'), m.get('id')
    if meth == 'initialize':
        out({'jsonrpc': '2.0', 'id': i, 'result': {'protocolVersion': 1, 'agentCapabilities': {'loadSession': True, 'mcpCapabilities': {'http': True, 'sse': True}}, 'authMethods': [{'id': 'copilot-login'}]}})
    elif meth in ('session/new', 'session/load'):
        p = m['params']; mcp = p['mcpServers']
        note(meth + ' cwd=' + p['cwd'] + ' mcp=' + mcp[0].get('type', '?') + ' ' + mcp[0].get('url', ''))
        if os.path.exists('needs-login') and meth == 'session/new':
            out({'jsonrpc': '2.0', 'id': i, 'error': {'code': -32000, 'message': 'Authentication required'}}); continue
        out({'jsonrpc': '2.0', 'id': i, 'result': {'sessionId': 'cs-1'} if meth == 'session/new' else {}})
    elif meth == 'session/prompt':
        text = m['params']['prompt'][0]['text']
        note('prompt has-no-shell=' + str('no shell, file or web tools' in text))
        names = [t['name'] for t in rpc('tools/list')['tools']]
        res = rpc('tools/call', {'name': 'list_pipelines', 'arguments': {}})['content'][0]['text']
        out({'jsonrpc': '2.0', 'method': 'session/update', 'params': {'sessionId': 'cs-1', 'update': {'sessionUpdate': 'tool_call', 'toolCallId': 'c1', 'title': 'forgeline-list_pipelines', 'kind': 'other'}}})
        out({'jsonrpc': '2.0', 'id': 900, 'method': 'session/request_permission', 'params': {'sessionId': 'cs-1', 'toolCall': {'toolCallId': 'c2', 'title': 'ls -la', 'kind': 'execute', 'rawInput': {'command': 'ls -la'}}, 'options': [{'optionId': 'a', 'kind': 'allow_once'}, {'optionId': 'r', 'kind': 'reject_once'}]}})
        r = rd()
        outcome = r['result']['outcome'].get('optionId', r['result']['outcome']['outcome'])
        note('own tool outcome=' + outcome)
        out({'jsonrpc': '2.0', 'method': 'session/update', 'params': {'sessionId': 'cs-1', 'update': {'sessionUpdate': 'agent_message_chunk', 'content': {'type': 'text', 'text': 'Agent saw %d tools; own tool: %s; pipelines: %s' % (len(names), outcome, res[:40].replace('\n', ' '))}}}})
        out({'jsonrpc': '2.0', 'id': i, 'result': {'stopReason': 'end_turn'}})
`

// copilotAgentHarness puts a fake copilot on PATH, chooses the "copilot" backend, and makes the server's own address the one the
// agent is told (as in a real run, where the agent is on the same machine).
func copilotAgentHarness(t *testing.T) (*mcpHarness, string) {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "copilot"), []byte(fakeCopilotACP), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GITHUB_TOKEN", "ghp_must_not_reach_the_agent")
	t.Setenv("FORGELINE_TOKEN", "must-not-reach-the-agent")
	resetCopilotHelp()
	m := newMCPHarness(t)
	m.srv.engineBase = m.http.URL
	short, _ := os.MkdirTemp("/tmp", "flC")
	t.Cleanup(func() { os.RemoveAll(short) })
	m.srv.cfg.DataDir = short
	m.admin.expect(200, "PUT", "/v1/integrations/assistant", map[string]any{"backend": "copilot"})
	return m, short
}

func agentLog(short string) string {
	var b strings.Builder
	matches, _ := filepath.Glob(filepath.Join(short, "engine", "*", "work", "host.log"))
	for _, f := range matches {
		x, _ := os.ReadFile(f)
		b.Write(x)
	}
	return b.String()
}

func finish(t *testing.T, st *streamed) []map[string]any {
	t.Helper()
	select {
	case <-st.done:
	case <-time.After(20 * time.Second):
		t.Fatal("did not finish")
	}
	return frames(t, st.body)
}

// With no sandbox, the "copilot" backend runs the CLI as an agent on the server (note 066): Forgeline's tools arrive over HTTP MCP
// at the server's own address, its login is the server user's, none of Forgeline's secrets reach it, and without the server's own
// tools every request for one of the agent's own tools is refused.
func TestTheCopilotBackendRunsTheAgentOnTheServer(t *testing.T) {
	m, short := copilotAgentHarness(t)
	events := finish(t, m.streamWith(m.dev, map[string]any{"message": "what pipelines do I have?"}, "unused"))
	text, _ := textOf(events)
	if !strings.Contains(text, "Agent saw") || !strings.Contains(text, "own tool: r") {
		t.Fatalf("the agent's answer: %q\n%v", text, events)
	}
	log := agentLog(short)
	for _, want := range []string{"args --acp --disable-builtin-mcps --no-custom-instructions --no-auto-update --disable-client-telemetry --deny-tool=shell --deny-tool=write --deny-tool=read --deny-tool=url --deny-tool=memory --disallow-temp-dir",
		"session/new cwd=" + short, "mcp=http " + m.http.URL + "/mcp/engine/", "prompt has-no-shell=True", "own tool outcome=r",
		"FORGELINE_TOKEN=False GITHUB_TOKEN=False"} {
		if !strings.Contains(log, want) {
			t.Errorf("the agent log lacks %q:\n%s", want, log)
		}
	}
	// Its refused own tool is in the audit log.
	if !strings.Contains(string(m.admin.expect(200, "GET", "/v1/audit", nil)), "may use only Forgeline's tools") {
		t.Error("the refusal is not audited")
	}
}

// A person the administrator gave the server's own tools gets the usual card for each.
func TestACopilotAgentWithTheHostAsksForItsOwnTools(t *testing.T) {
	m, short := copilotAgentHarness(t)
	m.admin.expect(200, "PUT", "/v1/assistant/host-shell", map[string]any{"enabled": true, "ask": true, "developers": []string{}, "env": false})
	st := m.streamWith(m.admin, map[string]any{"message": "what pipelines do I have?"}, "unused")
	id := m.waitPending(t)
	time.Sleep(30 * time.Millisecond)
	m.admin.expect(200, "POST", "/v1/assistant/approvals/"+id, map[string]any{"decision": "approve"})
	events := finish(t, st)
	text, _ := textOf(events)
	if strings.Contains(agentLog(short), "--deny-tool") {
		t.Errorf("a person with the server's own tools was started with deny rules:\n%s", agentLog(short))
	}
	if !strings.Contains(text, "own tool: a") || strings.Contains(agentLog(short), "has-no-shell=True") {
		t.Errorf("with the host the own tool should have been approved and the agent not told it has none:\n%q\n%s", text, agentLog(short))
	}
}

// An agent that cannot start does not leave the person with an error: the text mode answers and says why.
func TestACopilotAgentThatCannotStartFallsBackToTextMode(t *testing.T) {
	m, short := copilotAgentHarness(t)
	// the agent exits at once
	if err := os.MkdirAll(filepath.Join(short, "engine"), 0o700); err != nil {
		t.Fatal(err)
	}
	m.srv.engineExec = func(ctx context.Context, name string, args ...string) *exec.Cmd {
		return exec.CommandContext(ctx, "sh", "-c", "exit 3")
	}
	events := finish(t, m.streamWith(m.dev, map[string]any{"message": "hello"}, "unused"))
	text, _ := textOf(events)
	if !strings.Contains(text, "agent mode could not start") || !strings.Contains(text, "text mode answer") {
		t.Errorf("no fallback: %q", text)
	}
}

// Kept in text mode by the setting, the backend never starts the agent.
func TestACopilotInTextModeNeverStartsTheAgent(t *testing.T) {
	m, short := copilotAgentHarness(t)
	m.admin.expect(200, "PUT", "/v1/integrations/assistant", map[string]any{"backend": "copilot", "copilot_text": true})
	events := finish(t, m.streamWith(m.dev, map[string]any{"message": "hello"}, "unused"))
	if text, _ := textOf(events); strings.Contains(text, "Agent saw") || !strings.Contains(text, "text mode answer") {
		t.Errorf("text mode was not used: %q", text)
	}
	if agentLog(short) != "" {
		t.Error("the agent was started")
	}
}

// Agents and workflows run in the background with nobody to answer a card, so they keep the text mode.
func TestCopilotAgentModeIsOnlyForAPersonsChat(t *testing.T) {
	m, _ := copilotAgentHarness(t)
	ctx := context.Background()
	if !m.srv.copilotAsAgent(ctx, Principal{Name: "dev"}) {
		t.Fatal("a chat with the copilot backend should run the agent")
	}
	scoped := context.WithValue(ctx, agentScopeKey{}, &agentScope{tools: map[string]bool{}})
	if m.srv.copilotAsAgent(scoped, Principal{Name: "dev"}) {
		t.Error("a background agent run used the agent mode")
	}
}

// With the sandbox on, the agent would run in the container where the server user's login is not: the text mode stays.
func TestACopilotBackendWithTheSandboxOnKeepsTheTextMode(t *testing.T) {
	m, _ := copilotAgentHarness(t)
	m.admin.expect(200, "PUT", "/v1/assistant/sandbox", map[string]any{"enabled": true})
	if m.srv.copilotAsAgent(context.Background(), Principal{Name: "dev"}) {
		t.Error("the agent was chosen although the sandbox is on")
	}
}

// If the address Forgeline's tools are given at does not answer, the agent would start with none: it is not started, and the
// text mode answers with the reason.
func TestACopilotAgentWithAnUnreachableToolAddressFallsBack(t *testing.T) {
	m, short := copilotAgentHarness(t)
	m.srv.engineBase = "http://127.0.0.1:1"
	events := finish(t, m.streamWith(m.dev, map[string]any{"message": "hello"}, "unused"))
	text, _ := textOf(events)
	if !strings.Contains(text, "does not answer on this machine") || !strings.Contains(text, "text mode answer") {
		t.Errorf("no fallback with the reason: %q", text)
	}
	if strings.Contains(agentLog(short), "session/new") {
		t.Error("the agent was started without a way to reach Forgeline's tools")
	}
}

// A person who presses Stop while the agent is starting is not given a second, text-mode try (and a second premium request).
func TestStoppingACopilotAgentThatIsStartingDoesNotRunTextMode(t *testing.T) {
	m, _ := copilotAgentHarness(t)
	var logs bytes.Buffer
	var logMu sync.Mutex
	m.srv.log = slog.New(slog.NewTextHandler(writerFunc(func(b []byte) (int, error) { logMu.Lock(); defer logMu.Unlock(); return logs.Write(b) }), nil))
	started := make(chan struct{}, 1)
	m.srv.engineExec = func(ctx context.Context, name string, args ...string) *exec.Cmd {
		select {
		case started <- struct{}{}:
		default:
		}
		return exec.CommandContext(ctx, "sh", "-c", "sleep 30") // never answers initialize
	}
	st := m.streamWith(m.dev, map[string]any{"message": "hello", "conversationId": "0123456789abcdef0123456789abcdef"}, "unused")
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("the agent was not started")
	}
	time.Sleep(200 * time.Millisecond)
	m.dev.expect(200, "POST", "/v1/assistant/runs/0123456789abcdef0123456789abcdef/stop", nil)
	events := finish(t, st)
	text, _ := textOf(events)
	if strings.Contains(text, "text mode answer") || strings.Contains(text, "agent mode could not start") {
		t.Errorf("a stopped run was answered in text mode: %q", text)
	}
	logMu.Lock()
	defer logMu.Unlock()
	if strings.Contains(logs.String(), "using text mode") {
		t.Errorf("a stopped run went on to the text mode (a second Copilot request):\n%s", logs.String())
	}
}

// Flags an older CLI does not list are not sent (it would refuse to start); the deny rules are only for an agent without the
// server's own tools.
func TestCopilotACPArgs(t *testing.T) {
	deny := []string{"--deny-tool=shell", "--deny-tool=write", "--deny-tool=read", "--deny-tool=url", "--deny-tool=memory"}
	has := func(args []string, want ...string) bool {
		for _, w := range want {
			found := false
			for _, a := range args {
				found = found || a == w
			}
			if !found {
				return false
			}
		}
		return true
	}
	full := "--acp --disable-builtin-mcps --no-custom-instructions --no-auto-update --disable-client-telemetry --deny-tool --disallow-temp-dir"
	if a := copilotACPArgs(full, true); !has(a, append(deny, "--acp", "--disallow-temp-dir", "--disable-builtin-mcps")...) {
		t.Errorf("a current CLI without the server's tools: %v", a)
	}
	if a := copilotACPArgs(full, false); has(a, "--deny-tool=shell") || !has(a, "--acp") {
		t.Errorf("with the server's own tools nothing is denied at launch: %v", a)
	}
	if a := copilotACPArgs("--acp --disable-builtin-mcps", true); has(a, "--deny-tool=shell") || has(a, "--disallow-temp-dir") || has(a, "--no-auto-update") {
		t.Errorf("flags the CLI does not list were sent: %v", a)
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(b []byte) (int, error) { return f(b) }

// The lists give their own totals, so a model does not count a long list by eye (it said 5 on, listed 4).
func TestListsCarryTheirOwnTotals(t *testing.T) {
	m := newMCPHarness(t)
	ctx := context.Background()
	for i, off := range []bool{false, false, true} {
		id := fmt.Sprintf("wf%d", i)
		if err := m.srv.docs.Put(ctx, kindWorkflow, id, Workflow{ID: id, Name: id, Current: 1, Disabled: off, Versions: []WFVersion{{}}}); err != nil {
			t.Fatal(err)
		}
		aid := fmt.Sprintf("ag%d", i)
		if err := m.srv.docs.Put(ctx, kindAIAgent, aid, AIAgent{ID: aid, Name: aid, Disabled: off}); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := m.srv.lookupListWorkflows(ctx, nil); err != nil || !strings.Contains(out, "3 workflows: 2 on, 1 off.") {
		t.Errorf("workflows: %v %q", err, out)
	}
	if out, err := m.srv.lookupListAgents(ctx, nil); err != nil || !strings.Contains(out, "2 agents on (1 more are turned off and not listed).") {
		t.Errorf("agents: %v %q", err, out)
	}
}
