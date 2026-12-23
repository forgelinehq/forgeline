package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/forgelinehq/forgeline/internal/authn"
	"github.com/forgelinehq/forgeline/internal/executor"
)

// fullCtx is a chat of a person with that role, who answers every card with answer and is counted.
func fullCtx(role authn.Role, answer string, asked *[]string) (context.Context, Principal) {
	p := Principal{UserID: "u1", Name: "uma", Role: role}
	ctx := context.WithValue(context.Background(), principalKey{}, p)
	return context.WithValue(ctx, permAskerKey{}, permAsker(func(r permRequest) (string, error) {
		*asked = append(*asked, r.Command)
		return answer, nil
	})), p
}

func setPermissions(t *testing.T, h *harness, d permissionsDoc) {
	t.Helper()
	if err := h.srv.docs.Put(context.Background(), kindSettings, idPermissions, d); err != nil {
		t.Fatal(err)
	}
}

func TestOnlyAnAdministratorSwitchesFullControl(t *testing.T) {
	h := newHarness(t, &executor.Fake{})
	admin := h.adminBrowser("ada")
	admin.createUser("dev", authn.Developer)
	dev := h.login("dev")
	read := func(b *browser) (out fullControlJSON) {
		if err := json.Unmarshal(b.expect(200, "GET", "/v1/assistant/full-control", nil), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if got := read(admin); got.Enabled || got.Yours {
		t.Fatalf("it starts on: %+v", got)
	}
	dev.expect(403, "PUT", "/v1/assistant/full-control", map[string]any{"enabled": true})
	admin.expect(400, "PUT", "/v1/assistant/full-control", map[string]any{})
	admin.expect(200, "PUT", "/v1/assistant/full-control", map[string]any{"enabled": true})
	if a, d := read(admin), read(dev); !a.Yours || !d.Enabled || d.Yours {
		t.Fatalf("administrator %+v, developer %+v", a, d)
	}
	if aud := string(admin.expect(200, "GET", "/v1/audit?action=assistant.fullcontrol.settings", nil)); !strings.Contains(aud, "without approval cards") {
		t.Errorf("not in the audit log: %s", aud)
	}
	// The assistant cannot switch it for itself through the API tool.
	for _, path := range []string{"/v1/assistant/full-control", "/v1/assistant/host-shell"} {
		if !forgelineNever.MatchString(path) {
			t.Errorf("%s is not refused to the assistant", path)
		}
	}
}

// Every kind of card goes, for an administrator who is there to be asked; what deletes stays.
func TestFullControlGate(t *testing.T) {
	h := newHarness(t, &executor.Fake{})
	s := h.srv
	var asked []string
	admin, p := fullCtx(authn.Admin, decisionOnce, &asked)
	dev, pd := fullCtx(authn.Developer, decisionOnce, &asked)
	secret := gateRequest{Kind: gateSecret, Tool: runShellTool, Detail: "env"}
	if s.autopilotApproves(admin, p, secret) {
		t.Fatal("approved with the switch off")
	}
	setPermissions(t, h, permissionsDoc{FullControl: true})
	for _, g := range []gateRequest{secret, {Kind: gateRunPipeline, Detail: "deploy"}, {Kind: gateCapability, Detail: "sandbox"}, {Kind: gateAgentTool, Tool: runHostTool, Detail: "make"}} {
		if !s.autopilotApproves(admin, p, g) {
			t.Errorf("%s still asks", g.Kind)
		}
	}
	if s.autopilotApproves(dev, pd, secret) {
		t.Error("a developer got full control")
	}
	if s.autopilotApproves(context.WithValue(admin, agentScopeKey{}, &agentScope{}), p, secret) {
		t.Error("an agent got full control")
	}
	if s.autopilotApproves(context.WithValue(context.Background(), principalKey{}, p), p, secret) {
		t.Error("granted with nobody there to ask about a delete")
	}
	// With autopilot on too, a delete is asked.
	ap, _ := startAutopilot(autopilotKeyFor(p, "fc1"), autopilotRequest{})
	defer endAutopilot(autopilotKeyFor(p, "fc1"))
	if s.autopilotApproves(context.WithValue(admin, autopilotKey{}, ap), p, gateRequest{Kind: gateAgentTool, Tool: "Bash", Detail: "rm -rf build"}) {
		t.Error("a delete ran without a card")
	}
}

func TestFullControlAWS(t *testing.T) {
	h := newHarness(t, &executor.Fake{})
	s := h.srv
	var asked []string
	change := func(ctx context.Context, cmd string) error {
		args, _, _, err := parseAWSOpen(cmd)
		if err != nil {
			t.Fatal(err)
		}
		_, err = s.permitChange(ctx, "", args, "ap-south-1")
		return err
	}
	yes, _ := fullCtx(authn.Admin, decisionOnce, &asked)
	no, _ := fullCtx(authn.Admin, decisionDenied, &asked)
	setPermissions(t, h, permissionsDoc{FullControl: true})
	if err := change(yes, "aws sqs create-queue --queue-name q"); err != nil || len(asked) != 0 {
		t.Fatalf("a change on a protected account: %v, asked %v", err, asked)
	}
	if err := change(no, "aws sqs delete-queue --queue-url=q"); err == nil || len(asked) != 1 {
		t.Fatalf("a delete that was refused: %v, asked %v", err, asked)
	}
	if err := change(yes, "aws sqs delete-queue --queue-url=q"); err != nil || len(asked) != 2 {
		t.Fatalf("a delete that was approved: %v, asked %v", err, asked)
	}
	rule := func(effect string) {
		setPermissions(t, h, permissionsDoc{FullControl: true, Rules: []PermRule{{ID: "r", Scope: scopeOrg, Tool: permToolAWS, Pattern: "aws sqs create-queue *", Effect: effect}}})
	}
	rule(permDeny)
	if err := change(yes, "aws sqs create-queue --queue-name q"); err == nil {
		t.Error("a deny rule was passed")
	}
	rule(permAsk)
	before := len(asked)
	if err := change(yes, "aws sqs create-queue --queue-name q"); err != nil || len(asked) != before+1 {
		t.Errorf("an ask rule: %v, asked %d times", err, len(asked)-before)
	}
	dev, _ := fullCtx(authn.Developer, decisionOnce, &asked)
	setPermissions(t, h, permissionsDoc{FullControl: true})
	if err := change(dev, "aws sqs create-queue --queue-name q"); err == nil {
		t.Error("a developer changed a protected account")
	}
}

// Secrets and data may be read; where the call goes and this server's files stay closed.
func TestFullControlParser(t *testing.T) {
	for _, cmd := range []string{
		"aws secretsmanager get-secret-value --secret-id x", "aws sts assume-role --role-arn=a --role-session-name=b",
		"aws iam create-access-key --user-name bob", "aws ssm get-parameter --name=x --with-decryption",
		"aws apigateway get-api-key --api-key=k --include-value",
	} {
		if _, _, _, err := parseAWSCall(cmd); err == nil {
			t.Errorf("without full control, accepted: %s", cmd)
		}
		if _, _, _, err := parseAWSOpen(cmd); err != nil {
			t.Errorf("with full control, refused: %s: %v", cmd, err)
		}
	}
	for _, cmd := range []string{
		"aws sqs list-queues --endpoint-url=http://example.com", "aws sqs list-queues --profile=other",
		"aws sqs create-queue --cli-input-json=file:///etc/passwd", "aws sqs list-queues; id",
	} {
		if _, _, _, err := parseAWSOpen(cmd); err == nil {
			t.Errorf("with full control, accepted: %s", cmd)
		}
	}
	secret := []awsCall{{Service: "secretsmanager", Operation: "GetSecretValue"}}
	if _, err := checkCallsWith(secret, false, false); err == nil {
		t.Error("a secret was read by script without full control")
	}
	if _, err := checkCallsWith(secret, false, true); err != nil {
		t.Error(err)
	}
	if _, err := checkCallsWith([]awsCall{{Service: "sqs", Operation: "DeleteQueue"}}, false, true); err == nil {
		t.Error("the read script took a change")
	}
}

func TestWhatCountsAsDestructive(t *testing.T) {
	for _, c := range []string{"rm -rf x", "sudo rmdir /x", "aws s3 rm s3://b/k", "aws ec2 terminate-instances", "DELETE /v1/ai/agents/a", "git push --force", "git push -f origin x", "git push origin x -f", "git reset --hard HEAD~1", "git clean -fdx", "docker system prune", "DROP TABLE t", "kill 12", "kubectl delete pod p", "terraform destroy", "dd if=/dev/zero of=/dev/sda"} {
		if !destructiveRE.MatchString(c) {
			t.Errorf("%q would run without a card", c)
		}
	}
	for _, c := range []string{"ls -la", "make test", "aws sqs create-queue --queue-name q", "git push origin x", "npm install", "go build ./...", "POST /v1/ai/agents"} {
		if destructiveRE.MatchString(c) {
			t.Errorf("%q would ask", c)
		}
	}
}

func TestFullControlTellsTheModel(t *testing.T) {
	h := newHarness(t, &executor.Fake{})
	var asked []string
	admin, _ := fullCtx(authn.Admin, decisionOnce, &asked)
	if h.srv.fullControlGuidance(admin) != "" {
		t.Fatal("told with the switch off")
	}
	setPermissions(t, h, permissionsDoc{FullControl: true})
	if !strings.Contains(h.srv.engineBaseText(admin, ""), "given you full control") {
		t.Error("an engine is not told")
	}
	if h.srv.fullControlGuidance(context.WithValue(admin, modeKey{}, newModeState(modePlan, false))) != "" {
		t.Error("told while planning only")
	}
}

// Through a real chat: an administrator's commands run without a card, a delete still shows one, and a developer is
// asked as before.
func TestFullControlInAChat(t *testing.T) {
	was := permAskTimeout
	permAskTimeout = 300 * time.Millisecond
	t.Cleanup(func() { permAskTimeout = was })
	m, d := sandboxHarness(t)
	m.admin.expect(200, "PUT", "/v1/assistant/sandbox", map[string]any{"enabled": true})
	m.admin.expect(200, "PUT", "/v1/assistant/full-control", map[string]any{"enabled": true})
	run := func(b *browser, conv, cmd string) (cards int, system string) {
		st := m.streamWith(b, map[string]any{"conversationId": conv}, shell(map[string]any{"command": cmd}), "Done.")
		events, _ := answerOf(t, st) // a card nobody answers expires, and nothing runs
		return len(eventsNamed(events, "forgeline.permission")), m.lastSystem()
	}
	cards, system := run(m.admin, "0123456789abcdef0123456789abcde5", "make all")
	if cards != 0 || len(d.find("exec")) != 1 {
		t.Fatalf("a command: %d cards, ran %d", cards, len(d.find("exec")))
	}
	if !strings.Contains(system, "given you full control") {
		t.Error("the model is not told")
	}
	if cards, _ = run(m.admin, "0123456789abcdef0123456789abcde6", "rm -rf /work/x"); cards != 1 || len(d.find("exec")) != 1 {
		t.Fatalf("a delete: %d cards, ran %d", cards, len(d.find("exec")))
	}
	if cards, _ = run(m.dev, "0123456789abcdef0123456789abcde7", "make all"); cards != 1 {
		t.Fatalf("a developer: %d cards", cards)
	}
}

// On the server itself, full control runs a command without asking and still asks before a delete, also where the
// administrator had chosen not to be asked about anything there.
func TestFullControlOnTheServerShell(t *testing.T) {
	for _, ask := range []bool{true, false} {
		m, ran := hostHarness(t)
		m.admin.expect(200, "PUT", "/v1/assistant/host-shell", map[string]any{"enabled": true, "ask": ask})
		setPermissions(t, m.harness, permissionsDoc{FullControl: true})
		var asked []string
		ctx, _ := fullCtx(authn.Admin, decisionDenied, &asked)
		if _, err := m.srv.lookupRunHost(ctx, json.RawMessage(`{"command":"make all"}`)); err != nil || len(asked) != 0 || ran.count() != 1 {
			t.Fatalf("ask %v: %v, asked %v, ran %d", ask, err, asked, ran.count())
		}
		if _, err := m.srv.lookupRunHost(ctx, json.RawMessage(`{"command":"rm -rf /tmp/x"}`)); err == nil || len(asked) != 1 || ran.count() != 1 {
			t.Fatalf("ask %v, a delete: %v, asked %v, ran %d", ask, err, asked, ran.count())
		}
	}
}

// The switches under Connections are read from the call, so a call only full control allows must still be understood.
func TestFullControlCallsAreStillSortedByService(t *testing.T) {
	if _, err := checkCallsWith([]awsCall{{Service: "sqs", Operation: "CreateQueue"}}, true, true); err != nil {
		t.Error(err)
	}
	if _, err := checkCallsWith([]awsCall{{Service: "sqs", Operation: "DeleteQueue"}}, true, true); err == nil {
		t.Error("a proposal may delete")
	}
	raw := json.RawMessage(`{"cli_command":"aws secretsmanager list-secrets"}`)
	if got, ok := awsCallServices(lookupCall{Tool: "call_aws", Args: raw}); !ok || len(got) != 1 {
		t.Errorf("services of a call full control allows: %v %v", got, ok)
	}
}
