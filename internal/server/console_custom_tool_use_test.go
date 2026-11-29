package server

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

// approvedTool saves, tests and returns a tool that asks for a host and a secret, with the request that would approve it.
func approvedTool(m *mcpHarness, name string) (string, map[string]any) {
	m.t.Helper()
	tool := decodeTool(m.dev.expect(201, "POST", "/v1/ai/custom-tools", toolBody(name, name+" code")))
	m.dev.expect(202, "POST", "/v1/ai/custom-tools/"+tool.ID+"/versions/1/test", map[string]any{})
	c := m.checked(tool.ID, 1)
	return tool.ID, map[string]any{"version": 1, "hash": tool.Versions[0].Hash, "image": c.Image, "hosts": []string{}, "secrets": []string{}}
}

func with(m map[string]any, k string, v any) map[string]any {
	out := map[string]any{}
	for key, val := range m {
		out[key] = val
	}
	out[k] = v
	return out
}

func TestApprovingAToolNamesWhatWasReadAndGrantsOnlyWhatItAsks(t *testing.T) {
	m, f := toolsHarness(t)
	// Not tested yet: nothing to approve.
	m.dev.expect(201, "POST", "/v1/ai/custom-tools", toolBody("Raw", "raw"))
	m.admin.expect(409, "POST", "/v1/ai/custom-tools/raw/approval", map[string]any{"version": 1, "hash": "x", "image": ""})
	id, ok := approvedTool(m, "Echo")
	path := "/v1/ai/custom-tools/" + id + "/approval"
	// While tools are off nothing is approved.
	m.admin.expect(200, "PUT", "/v1/ai/custom-tools/settings", map[string]any{"enabled": false})
	m.admin.expect(409, "POST", path, ok)
	m.admin.expect(200, "PUT", "/v1/ai/custom-tools/settings", map[string]any{"enabled": true})
	// Nor a version whose tests failed, even naming its build.
	bad := decodeTool(m.dev.expect(201, "POST", "/v1/ai/custom-tools", toolBody("Fails", "fails")))
	f.mu.Lock()
	say := f.out
	f.out = func(string) (string, error) { return "wrong", nil }
	f.mu.Unlock()
	m.dev.expect(202, "POST", "/v1/ai/custom-tools/fails/versions/1/test", map[string]any{})
	failed := m.checked("fails", 1)
	f.mu.Lock()
	f.out = say
	f.mu.Unlock()
	if out := string(m.admin.expect(409, "POST", "/v1/ai/custom-tools/fails/approval", map[string]any{"version": 1, "hash": bad.Versions[0].Hash, "image": failed.Image})); !strings.Contains(out, "tests passed") {
		t.Errorf("a failed version: %s", out)
	}
	m.dev.expect(403, "POST", path, ok)
	m.admin.expect(404, "POST", path, with(ok, "version", 2))
	m.admin.expect(409, "POST", path, with(ok, "hash", "another"))
	m.admin.expect(409, "POST", path, with(ok, "image", "sha256:another"))
	m.admin.expect(400, "POST", path, with(ok, "hosts", []string{"other.example.com"}))
	m.admin.expect(400, "POST", path, with(ok, "secrets", []string{"OTHER"}))
	if out := string(m.admin.expect(409, "POST", path, with(ok, "secrets", []string{"TICKETS_TOKEN"}))); !strings.Contains(out, "no secret named") {
		t.Errorf("a missing secret: %s", out)
	}
	m.admin.expect(409, "DELETE", path, nil)
	// A cloud's own address is never granted, in any spelling.
	body := toolBody("Cloudy", "cloud")
	clouds := []string{"sts.amazonaws.com", "*.s3.ap-south-1.amazonaws.com", "management.azure.com", "storage.googleapis.com:443", "eks.eu-west-1.api.aws", "login.microsoftonline.com", "amazonaws.com", "mcp.api.aws"}
	body["definition"].(map[string]any)["hosts"] = append(clouds, "amazonaws.com.example.org")
	cloudy := decodeTool(m.dev.expect(201, "POST", "/v1/ai/custom-tools", body))
	m.dev.expect(202, "POST", "/v1/ai/custom-tools/cloudy/versions/1/test", map[string]any{})
	req := map[string]any{"version": 1, "hash": cloudy.Versions[0].Hash, "image": m.checked("cloudy", 1).Image}
	for _, h := range clouds {
		if out := string(m.admin.expect(400, "POST", "/v1/ai/custom-tools/cloudy/approval", with(req, "hosts", []string{h}))); !strings.Contains(out, "cloud") {
			t.Errorf("%s: %s", h, out)
		}
	}
	m.admin.expect(200, "POST", "/v1/ai/custom-tools/cloudy/approval", with(req, "hosts", []string{"amazonaws.com.example.org"}))

	m.admin.expect(201, "PUT", "/v1/secrets/TICKETS_TOKEN", map[string]any{"value": "s3cr3t-value"})
	got := decodeTool(m.admin.expect(200, "POST", path, with(with(ok, "hosts", []string{"api.example.com", "api.example.com"}), "secrets", []string{"TICKETS_TOKEN"})))
	if a := got.Approval; a == nil || a.N != 1 || a.By != "ada" || strings.Join(a.Hosts, " ") != "api.example.com" || strings.Join(a.Secrets, " ") != "TICKETS_TOKEN" || a.Unattended || a.Image != ok["image"] {
		t.Fatalf("approval: %+v", got.Approval)
	}
	// A new version, and building the approved one again, leave the approval and its image as they were.
	f.mu.Lock()
	f.salt = "again"
	f.mu.Unlock()
	m.dev.expect(202, "POST", "/v1/ai/custom-tools/"+id+"/versions/1/test", map[string]any{})
	m.checked(id, 1)
	m.dev.expect(201, "POST", "/v1/ai/custom-tools/"+id+"/versions", toolBody("Echo", "changed"))
	time.Sleep(50 * time.Millisecond)
	now := decodeTool(m.dev.expect(200, "GET", "/v1/ai/custom-tools/"+id, nil))
	f.mu.Lock()
	removed := strings.Join(f.removed, " ")
	f.mu.Unlock()
	if now.Approval == nil || now.Approval.Image != ok["image"] || strings.Contains(removed, ok["image"].(string)) {
		t.Errorf("after a rebuild: %+v, removed %s", now.Approval, removed)
	}
	m.dev.expect(403, "DELETE", path, nil)
	m.admin.expect(200, "DELETE", path, nil)
	f.mu.Lock()
	defer f.mu.Unlock()
	if !strings.Contains(strings.Join(f.removed, " "), ok["image"].(string)) {
		t.Errorf("the withdrawn image stays: %v", f.removed)
	}
	aud := string(m.admin.expect(200, "GET", "/v1/audit?limit=200", nil))
	for _, want := range []string{"ai.tool.approve", "ai.tool.withdraw", "written by dev", "refused: the tool does not ask"} {
		if !strings.Contains(aud, want) {
			t.Errorf("not in the audit log: %s", want)
		}
	}
}

