package server

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/forgelinehq/forgeline/internal/authn"
)

// hostRuns records what was run on the host and answers like a shell would.
type hostRuns struct {
	mu   sync.Mutex
	runs [][]string
}

func (h *hostRuns) run(_ context.Context, name string, args ...string) ([]byte, string, error) {
	if name != "env" { // the harness's own AWS identity check and the like
		return []byte(`{"Account":"111122223333","Arn":"arn:aws:sts::111122223333:assumed-role/Admin/ada","UserId":"AROA:ada"}`), "", nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.runs = append(h.runs, append([]string{name}, args...))
	return []byte("Filesystem 40% used\n"), "", nil
}

func (h *hostRuns) count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.runs)
}

func hostHarness(t *testing.T) (*mcpHarness, *hostRuns) {
	t.Helper()
	m := newMCPHarness(t)
	h := &hostRuns{}
	m.srv.run = h.run
	m.admin.createUser("dev2", authn.Developer)
	return m, h
}

func host(command string) string {
	return lookupReply(runHostTool, map[string]any{"command": command, "why": "check the disk"})
}

// hostCard answers the one permission card waiting, as the person who is asked.
func (m *mcpHarness) hostCard(t *testing.T, c *browser, decision string) {
	t.Helper()
	id := m.waitPending(t)
	c.expect(200, "POST", "/v1/assistant/approvals/"+id, map[string]any{"decision": decision})
}

func TestTheServerShellIsOffUntilAnAdministratorTurnsItOnAndNamesWho(t *testing.T) {
	m, h := hostHarness(t)
	if help := m.srv.lookupHelp(context.Background(), authn.Developer); strings.Contains(help, runHostTool) {
		t.Error("run_host is offered with no chat")
	}
	m.ask(m.admin, host("df -h"))
	if res := m.llm.lastUser(1); !strings.Contains(res, "turned off") || h.count() != 0 {
		t.Fatalf("off: %s", res)
	}
	// Only an administrator changes the setting, and the names must be developers.
	m.dev.expect(403, "PUT", "/v1/assistant/host-shell", map[string]any{"enabled": true})
	m.admin.expect(400, "PUT", "/v1/assistant/host-shell", map[string]any{})
	m.admin.expect(400, "PUT", "/v1/assistant/host-shell", map[string]any{"enabled": true, "developers": []string{"view"}})
	m.admin.expect(400, "PUT", "/v1/assistant/host-shell", map[string]any{"enabled": true, "developers": []string{"grace"}}) // an administrator
	m.admin.expect(400, "PUT", "/v1/assistant/host-shell", map[string]any{"enabled": true, "developers": []string{"nobody"}})
	m.admin.expect(200, "PUT", "/v1/assistant/host-shell", map[string]any{"enabled": true, "developers": []string{"dev"}})

	var g hostShellJSON
	json.Unmarshal(m.dev.expect(200, "GET", "/v1/assistant/host-shell", nil), &g)
	if !g.Enabled || !g.MayUse || g.User == "" || len(g.Developers) != 0 {
		t.Errorf("a granted developer sees: %+v", g)
	}
	json.Unmarshal(m.admin.expect(200, "GET", "/v1/assistant/host-shell", nil), &g)
	if len(g.Developers) != 1 || g.Developers[0] != "dev" {
		t.Errorf("an administrator sees who is granted: %+v", g)
	}
	json.Unmarshal(m.login("dev2").expect(200, "GET", "/v1/assistant/host-shell", nil), &g)
	if g.MayUse {
		t.Error("a developer who is not granted may use it")
	}
	m.ask(m.login("dev2"), host("df -h"))
	if res := m.llm.lastUser(1); !strings.Contains(res, "not one of the people") || h.count() != 0 {
		t.Errorf("not granted: %s", res)
	}
	if aud := string(m.admin.expect(200, "GET", "/v1/audit?action=assistant.hostshell.update", nil)); !strings.Contains(aud, "on, for administrators and: dev") {
		t.Errorf("the setting is not audited: %s", aud)
	}
}

