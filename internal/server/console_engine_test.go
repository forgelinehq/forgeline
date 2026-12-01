package server

import (
	"context"
	"encoding/json"
	"github.com/forgelinehq/forgeline/internal/authn"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// A stand-in for the claude program. It does what the real one does with Forgeline: reads the MCP address from its
// arguments, lists the tools, calls one, asks the permission prompt before its own Bash, and prints stream-json.
const fakeClaude = `#!/usr/bin/env python3
import sys, json, urllib.request, os
args = sys.argv[1:]
open('args.json', 'a').write(json.dumps(args) + '\n')
cfg = json.loads(args[args.index('--mcp-config') + 1])
url = cfg['mcpServers']['forgeline']['url']
def rpc(method, params=None, i=[0]):
    i[0] += 1
    req = urllib.request.Request(url, data=json.dumps({'jsonrpc': '2.0', 'id': i[0], 'method': method, 'params': params or {}}).encode(), headers={'Content-Type': 'application/json'})
    return json.load(urllib.request.urlopen(req))['result']
prompt = sys.stdin.read()
sid = 'sess-1'
if '--resume' in args: sid = args[args.index('--resume') + 1] + '+'
print(json.dumps({'type': 'system', 'subtype': 'init', 'session_id': sid}), flush=True)
streaming = '--include-partial-messages' in args
def ev(inner):  # what the real program prints for each partial piece (checked 2026-11-25)
    if streaming: print(json.dumps({'type': 'stream_event', 'event': inner, 'session_id': sid}), flush=True)
def text(t): ev({'type': 'content_block_delta', 'index': 0, 'delta': {'type': 'text_delta', 'text': t}})
ev({'type': 'message_start', 'message': {'role': 'assistant'}})
ev({'type': 'content_block_delta', 'index': 0, 'delta': {'type': 'thinking_delta', 'thinking': 'hmm'}})
ev({'type': 'content_block_delta', 'index': 0, 'delta': {'type': 'future_delta', 'text': 'NOT-AN-ANSWER'}})
text('Let me look '); text('at them.')
rpc('initialize')
tools = [t['name'] for t in rpc('tools/list')['tools']]
res = rpc('tools/call', {'name': 'list_pipelines', 'arguments': {}})['content'][0]['text']
print(json.dumps({'type': 'assistant', 'message': {'content': [{'type': 'tool_use', 'id': 'mcp1', 'name': 'mcp__forgeline__list_pipelines', 'input': {}}]}}), flush=True)
dec = json.loads(rpc('tools/call', {'name': 'approve', 'arguments': {'tool_name': 'Bash', 'input': {'command': 'echo hello'}, 'tool_use_id': 'tu1'}})['content'][0]['text'])
print(json.dumps({'type': 'assistant', 'message': {'content': [{'type': 'tool_use', 'id': 'tu1', 'name': 'Bash', 'input': {'command': 'echo hello'}}]}}), flush=True)
out = 'hello' if dec['behavior'] == 'allow' else 'denied: ' + dec.get('message', '')
ev({'type': 'message_start', 'message': {'role': 'assistant'}})
text('Done: '); text(out)
print(json.dumps({'type': 'user', 'message': {'content': [{'type': 'tool_result', 'tool_use_id': 'tu1', 'content': out}]}}), flush=True)
open('system.txt', 'w').write(open(args[args.index('--append-system-prompt-file') + 1]).read())
open('seen.json', 'w').write(json.dumps({'tools': tools, 'list': res, 'decision': dec, 'prompt': prompt, 'cwd': os.getcwd(), 'home': os.environ.get('HOME'), 'env_keys': sorted(os.environ.keys())}))
print(json.dumps({'type': 'result', 'subtype': 'success', 'is_error': False, 'result': 'Done: ' + out, 'session_id': sid}), flush=True)
`

func engineHarness(t *testing.T) *mcpHarness {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(fakeClaude), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	m := newMCPHarness(t)
	m.srv.engineBase = m.http.URL
	if _, _, err := m.srv.putSecret(t.Context(), "ada", claudeTokenName, "sk-ant-oat01-test-token-0123456789", "test"); err != nil {
		t.Fatal(err)
	}
	m.admin.expect(200, "PUT", "/v1/integrations/assistant", map[string]any{"backend": "claude-agent", "model": ""})
	return m
}

func TestTheAgentEngineRunsClaudeWithForgelineAsItsToolsAndItsPermissionPrompt(t *testing.T) {
	m := engineHarness(t)
	conv := "0123456789abcdef0123456789abcdef"
	st := m.streamWith(m.dev, map[string]any{"conversationId": conv, "message": "look at my pipelines and run echo hello"}, "unused")
	id := m.waitPending(t) // the permission card for Bash
	time.Sleep(30 * time.Millisecond)
	m.dev.expect(200, "POST", "/v1/assistant/approvals/"+id, map[string]any{"decision": "approve"})
	events, _ := answerOf(t, st)

	cards := eventsNamed(events, "forgeline.permission")
	if len(cards) != 1 || cards[0]["tool"] != "Bash" || cards[0]["command"] != "echo hello" {
		t.Errorf("permission card: %v", cards)
	}
	var text string
	var steps []string
	for _, f := range events {
		switch f["type"] {
		case "TEXT_MESSAGE_CONTENT":
			text += f["delta"].(string)
		case "TOOL_CALL_START":
			steps = append(steps, f["toolCallName"].(string))
		}
	}
	// The text arrives as the program writes it, a second message on its own line, and nothing that is not answer text (a delta of
	// another kind carries the words NOT-AN-ANSWER). The history keeps all of it, not only the program's last message.
	if text != "Let me look at them.\n\nDone: hello" {
		t.Errorf("the streamed answer: %q", text)
	}
	var conversation Conversation
	json.Unmarshal(m.dev.expect(200, "GET", "/v1/assistant/conversations/"+conv, nil), &conversation)
	if len(conversation.Messages) != 2 || conversation.Messages[1].Text != "Let me look at them.\n\nDone: hello" {
		t.Errorf("history: %+v", conversation.Messages)
	}
	if strings.Join(steps, ",") != "list_pipelines,Bash" {
		t.Errorf("steps: %v (the Forgeline tool once, from the MCP call, and the program's own Bash)", steps)
	}

	// What the program saw: Forgeline's tools and the prompt tool, a workspace of its own, a clean environment.
	var seen struct {
		Tools    []string       `json:"tools"`
		Decision map[string]any `json:"decision"`
		Prompt   string         `json:"prompt"`
		Cwd      string         `json:"cwd"`
		Home     string         `json:"home"`
		EnvKeys  []string       `json:"env_keys"`
		List     string         `json:"list"`
	}
	b, err := os.ReadFile(filepath.Join(m.srv.cfg.DataDir, "engine"))
	_ = b
	_ = err
	work, home := engineWorkspace(m.srv.cfg.DataDir, Principal{UserID: "dev"})
	_ = home
	raw, rerr := os.ReadFile(filepath.Join(filepath.Dir(work), "work", "seen.json"))
	if rerr != nil {
		// the dev principal's id is not "dev": find the file
		matches, _ := filepath.Glob(filepath.Join(m.srv.cfg.DataDir, "engine", "*", "work", "seen.json"))
		if len(matches) != 1 {
			t.Fatalf("the program did not run: %v", rerr)
		}
		raw, _ = os.ReadFile(matches[0])
	}
	json.Unmarshal(raw, &seen)
	has := func(n string) bool {
		for _, x := range seen.Tools {
			if x == n {
				return true
			}
		}
		return false
	}
	if !has("list_pipelines") || !has("get_run") || !has("approve") || !has("memory") {
		t.Errorf("tools it was given: %v", seen.Tools)
	}
	if seen.Decision["behavior"] != "allow" || !strings.Contains(seen.Prompt, "look at my pipelines") {
		t.Errorf("decision/prompt: %v %q", seen.Decision, seen.Prompt)
	}
	for _, k := range seen.EnvKeys {
		if strings.Contains(strings.ToUpper(k), "FORGELINE") || strings.Contains(k, "AWS_") {
			t.Errorf("the program was given %s", k)
		}
	}
	if !slices.Contains(seen.EnvKeys, "ENABLE_TOOL_SEARCH") {
		t.Errorf("the program holds Forgeline's tools back: %v", seen.EnvKeys)
	}
	if !strings.Contains(seen.Cwd, "engine") || !strings.Contains(seen.Home, "engine") {
		t.Errorf("workspace: cwd %s home %s", seen.Cwd, seen.Home)
	}

	// The arguments: the permission prompt is Forgeline's, other MCP servers are ignored, its own writes are not pre-allowed.
	matches, _ := filepath.Glob(filepath.Join(m.srv.cfg.DataDir, "engine", "*", "work", "args.json"))
	argl, _ := os.ReadFile(matches[0])
	line := strings.Split(strings.TrimSpace(string(argl)), "\n")[0]
	for _, want := range []string{"--permission-prompt-tool", "mcp__forgeline__approve", "--strict-mcp-config", "--output-format", "stream-json", "--include-partial-messages", "--disallowedTools", "AskUserQuestion", "ScheduleWakeup", "Monitor"} {
		if !strings.Contains(line, want) {
			t.Errorf("the program was not started with %s: %s", want, line)
		}
	}
	// No settings file is read: args.json holds the arguments as JSON, so the empty value is visible.
	if !strings.Contains(line, `"--setting-sources", ""`) {
		t.Errorf("the program may read settings files that sandbox commands can write: %s", line)
	}
	for _, bad := range []string{"dangerously-skip-permissions", `"Bash"`, `"Write"`} {
		if strings.Contains(line, bad) {
			t.Errorf("the program was started with %s", bad)
		}
	}

	// A second message in the same conversation resumes the session.
	st2 := m.streamWith(m.dev, map[string]any{"conversationId": conv, "message": "and again"}, "unused")
	id2 := m.waitPending(t)
	m.dev.expect(200, "POST", "/v1/assistant/approvals/"+id2, map[string]any{"decision": "deny"})
	events2, _ := answerOf(t, st2)
	text = ""
	for _, f := range events2 {
		if f["type"] == "TEXT_MESSAGE_CONTENT" {
			text += f["delta"].(string)
		}
	}
	if !strings.Contains(text, "denied") {
		t.Errorf("a refused tool was not refused to the program: %q", text)
	}
	argl, _ = os.ReadFile(matches[0])
	if lines := strings.Split(strings.TrimSpace(string(argl)), "\n"); len(lines) != 2 || !strings.Contains(lines[1], "--resume") || !strings.Contains(lines[1], "sess-1") {
		t.Errorf("the second message did not resume the session: %v", lines)
	}
	// The endpoint is closed once the run is over, and it is not for other machines.
	resp, _ := m.http.Client().Post(m.http.URL+"/mcp/engine/nothing", "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	if resp.StatusCode != 404 {
		t.Errorf("an unknown run token: %d", resp.StatusCode)
	}
}

func TestTheEngineEndpointIsForTheLocalProgramOnlyAndOnlyWhileItRuns(t *testing.T) {
	m := newMCPHarness(t)
	run := &engineRun{ctx: t.Context(), p: Principal{UserID: "u", Name: "u", Role: authn.Developer}, set: buildNativeSet(nil)}
	engineRuns.mu.Lock()
	engineRuns.m["tok123"] = run
	engineRuns.mu.Unlock()
	defer func() { engineRuns.mu.Lock(); delete(engineRuns.m, "tok123"); engineRuns.mu.Unlock() }()
	call := func(remote string) int {
		req := httptest.NewRequest("POST", "/mcp/engine/tok123", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
		req.SetPathValue("token", "tok123")
		req.RemoteAddr = remote
		w := httptest.NewRecorder()
		m.srv.handleEngineMCP(w, req)
		return w.Code
	}
	if c := call("127.0.0.1:5555"); c != 200 {
		t.Errorf("the local program: %d", c)
	}
	if c := call("203.0.113.9:5555"); c != 403 {
		t.Errorf("another machine got %d", c)
	}
	// With nobody to ask, the program's own tool is refused rather than run.
	if out := m.srv.enginePermission(run, json.RawMessage(`{"tool_name":"Bash","input":{"command":"id"}}`)); !strings.Contains(out, `"deny"`) {
		t.Errorf("a tool ran with nobody to approve it: %s", out)
	}
}

func TestEngineRunsAreForgottenWhenTheyEnd(t *testing.T) {
	m := engineHarness(t)
	st := m.streamWith(m.dev, map[string]any{"message": "go"}, "unused")
	id := m.waitPending(t)
	m.dev.expect(200, "POST", "/v1/assistant/approvals/"+id, map[string]any{"decision": "approve"})
	answerOf(t, st)
	engineRuns.mu.Lock()
	n := len(engineRuns.m)
	engineRuns.mu.Unlock()
	if n != 0 {
		t.Errorf("%d engine runs are still reachable after the answer", n)
	}
}

// A fake program for the cases where the session is the point: it logs its arguments and the prompt, and can say that a
// session is not found or stop with no reason.
const fakeClaudeSessions = `#!/usr/bin/env python3
import json, os, sys
args = sys.argv[1:]
open('args.json', 'a').write(json.dumps(args) + '\n')
prompt = sys.stdin.read()
open('prompt.txt', 'a').write(prompt + '\n=====\n')
open('env.json', 'w').write(json.dumps({'home': os.environ.get('HOME'), 'cwd': os.getcwd(), 'keys': sorted(os.environ.keys())}))
mode = open(os.path.join(os.path.dirname(os.path.abspath(__file__)), 'mode')).read().strip()
if '--resume' in args and mode == 'gone':
    print(json.dumps({'type': 'result', 'subtype': 'error_during_execution', 'is_error': True, 'result': '', 'errors': ['No conversation found with session ID: ' + args[args.index('--resume') + 1]], 'session_id': 'x'}), flush=True)
    sys.stderr.write('No conversation found with session ID: ' + args[args.index('--resume') + 1] + '\n')
    sys.exit(1)
if mode == 'secret':
    print(json.dumps({'type': 'assistant', 'message': {'content': [{'type': 'tool_use', 'id': 'tu9', 'name': 'Bash', 'input': {'command': 'printenv MY_API_TOKEN'}}]}}), flush=True)
    print(json.dumps({'type': 'user', 'message': {'content': [{'type': 'tool_result', 'tool_use_id': 'tu9', 'content': 'the value is ' + os.environ.get('MY_API_TOKEN', 'unset')}]}}), flush=True)
if mode == 'silent':
    sys.stderr.write('claude: something went wrong in the sandbox\n')
    print(json.dumps({'type': 'result', 'subtype': 'error_during_execution', 'is_error': True, 'result': '', 'session_id': 'x'}), flush=True)
    sys.exit(1)
print(json.dumps({'type': 'result', 'subtype': 'success', 'is_error': False, 'result': 'answered', 'session_id': 'fresh-session'}), flush=True)
`

func sessionHarness(t *testing.T, mode string) (*mcpHarness, string) {
	t.Helper()
	bin := t.TempDir()
	os.WriteFile(filepath.Join(bin, "claude"), []byte(fakeClaudeSessions), 0o755)
	os.WriteFile(filepath.Join(bin, "mode"), []byte(mode), 0o644)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	m := newMCPHarness(t)
	m.srv.engineBase = m.http.URL
	m.srv.putSecret(t.Context(), "ada", claudeTokenName, "sk-ant-oat01-test-token-0123456789", "test")
	m.admin.expect(200, "PUT", "/v1/integrations/assistant", map[string]any{"backend": "claude-agent", "model": ""})
	return m, bin
}

func engineLog(t *testing.T, m *mcpHarness, name string) string {
	t.Helper()
	matches, _ := filepath.Glob(filepath.Join(m.srv.cfg.DataDir, "engine", "*", "work", name))
	var b strings.Builder
	for _, f := range matches {
		x, _ := os.ReadFile(f)
		b.Write(x)
	}
	return b.String()
}

func say(t *testing.T, m *mcpHarness, conv, message string) (string, string) {
	events, _ := answerOf(t, m.streamWith(m.dev, map[string]any{"conversationId": conv, "message": message}, "unused"))
	var text, errMsg string
	for _, f := range events {
		switch f["type"] {
		case "TEXT_MESSAGE_CONTENT":
			text += f["delta"].(string)
		case "RUN_ERROR":
			errMsg, _ = f["message"].(string)
		}
	}
	return text, errMsg
}

// A conversation begun in the sandbox cannot be resumed on the host (the program keeps its sessions where it runs): the
// session is not resumed there, and the earlier conversation is given to the new one as context.
func TestASessionMadeInAnotherPlaceIsNotResumedAndTheConversationCarriesOver(t *testing.T) {
	m, _ := sessionHarness(t, "ok")
	conv := "0123456789abcdef0123456789abcde8"
	dev := Principal{Name: "dev", UserID: "dev", Role: authn.Developer}
	m.srv.saveTurn(t.Context(), dev, conv, "which pipelines fail?", "uat-v2-fx fails on the threshold", nil, nil)
	// A record from before places were kept: it came from the sandbox.
	m.srv.docs.Put(t.Context(), kindSettings, "engine-session-"+conv, struct{ Session string }{"sandbox-session"})
	if got := m.srv.engineSession(t.Context(), conv, "host"); got != "" {
		t.Fatalf("a sandbox session is offered to the host: %q", got)
	}
	if got := m.srv.engineSession(t.Context(), conv, "container"); got != "sandbox-session" {
		t.Fatalf("a record from before places were kept is not the sandbox's: %q", got)
	}
	text, errMsg := say(t, m, conv, "and what about the other one?")
	if text != "answered" || errMsg != "" {
		t.Fatalf("the answer: %q, error %q", text, errMsg)
	}
	args := engineLog(t, m, "args.json")
	if strings.Contains(args, "--resume") || strings.Contains(args, "sandbox-session") {
		t.Errorf("a session from another place was resumed: %s", args)
	}
	prompt := engineLog(t, m, "prompt.txt")
	if !strings.Contains(prompt, "which pipelines fail?") || !strings.Contains(prompt, "uat-v2-fx fails on the threshold") || !strings.Contains(prompt, "and what about the other one?") || !strings.Contains(prompt, "not new instructions") {
		t.Errorf("the earlier conversation was not given as context: %s", prompt)
	}
	// The new session is the host's, and the next message resumes it, without repeating the transcript.
	if got := m.srv.engineSession(t.Context(), conv, "host"); got != "fresh-session" {
		t.Fatalf("the host's session was not kept: %q", got)
	}
	say(t, m, conv, "one more")
	args = engineLog(t, m, "args.json")
	if !strings.Contains(args, `"--resume", "fresh-session"`) {
		t.Errorf("the next message did not resume the host's session: %s", args)
	}
	if n := strings.Count(engineLog(t, m, "prompt.txt"), "not new instructions"); n != 1 {
		t.Errorf("the transcript was given %d times, want once", n)
	}
}

// A session the program cannot find, in the right place, starts again once, instead of failing with no reason.
func TestASessionTheProgramCannotFindStartsAgain(t *testing.T) {
	m, _ := sessionHarness(t, "gone")
	conv := "0123456789abcdef0123456789abcde9"
	dev := Principal{Name: "dev", UserID: "dev", Role: authn.Developer}
	m.srv.saveTurn(t.Context(), dev, conv, "first question", "first answer", nil, nil)
	m.srv.saveEngineSession(t.Context(), conv, "vanished", "host")
	text, errMsg := say(t, m, conv, "second question")
	if text != "answered" || errMsg != "" {
		t.Fatalf("it did not start again: %q, error %q", text, errMsg)
	}
	args := strings.Split(strings.TrimSpace(engineLog(t, m, "args.json")), "\n")
	if len(args) != 2 || !strings.Contains(args[0], "--resume") || strings.Contains(args[1], "--resume") {
		t.Errorf("want one try with the session and one without: %v", args)
	}
	if !strings.Contains(engineLog(t, m, "prompt.txt"), "first answer") {
		t.Error("the second try was not given the conversation")
	}
}

// When the program stops with nothing to say, the person is told what it printed, not an empty reason.
func TestAStoppedAgentSaysWhyWhenItCan(t *testing.T) {
	m, _ := sessionHarness(t, "silent")
	_, errMsg := say(t, m, "0123456789abcdef0123456789abcdea", "hello")
	if !strings.Contains(errMsg, "the agent stopped: claude: something went wrong in the sandbox") {
		t.Errorf("the reason: %q", errMsg)
	}
}

func engineEnvSeen(t *testing.T, m *mcpHarness) (home string, keys []string, cwd string) {
	t.Helper()
	matches, _ := filepath.Glob(filepath.Join(m.srv.cfg.DataDir, "engine", "*", "work", "env.json"))
	if len(matches) != 1 {
		t.Fatalf("the program did not run: %v", matches)
	}
	var e struct {
		Home string
		Keys []string
		Cwd  string
	}
	b, _ := os.ReadFile(matches[0])
	json.Unmarshal(b, &e)
	return e.Home, e.Keys, e.Cwd
}

// With the host chosen and "work as the server user" ticked, Claude Code's own tools get that user's home and environment
// (so aws, gh and git find their credentials) but never Forgeline's own settings; what its commands print is shown to the
// person without the credential-like values. Without the option, nothing of the sort.
func TestClaudeCodeOnTheHostCanWorkAsTheServerUser(t *testing.T) {
	m, _ := sessionHarness(t, "secret")
	t.Setenv("AWS_PROFILE", "forgeline-default")
	t.Setenv("FORGELINE_SERVER_TOKEN", "server-token-0123456789")
	t.Setenv("FORGELINE_MASTER_KEY", "master-key-0123456789")
	t.Setenv("MY_API_TOKEN", "tok-supersecret-98765")
	realHome := os.Getenv("HOME")

	// Off (the default): a clean environment and the program's own home.
	say(t, m, "0123456789abcdef0123456789abcdf1", "first")
	home, keys, _ := engineEnvSeen(t, m)
	if home == realHome || slices.Contains(keys, "AWS_PROFILE") || slices.Contains(keys, "MY_API_TOKEN") {
		t.Fatalf("by default the program has the server user's environment: home %s, %v", home, keys)
	}
	// On: the host is chosen, with the option, for administrators and the developer.
	m.admin.expect(200, "PUT", "/v1/assistant/host-shell", map[string]any{"enabled": true, "env": true, "developers": []string{"dev"}})
	var g hostShellJSON
	json.Unmarshal(m.admin.expect(200, "GET", "/v1/assistant/host-shell", nil), &g)
	if !g.Env {
		t.Fatalf("the option was not kept: %+v", g)
	}
	events, _ := answerOf(t, m.streamWith(m.dev, map[string]any{"conversationId": "0123456789abcdef0123456789abcdf2", "message": "second"}, "unused"))
	home, keys, _ = engineEnvSeen(t, m)
	if home != realHome || !slices.Contains(keys, "AWS_PROFILE") || !slices.Contains(keys, "MY_API_TOKEN") || !slices.Contains(keys, "PATH") {
		t.Errorf("the program does not have the server user's home and environment: home %s, %v", home, keys)
	}
	for _, k := range keys {
		if strings.HasPrefix(strings.ToUpper(k), "FORGELINE_") {
			t.Errorf("Forgeline's own setting %s was passed on", k)
		}
	}
	if !slices.Contains(keys, claudeTokenName) {
		t.Error("the program's own token was not set")
	}
	// What the person is shown of a command's output has no credential-like value in it.
	shown := ""
	for _, f := range events {
		if f["type"] == "TOOL_CALL_RESULT" {
			shown += f["content"].(string)
		}
	}
	if strings.Contains(shown, "tok-supersecret-98765") || !strings.Contains(shown, "[hidden]") {
		t.Errorf("a command's output was shown with a secret in it: %q", shown)
	}
	// The option is its own choice: the host without it, a turned-off host, a developer who is not named and an agent get
	// the clean environment.
	ada := Principal{Name: "ada", UserID: "ada", Role: authn.Admin}
	ctxAda := context.WithValue(t.Context(), principalKey{}, ada)
	if !m.srv.hostEnv(ctxAda, ada) {
		t.Fatal("an administrator does not work as the server user with the option on")
	}
	if m.srv.hostEnv(context.WithValue(ctxAda, agentScopeKey{}, &agentScope{label: "a@1"}), ada) {
		t.Error("an agent works as the server user")
	}
	if m.srv.hostEnv(t.Context(), Principal{Name: "dev2", UserID: "dev2", Role: authn.Developer}) {
		t.Error("a developer who is not named works as the server user")
	}
	m.admin.expect(200, "PUT", "/v1/assistant/host-shell", map[string]any{"enabled": true, "env": false, "developers": []string{"dev"}})
	if m.srv.hostEnv(ctxAda, ada) {
		t.Error("the host without the option works as the server user")
	}
	m.admin.expect(200, "PUT", "/v1/assistant/host-shell", map[string]any{"enabled": false, "env": true})
	json.Unmarshal(m.admin.expect(200, "GET", "/v1/assistant/host-shell", nil), &g)
	if g.Env || m.srv.hostEnv(ctxAda, ada) {
		t.Errorf("the option stays on when the host is turned off: %+v", g)
	}
	// Sessions are kept per place: the server user's home is another place from the program's own.
	if enginePlace(false, true) == enginePlace(false, false) || enginePlace(true, false) == enginePlace(false, false) {
		t.Error("two different places share a session")
	}
	m.srv.saveEngineSession(t.Context(), "conv-x", "sess", enginePlace(false, false))
	if m.srv.engineSession(t.Context(), "conv-x", enginePlace(false, true)) != "" {
		t.Error("a session made in the program's own home was resumed in the server user's")
	}
	if os.Getenv("HOME") != realHome {
		t.Fatal("the test changed HOME")
	}
	// The environment is built without Forgeline's own settings.
	for _, e := range hostEngineEnvironment() {
		if strings.HasPrefix(e, "FORGELINE_") || strings.HasPrefix(e, claudeTokenName+"=") {
			t.Errorf("hostEngineEnvironment passed %s", strings.SplitN(e, "=", 2)[0])
		}
	}
}