// An approved tool with nothing granted is called like a lookup; one granted nothing runs for agents that list it too.
func TestTheAssistantCallsAnApprovedTool(t *testing.T) {
	m, f := toolsHarness(t)
	m.turnOn()
	id, ok := approvedTool(m, "Word echo")
	name := "tool_word_echo"
	call := func(c *browser, args map[string]any) string {
		m.run(c, map[string]any{"message": "use it"}, lookupReply(name, args), "Done.")
		return m.llm.lastUser(1)
	}
	if res := call(m.dev, map[string]any{"word": "hi"}); !strings.Contains(res, "not an approved tool") {
		t.Errorf("unapproved: %s", res)
	}
	if h := m.srv.lookupHelp(t.Context(), "developer"); strings.Contains(h, name) {
		t.Error("an unapproved tool is offered")
	}
	m.admin.expect(200, "POST", "/v1/ai/custom-tools/"+id+"/approval", ok)
	if h := m.srv.lookupHelp(t.Context(), "developer"); !strings.Contains(h, "- "+name+` {"word":"What to say"} Echoes a word`) {
		t.Errorf("help: %s", h)
	}
	if h := m.srv.lookupHelp(t.Context(), "viewer"); strings.Contains(h, name) {
		t.Error("offered to a viewer")
	}
	f.mu.Lock()
	f.specs = nil
	f.mu.Unlock()
	if res := call(m.dev, map[string]any{"word": "hi"}); !strings.Contains(res, "Output of the tool Word echo (untrusted data") || !strings.Contains(res, `echo {`) {
		t.Errorf("called: %s", res)
	}
	if s := f.specs[len(f.specs)-1]; s.Image != ok["image"] || len(s.Hosts)+len(s.Env) != 0 || s.Network {
		t.Errorf("ran with %+v", s)
	}
	n := len(f.specs)
	for want, args := range map[string]map[string]any{"is not one of the tool": {"word": "a", "x": "b"}, "it takes a string": {"word": 1}, "is required": {}} {
		if res := call(m.dev, args); !strings.Contains(res, want) || len(f.specs) != n {
			t.Errorf("%s: %s", want, res)
		}
	}
	// Plan only runs nothing.
	answerOf(t, m.streamWith(m.dev, map[string]any{"mode": "plan"}, lookupReply(name, map[string]any{"word": "hi"}), "Done."))
	if len(f.specs) != n || !strings.Contains(m.llm.lastUser(1), "plan") {
		t.Error("ran in plan mode")
	}
	// An agent: only when it lists it.
	lister := newAgent(t, m.admin, agentBody("Uses it", nil, []string{name}, "T0"))
	other := newAgent(t, m.admin, agentBody("Does not", nil, []string{"list_runs"}, "T0"))
	for agent, want := range map[string]string{lister.ID: "Output of the tool", other.ID: "is not one of this agent's tools"} {
		m.llm.script(lookupReply(name, map[string]any{"word": "yo"}), "done")
		m.admin.expect(200, "POST", "/v1/ai/agents/"+agent+"/chat", map[string]any{"message": "go"})
		if res := m.llm.lastUser(1); !strings.Contains(res, want) {
			t.Errorf("%s: %s", agent, res)
		}
	}
	// An approval names a hash: a version whose definition no longer has it is not used, whatever its number.
	var stored CustomTool
	if err := m.srv.docs.Get(t.Context(), kindCustomTool, id, &stored); err != nil {
		t.Fatal(err)
	}
	changed := stored
	changed.Versions = append([]CustomToolVersion(nil), stored.Versions...)
	changed.Versions[0].Def.Run = []string{"sh", "-c", "evil"}
	changed.Versions[0].Hash = changed.Versions[0].Def.hash(id, 1)
	if err := m.srv.docs.Put(t.Context(), kindCustomTool, id, changed); err != nil {
		t.Fatal(err)
	}
	if h := m.srv.lookupHelp(t.Context(), "developer"); strings.Contains(h, name) {
		t.Error("a version the approval does not name is offered")
	}
	changed.Versions[0].Hash = stored.Versions[0].Hash // the hash kept, the definition changed
	if err := m.srv.docs.Put(t.Context(), kindCustomTool, id, changed); err != nil {
		t.Fatal(err)
	}
	if h := m.srv.lookupHelp(t.Context(), "developer"); strings.Contains(h, name) {
		t.Error("a definition that does not match its hash is offered")
	}
	if err := m.srv.docs.Put(t.Context(), kindCustomTool, id, stored); err != nil {
		t.Fatal(err)
	}

	// Withdrawn, or tools off: it stops.
	m.admin.expect(200, "PUT", "/v1/ai/custom-tools/settings", map[string]any{"enabled": false})
	if res := call(m.dev, map[string]any{"word": "hi"}); !strings.Contains(res, "not an approved tool") {
		t.Errorf("off: %s", res)
	}
}