func TestEveryServerShellCommandAsksAndRunsWithAScrubbedEnvironment(t *testing.T) {
	m, h := hostHarness(t)
	m.admin.expect(200, "PUT", "/v1/assistant/host-shell", map[string]any{"enabled": true, "developers": []string{"dev"}})

	// Nobody to ask in a plain request: nothing runs.
	m.ask(m.dev, host("df -h"))
	if res := m.llm.lastUser(1); !strings.Contains(res, "nobody is here to give it") || h.count() != 0 {
		t.Fatalf("no person: %s", res)
	}
	// In the chat the exact command is shown, with where it runs, and nothing runs until the answer.
	s1 := m.streamScript(m.dev, host("df -h"), "Done.")
	id := m.waitPending(t)
	time.Sleep(50 * time.Millisecond)
	if h.count() != 0 {
		t.Fatal("it ran before the person answered")
	}
	m.dev.expect(200, "POST", "/v1/assistant/approvals/"+id, map[string]any{"decision": "approve"})
	events, res := answerOf(t, s1)
	card := eventsNamed(events, "forgeline.permission")
	if len(card) != 1 || card[0]["tool"] != runHostTool || card[0]["command"] != "df -h" || !strings.Contains(card[0]["why"].(string), "not in the sandbox") || !strings.Contains(card[0]["why"].(string), "check the disk") || card[0]["pattern"] != "df *" {
		t.Fatalf("card: %v", card)
	}
	if h.count() != 1 || res == nil || !strings.Contains(res["content"].(string), "Filesystem 40% used") {
		t.Fatalf("approved once: %d runs, %v", h.count(), res)
	}
	got := strings.Join(h.runs[0], " ")
	if !strings.HasPrefix(got, "env -i PATH=") || !strings.Contains(got, "timeout -k 5 60 bash -c") || !strings.HasSuffix(got, " _ df -h") || strings.Contains(got, "FORGELINE") {
		t.Errorf("how it ran: %s", got)
	}
	// Once is once, and no is no.
	s2 := m.streamScript(m.dev, host("df -h"), "Done.")
	m.hostCard(t, m.dev, "deny")
	if _, r := answerOf(t, s2); r == nil || !strings.Contains(r["content"].(string), "you said no") || h.count() != 1 {
		t.Errorf("denied: %v, %d runs", r, h.count())
	}
	// A command that changes something cannot be allowed for good: the card refuses "always", and the answer stays open.
	s3 := m.streamScript(m.dev, host("rm -rf old"), "Done.")
	id = m.waitPending(t)
	m.dev.expect(400, "POST", "/v1/assistant/approvals/"+id, map[string]any{"decision": "always"})
	m.dev.expect(200, "POST", "/v1/assistant/approvals/"+id, map[string]any{"decision": "deny"})
	if _, r := answerOf(t, s3); r == nil || !strings.Contains(r["content"].(string), "you said no") || h.count() != 1 {
		t.Errorf("a change: %v, %d runs", r, h.count())
	}
	// A command that only looks can: the next one runs without asking, and the rule is the person's own.
	s4 := m.streamScript(m.dev, host("df -h"), "Done.")
	m.hostCard(t, m.dev, "always")
	answerOf(t, s4)
	m.ask(m.dev, host("df -h /var"))
	if h.count() != 3 {
		t.Fatalf("an always-allowed look did not run without asking: %d", h.count())
	}
	var pm struct{ Rules []PermRule }
	json.Unmarshal(m.dev.expect(200, "GET", "/v1/assistant/permissions", nil), &pm)
	if len(pm.Rules) != 1 || pm.Rules[0].Tool != permToolHost || pm.Rules[0].Pattern != "df *" || pm.Rules[0].Effect != permAllow {
		t.Fatalf("rules: %+v", pm.Rules)
	}
	// The rule covers a command that looks, never a longer one chained to something else.
	s5 := m.streamScript(m.dev, host("df -h; rm -rf old"), "Done.")
	m.hostCard(t, m.dev, "deny")
	answerOf(t, s5)
	if h.count() != 3 {
		t.Errorf("an allowed kind ran a chained change: %d", h.count())
	}
	// An organisation deny stops it for everyone, even with their allow.
	m.admin2.expect(201, "POST", "/v1/assistant/permissions/rules", map[string]any{"scope": "org", "effect": "deny", "tool": permToolHost, "pattern": "df *"})
	m.ask(m.dev, host("df -h"))
	if res := m.llm.lastUser(1); !strings.Contains(res, "denies") || h.count() != 3 {
		t.Errorf("org deny: %s", res)
	}
	// What the server's own process holds is not read this way.
	m.ask(m.admin, host("cat /proc/1/environ"))
	if res := m.llm.lastUser(1); !strings.Contains(res, "environment") || h.count() != 3 {
		t.Errorf("environ: %s", res)
	}
	aud := string(m.admin.expect(200, "GET", "/v1/audit?limit=100", nil))
	for _, want := range []string{"assistant.host.command", "approved once", "approved, and always allowed", "allowed by rule", "refused"} {
		if !strings.Contains(aud, want) {
			t.Errorf("audit lacks %q", want)
		}
	}
}

// Autopilot answers for cards that it may; never for this one.
func TestAutopilotAndAgentsNeverGetTheServerShell(t *testing.T) {
	m, h := hostHarness(t)
	var off hostShellJSON
	json.Unmarshal(m.admin.expect(200, "GET", "/v1/assistant/host-shell", nil), &off)
	if off.Enabled || off.MayUse {
		t.Errorf("an administrator may use it while it is off: %+v", off)
	}
	m.admin.expect(200, "PUT", "/v1/assistant/host-shell", map[string]any{"enabled": true})
	// With the sandbox on, autopilot approves an agent's own commands; this one it still never approves.
	m.admin.expect(200, "PUT", "/v1/assistant/sandbox", map[string]any{"enabled": true})
	s1 := m.streamWith(m.admin, map[string]any{"autopilot": map[string]any{"steps": 5}}, host("df -h"), "Done.")
	id := m.waitPending(t) // still asks the person
	if h.count() != 0 {
		t.Fatal("autopilot ran a host command")
	}
	m.admin.expect(200, "POST", "/v1/assistant/approvals/"+id, map[string]any{"decision": "deny"})
	answerOf(t, s1)

	ctx := context.WithValue(context.WithValue(t.Context(), principalKey{}, Principal{Name: "ada", UserID: "ada", Role: authn.Admin}), agentScopeKey{}, &agentScope{label: "a@1"})
	if _, err := m.srv.lookupRunHost(ctx, json.RawMessage(`{"command":"df -h"}`)); err == nil || !strings.Contains(err.Error(), "agent never") || h.count() != 0 {
		t.Errorf("an agent: %v", err)
	}
	if m.srv.hostShellOffered(ctx) {
		t.Error("an agent is offered the tool")
	}
}

func TestPlanOnlyAllowsOnlyHostCommandsThatLookAndRulesForHostAreChecked(t *testing.T) {
	if changesInPlanMode(lookupCall{Tool: runHostTool, Args: json.RawMessage(`{"command":"df -h"}`)}) {
		t.Error("a look is refused while planning")
	}
	if !changesInPlanMode(lookupCall{Tool: runHostTool, Args: json.RawMessage(`{"command":"rm -rf x"}`)}) {
		t.Error("a change is allowed while planning")
	}
	for _, r := range []struct {
		r    PermRule
		want string
	}{
		{PermRule{Tool: permToolHost, Effect: permAllow, Pattern: "rm *"}, "just looks"},
		{PermRule{Tool: permToolHost, Effect: permAllow, Pattern: "* -h"}, "just looks"},
		{PermRule{Tool: permToolHost, Effect: permAllow, Pattern: "d* -h"}, "just looks"},
		{PermRule{Tool: permToolHost, Effect: "maybe", Pattern: "df *"}, "effect"},
		{PermRule{Tool: "bash", Effect: permDeny, Pattern: "rm *"}, "call_aws or run_host"},
	} {
		if got := ruleProblem(r.r); !strings.Contains(got, r.want) {
			t.Errorf("%+v: %q, want %q", r.r, got, r.want)
		}
	}
	for _, ok := range []PermRule{
		{Tool: permToolHost, Effect: permAllow, Pattern: "df *"},
		{Tool: permToolHost, Effect: permDeny, Pattern: "rm *"},
		{Tool: permToolHost, Effect: permAsk, Pattern: "*"},
	} {
		if got := ruleProblem(ok); got != "" {
			t.Errorf("%+v refused: %s", ok, got)
		}
	}
}

// The AWS list of services that always ask is about AWS: a host command that merely has such a word in it is judged
// like any other.
func TestHostRulesDoNotUseTheAWSAlwaysAskList(t *testing.T) {
	me := Principal{Name: "ada", UserID: "u1", Role: authn.Admin}
	d := permissionsDoc{Rules: []PermRule{{ID: "1", Scope: scopePerson, Owner: "u1", Tool: permToolHost, Pattern: "ls *", Effect: permAllow, By: "ada"}}}
	if got := d.decide(me, permToolHost, "ls iam"); got.Effect != permAllow {
		t.Errorf("ls iam: %s", got.Effect)
	}
	if got := d.decide(me, permToolHost, "df -h"); got.Effect != permAsk {
		t.Errorf("df -h with no rule: %s", got.Effect)
	}
}