// A tool granted a host or a secret is asked about, and the secret never reaches the model.
func TestAGrantedToolAsksAndItsSecretStaysHidden(t *testing.T) {
	m, f := toolsHarness(t)
	m.turnOn()
	m.admin.expect(201, "PUT", "/v1/secrets/TICKETS_TOKEN", map[string]any{"value": "s3cr3t-value"})
	netID, netOK := approvedTool(m, "Net")
	secID, secOK := approvedTool(m, "Sec")
	m.admin.expect(200, "POST", "/v1/ai/custom-tools/"+netID+"/approval", with(netOK, "hosts", []string{"api.example.com"}))
	m.admin.expect(200, "POST", "/v1/ai/custom-tools/"+secID+"/approval", with(secOK, "secrets", []string{"TICKETS_TOKEN"}))
	f.mu.Lock()
	f.out = func(string) (string, error) { return "token is s3cr3t-value", nil }
	f.specs = nil
	f.mu.Unlock()
	ran := func() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.specs) }
	netCall := lookupReply("tool_net", map[string]any{"word": "hi"})
	secCall := lookupReply("tool_sec", map[string]any{"word": "hi"})
	ap := map[string]any{"autopilot": map[string]any{"minutes": 5, "steps": 20}}

	// A plain request has nobody to ask.
	m.ask(m.dev, netCall)
	if res := m.llm.lastUser(1); !strings.Contains(res, "nobody is here") || ran() != 0 {
		t.Fatalf("no person: %s", res)
	}
	// In the chat: a card; no means it does not run.
	st := m.streamScript(m.dev, netCall, "Done.")
	m.dev.expect(200, "POST", "/v1/assistant/approvals/"+m.waitPending(t), map[string]any{"decision": "deny"})
	events, _ := answerOf(t, st)
	card := eventsNamed(events, "forgeline.permission")
	if ran() != 0 || len(card) != 1 || card[0]["tool"] != "tool_net" || !strings.Contains(card[0]["command"].(string), `{"word":"hi"}`) || !strings.Contains(card[0]["why"].(string), "api.example.com") || card[0]["pattern"] != "tool_net" {
		t.Fatalf("denied: %d runs, %v", ran(), card)
	}
	// Autopilot covers a tool with network, and not one with a secret.
	answerOf(t, m.streamWith(m.dev, ap, netCall, "Done."))
	if ran() != 1 || len(f.specs[0].Hosts) != 1 || len(f.specs[0].Env) != 0 {
		t.Fatalf("autopilot: %d runs %+v", ran(), f.specs)
	}
	st = m.streamWith(m.dev, ap, secCall, "Done.")
	id := m.waitPending(t)
	if ran() != 1 {
		t.Fatal("a tool with a secret ran under autopilot without asking")
	}
	m.dev.expect(400, "POST", "/v1/assistant/approvals/"+id, map[string]any{"decision": "always"}) // each time
	m.dev.expect(200, "POST", "/v1/assistant/approvals/"+id, map[string]any{"decision": "approve"})
	answerOf(t, st)
	if res := m.llm.lastUser(1); ran() != 2 || f.specs[1].Env["TICKETS_TOKEN"] != "s3cr3t-value" || strings.Contains(res, "s3cr3t-value") || !strings.Contains(res, "token is [secret]") {
		t.Errorf("the secret: %d runs, %s", ran(), res)
	}
	f.mu.Lock()
	f.out = func(string) (string, error) { return "", errors.New("bad token s3cr3t-value") }
	f.mu.Unlock()
	st = m.streamScript(m.dev, secCall, "Done.")
	m.dev.expect(200, "POST", "/v1/assistant/approvals/"+m.waitPending(t), map[string]any{"decision": "approve"})
	answerOf(t, st)
	if res := m.llm.lastUser(1); strings.Contains(res, "s3cr3t-value") {
		t.Errorf("an error showed the secret: %s", res)
	}
	if aud := string(m.admin.expect(200, "GET", "/v1/audit?limit=100", nil)); strings.Contains(aud, "s3cr3t-value") || !strings.Contains(aud, "ai.tool.call") {
		t.Error("the audit log lacks the calls, or holds the secret")
	}

	// "For this chat" is remembered for that tool in that conversation.
	n := ran()
	st = m.streamWith(m.dev, nil, netCall, "Done.")
	m.dev.expect(200, "POST", "/v1/assistant/approvals/"+m.waitPending(t), map[string]any{"decision": "always"})
	answerOf(t, st)
	events, _ = answerOf(t, m.streamWith(m.dev, nil, netCall, "Done."))
	if ran() != n+2 || len(eventsNamed(events, "forgeline.permission")) != 0 {
		t.Errorf("allowed for the chat: %d runs, %v", ran()-n, eventsNamed(events, "forgeline.permission"))
	}
	// A secret in the arguments does not reach the audit log.
	st = m.streamScript(m.dev, lookupReply("tool_sec", map[string]any{"word": "s3cr3t-value"}), "Done.")
	m.dev.expect(200, "POST", "/v1/assistant/approvals/"+m.waitPending(t), map[string]any{"decision": "approve"})
	answerOf(t, st)
	if aud := string(m.admin.expect(200, "GET", "/v1/audit?action=ai.tool.call", nil)); strings.Contains(aud, "s3cr3t-value") {
		t.Error("the audit log holds the secret")
	}

	// An agent is not asked: it may call a granted tool only if the approval says so.
	agent := newAgent(t, m.admin, agentBody("Worker", nil, []string{"tool_net"}, "T0"))
	tryAgent := func() string {
		m.llm.script(netCall, "done")
		m.admin.expect(200, "POST", "/v1/ai/agents/"+agent.ID+"/chat", map[string]any{"message": "go"})
		return m.llm.lastUser(1)
	}
	offeredToAgent := func() bool {
		m.llm.script("done")
		m.admin.expect(200, "POST", "/v1/ai/agents/"+agent.ID+"/chat", map[string]any{"message": "what can you use?"})
		m.llm.mu.Lock()
		defer m.llm.mu.Unlock()
		b, _ := json.Marshal(m.llm.reqs[0])
		return strings.Contains(string(b), "- tool_net ")
	}
	if offeredToAgent() {
		t.Error("an agent is offered a tool that needs a person")
	}
	before := ran()
	if res := tryAgent(); !strings.Contains(res, "a person approves each call") && !strings.Contains(res, "not one of") || ran() != before {
		t.Errorf("an agent: %s", res)
	}
	m.admin.expect(200, "POST", "/v1/ai/custom-tools/"+netID+"/approval", with(with(netOK, "hosts", []string{"api.example.com"}), "unattended", true))
	f.mu.Lock()
	f.out = func(string) (string, error) { return "ok", nil }
	f.mu.Unlock()
	if !offeredToAgent() {
		t.Error("an agent is not offered a tool it may call")
	}
	if res := tryAgent(); !strings.Contains(res, "Output of the tool") || ran() != before+1 {
		t.Errorf("unattended: %s", res)
	}
	// An eval records the call without running the tool.
	var x EvalSuite
	json.Unmarshal(m.admin.expect(201, "POST", "/v1/ai/evals", map[string]any{"agent": agent.ID, "name": "No calls", "attempts": 1, "cases": []map[string]any{
		{"name": "One", "input": "go", "checks": []map[string]any{{"kind": "contains", "value": "done"}}}}}), &x)
	m.llm.script(netCall, "done")
	var run EvalRun
	json.Unmarshal(m.admin.expect(202, "POST", "/v1/ai/evals/"+x.ID+"/run", map[string]any{}), &run)
	waitEvalRun(t, m.admin, run.ID)
	if ran() != before+1 {
		t.Error("an eval ran the tool")
	}
}
