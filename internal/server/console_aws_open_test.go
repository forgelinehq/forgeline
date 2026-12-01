package server

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/forgelinehq/forgeline/internal/authn"
	"github.com/forgelinehq/forgeline/internal/docstore"
)

func TestTargetsOfNamesTheResourcesACommandTouches(t *testing.T) {
	for _, c := range []struct {
		cmd  string
		want []string
	}{
		{"ecs delete-service --cluster web --service api --force", []string{"api", "web"}},
		{"ec2 terminate-instances --instance-ids i-2 i-1", []string{"i-1", "i-2"}},
		{"rds delete-db-instance --db-instance-identifier prod --skip-final-snapshot", []string{"prod"}},
		{"cloudformation delete-stack --stack-name=app", []string{"app"}},
		{"s3api delete-bucket --bucket old", []string{"old"}},
		{"sqs delete-queue --queue-url https://sqs.ap-south-1.amazonaws.com/1/q", []string{"https://sqs.ap-south-1.amazonaws.com/1/q"}},
		{"ec2 describe-regions", nil},
		{"ecs update-service --desired-count 3 --cluster web", []string{"web"}}, // a count is not a resource
		{"lambda delete-function --function-name f --region ap-south-1", []string{"f"}},
	} {
		toks := strings.Fields(c.cmd)
		if got := targetsOf(toks); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", c.cmd, got, c.want)
		}
	}
}

func TestConfirmationAsksForNamesCountOrOperation(t *testing.T) {
	q, want := confirmation("ecs", "delete-service", []string{"api", "web"})
	if want != "api web" || !strings.Contains(q, "type the name of each resource") {
		t.Errorf("names: %q %q", q, want)
	}
	q, want = confirmation("sqs", "delete-queue", []string{"https://sqs.ap-south-1.amazonaws.com/111122223333/orders"})
	if want != "orders" || !strings.HasSuffix(q, ": orders") || !strings.Contains(q, "https://sqs.ap-south-1.amazonaws.com/111122223333/orders.") {
		t.Errorf("an address is confirmed by its last part, and shown in full: %q %q", q, want)
	}
	q, want = confirmation("ec2", "terminate-instances", []string{"a", "b", "c", "d"})
	if want != "4" || !strings.Contains(q, "type how many: 4") {
		t.Errorf("count: %q %q", q, want)
	}
	q, want = confirmation("ec2", "delete-thing", nil)
	if want != "delete-thing" || !strings.Contains(q, "type the operation name") {
		t.Errorf("operation: %q %q", q, want)
	}
	for _, c := range []struct {
		ans, want string
		ok        bool
	}{
		{"api web", "api web", true}, {"web, api", "api web", true}, {"  api   web ", "api web", true},
		{"api", "api web", false}, {"api web extra", "api web", false}, {"API WEB", "api web", false}, {"", "api web", false},
		{"4", "4", true}, {"five", "4", false},
	} {
		if typedRight(c.ans, c.want) != c.ok {
			t.Errorf("typedRight(%q, %q) = %v", c.ans, c.want, !c.ok)
		}
	}
}

// notices lists the notices an administrator would see.
func (m *mcpHarness) notices(t *testing.T) []Notice {
	t.Helper()
	return noticeList(t, m.admin).Notices
}

func TestAnOpenAccountRunsOrdinaryChangesAndAsksForTheNameOnDestruction(t *testing.T) {
	m, st := runbookHarness(t)
	m.admin.createUser("dev2", authn.Developer)
	dev2 := m.login("dev2")
	// What the world looked like when the destructive command ran: the notice has to exist already.
	var noticesWhenRun []Notice
	fail := false
	m.srv.run = func(ctx context.Context, name string, args ...string) ([]byte, string, error) {
		key := strings.Join(args, " ")
		if strings.Contains(key, "delete-") || strings.Contains(key, "terminate-") || strings.Contains(key, "authorize-") {
			docs, _ := m.srv.docs.List(ctx, kindNotice, docstore.ListOptions{})
			noticesWhenRun, _ = docstore.Decode[Notice](docs)
			if fail && strings.Contains(key, "delete-function") {
				return nil, "", errors.New("boom")
			}
		}
		return st.run(ctx, name, args...)
	}
	ordinary := lookupReply("call_aws", map[string]any{"cli_command": "aws ecs update-service --cluster web --service api --desired-count 3"})
	destroy := lookupReply("call_aws", map[string]any{"cli_command": "aws ecs delete-service --cluster web --service api"})

	// Only an administrator opens an account, and only for developers that exist.
	m.dev.expect(403, "PUT", "/v1/assistant/permissions/accounts/primary/open", map[string]any{"open": true})
	m.admin.expect(400, "PUT", "/v1/assistant/permissions/accounts/primary/open", map[string]any{})
	m.admin.expect(400, "PUT", "/v1/assistant/permissions/accounts/primary/open", map[string]any{"open": true, "developers": []string{"view"}})
	m.admin.expect(400, "PUT", "/v1/assistant/permissions/accounts/primary/open", map[string]any{"open": true, "developers": []string{"nobody"}})
	m.admin.expect(404, "PUT", "/v1/assistant/permissions/accounts/nope/open", map[string]any{"open": true})

	// Protected: a developer is refused, and so is an administrator who has not marked it.
	m.ask(m.dev, ordinary)
	if res := m.llm.lastUser(1); !strings.Contains(res, "needs an administrator") || st.count("update-service") != 0 {
		t.Fatalf("protected, developer: %s", res)
	}

	m.admin.expect(200, "PUT", "/v1/assistant/permissions/accounts/primary/open", map[string]any{"open": true, "developers": []string{"dev"}})

	// An ordinary change runs without asking, for an administrator and for the granted developer, and is not announced.
	m.ask(m.admin, ordinary)
	m.ask(m.dev, ordinary)
	if st.count("update-service") != 2 {
		t.Fatalf("ordinary changes: %d runs", st.count("update-service"))
	}
	if n := m.notices(t); len(n) != 0 {
		t.Fatalf("an ordinary change must not raise a notice: %+v", n)
	}
	// A developer who is not granted is told how to proceed.
	m.ask(dev2, ordinary)
	if res := m.llm.lastUser(1); !strings.Contains(res, "you are not granted") || st.count("update-service") != 2 {
		t.Errorf("not granted: %s", res)
	}

	// Worth knowing: it runs, and the administrators are told.
	m.ask(m.dev, lookupReply("call_aws", map[string]any{"cli_command": "aws ec2 authorize-security-group-ingress --group-id sg-1 --protocol tcp --port 22 --cidr 0.0.0.0/0"}))
	n := m.notices(t)
	if st.count("authorize-security-group-ingress") != 1 || len(n) != 1 || n[0].Kind != noticeNotable || n[0].Status != noticeDone || n[0].Who != "dev" || !strings.Contains(n[0].What, "sg-1") || n[0].Account != "Primary connection" || n[0].Region != "ap-south-1" {
		t.Fatalf("notable: %d runs, %+v", st.count("authorize-security-group-ingress"), n)
	}
	if strings.Contains(n[0].What, "0.0.0.0") {
		t.Errorf("only the resource is named, never the whole command: %q", n[0].What)
	}

	// Destructive with nobody to type the name: it does not run.
	m.ask(m.admin, destroy)
	if res := m.llm.lastUser(1); !strings.Contains(res, "nobody is here to type it") || st.count("delete-service") != 0 {
		t.Fatalf("no person: %s", res)
	}
	// With a person: the wrong name stops it, nothing is announced for a change that did not happen...
	s1 := m.streamScript(m.admin, destroy, "ok")
	id := m.waitPending(t)
	m.admin.expect(200, "POST", "/v1/assistant/questions/"+id, map[string]any{"answer": "web"})
	if _, res := answerOf(t, s1); res == nil || !strings.Contains(res["content"].(string), "did not match") || st.count("delete-service") != 0 {
		t.Fatalf("wrong name: %v", res)
	}
	if len(m.notices(t)) != 1 {
		t.Fatalf("a refused change raised a notice: %+v", m.notices(t))
	}
	// ...and the right names run it, with the notice already written when it ran.
	s2 := m.streamScript(m.admin, destroy, "ok")
	id = m.waitPending(t)
	m.admin.expect(200, "POST", "/v1/assistant/questions/"+id, map[string]any{"answer": "api web"})
	answerOf(t, s2)
	n = m.notices(t)
	if st.count("delete-service") != 1 || len(n) != 2 || n[0].Kind != noticeDestructive || n[0].Status != noticeDone || !strings.Contains(n[0].What, "ecs delete-service api web") {
		t.Fatalf("destructive: %d runs, %+v", st.count("delete-service"), n)
	}
	if len(noticesWhenRun) != 2 || noticesWhenRun[0].Status != noticePlanned && noticesWhenRun[1].Status != noticePlanned {
		t.Errorf("the notice must be written before the command runs: %+v", noticesWhenRun)
	}
	// A destructive change that fails is recorded as failed.
	fail = true
	s3 := m.streamScript(m.admin, lookupReply("call_aws", map[string]any{"cli_command": "aws lambda delete-function --function-name f"}), "ok")
	id = m.waitPending(t)
	m.admin.expect(200, "POST", "/v1/assistant/questions/"+id, map[string]any{"answer": "f"})
	answerOf(t, s3)
	if n = m.notices(t); n[0].Status != noticeFailed {
		t.Errorf("a failed change is recorded as failed: %+v", n[0])
	}
	// Many resources: the person types how many.
	s4 := m.streamScript(m.admin, lookupReply("call_aws", map[string]any{"cli_command": "aws ec2 terminate-instances --instance-ids i-1 i-2 i-3 i-4"}), "ok")
	id = m.waitPending(t)
	m.admin.expect(200, "POST", "/v1/assistant/questions/"+id, map[string]any{"answer": "4"})
	answerOf(t, s4)
	if st.count("terminate-instances") != 1 {
		t.Errorf("typing the count did not run it")
	}

	// Access and the record of what happened are not for a developer to run.
	for _, c := range []struct{ cmd, want string }{
		{"aws iam attach-role-policy --role-name r --policy-arn arn:aws:iam::aws:policy/Admin", "propose_aws_change"},
		{"aws cloudtrail stop-logging --name trail", "administrators only"},
	} {
		m.ask(m.dev, lookupReply("call_aws", map[string]any{"cli_command": c.cmd}))
		if res := m.llm.lastUser(1); !strings.Contains(res, c.want) || st.count("attach-role-policy") != 0 || st.count("stop-logging") != 0 {
			t.Errorf("%s: %s", c.cmd, res)
		}
	}
	// An administrator may run an access change: it is worth knowing.
	m.ask(m.admin, lookupReply("call_aws", map[string]any{"cli_command": "aws iam attach-role-policy --role-name r --policy-arn arn:aws:iam::aws:policy/ReadOnlyAccess"}))
	if st.count("attach-role-policy") != 1 || m.notices(t)[0].Kind != noticeNotable {
		t.Errorf("an administrator's access change: %d runs, %+v", st.count("attach-role-policy"), m.notices(t)[0])
	}

	// A rule an administrator wrote to forbid it still holds on an open account.
	m.admin2.expect(201, "POST", "/v1/assistant/permissions/rules", map[string]any{"scope": "org", "effect": "deny", "pattern": "aws ecs update-service *"})
	m.ask(m.admin, ordinary)
	if res := m.llm.lastUser(1); !strings.Contains(res, "denies") || st.count("update-service") != 2 {
		t.Errorf("an organisation deny: %s", res)
	}

	// Protected again: the granted developer is back to a proposal.
	m.admin.expect(200, "PUT", "/v1/assistant/permissions/accounts/primary/open", map[string]any{"open": false})
	before := st.count("authorize-security-group-ingress")
	m.ask(m.dev, lookupReply("call_aws", map[string]any{"cli_command": "aws ec2 authorize-security-group-ingress --group-id sg-2 --protocol tcp --port 22 --cidr 10.0.0.0/8"}))
	if res := m.llm.lastUser(1); !strings.Contains(res, "needs an administrator") || st.count("authorize-security-group-ingress") != before {
		t.Errorf("closed again: %s", res)
	}
	// The permissions page tells who is granted.
	m.admin.expect(200, "PUT", "/v1/assistant/permissions/accounts/primary/open", map[string]any{"open": true, "developers": []string{"dev", "dev"}})
	var pm struct {
		Accounts []permAccountJSON `json:"accounts"`
	}
	json.Unmarshal(m.admin.expect(200, "GET", "/v1/assistant/permissions", nil), &pm)
	if len(pm.Accounts) == 0 || !pm.Accounts[0].Open || !slices.Equal(pm.Accounts[0].Developers, []string{"dev"}) {
		t.Errorf("accounts: %+v", pm.Accounts)
	}
	if aud := string(m.admin.expect(200, "GET", "/v1/audit?limit=100", nil)); !strings.Contains(aud, "assistant.permission.account.open") || !strings.Contains(aud, "open account, destructive") || !strings.Contains(aud, "open account, ordinary") {
		t.Errorf("the audit log lacks the opening or the changes")
	}
}

// Autopilot answers for a card, never for the name.
func TestAutopilotNeverTypesTheName(t *testing.T) {
	m, st := runbookHarness(t)
	m.admin.expect(200, "PUT", "/v1/assistant/permissions/accounts/primary/open", map[string]any{"open": true})
	if asker := askerFrom(context.Background()); asker != nil {
		t.Fatal("there is no person to type a name outside a chat")
	}
	m.ask(m.admin, lookupReply("call_aws", map[string]any{"cli_command": "aws ecs delete-service --cluster web --service api"}))
	if st.count("delete-service") != 0 {
		t.Fatal("a destructive change ran without a name typed")
	}
}

// An agent never changes an open account, and a change that cannot be announced does not run.
func TestOpenAccountRefusesAnAgentAndAChangeItCannotAnnounce(t *testing.T) {
	m, _ := runbookHarness(t)
	m.admin.expect(200, "PUT", "/v1/assistant/permissions/accounts/primary/open", map[string]any{"open": true, "developers": []string{"dev"}})
	ada := Principal{Name: "ada", UserID: "ada", Role: authn.Admin}
	ctx := context.WithValue(t.Context(), principalKey{}, ada)
	args := []string{"ecs", "update-service", "--cluster", "web"}

	if done, err := m.srv.permitChange(ctx, "", args, "ap-south-1"); err != nil || done == nil {
		t.Fatalf("an administrator in a chat: %v", err)
	}
	agent := context.WithValue(ctx, agentScopeKey{}, &agentScope{label: "a@1"})
	if _, err := m.srv.permitChange(agent, "", args, "ap-south-1"); err == nil || !strings.Contains(err.Error(), "an agent cannot change anything") {
		t.Fatalf("an agent must be refused: %v", err)
	}

	broken := &Server{docs: failingPuts{m.srv.docs}, log: m.srv.log, vault: m.srv.vault}
	notable := []string{"ec2", "authorize-security-group-ingress", "--group-id", "sg-1", "--cidr", "0.0.0.0/0"}
	if _, err := broken.permitChange(ctx, "", notable, "ap-south-1"); err == nil || !strings.Contains(err.Error(), "not run") {
		t.Fatalf("a change that cannot be announced must not run: %v", err)
	}
}

// With the AWS MCP Server on, call_aws still reaches the primary account for whoever may change it that way.
func TestCLIOnPrimaryFollowsWhoMayChangeAnOpenAccount(t *testing.T) {
	m, _ := runbookHarness(t)
	m.admin.expect(200, "PUT", "/v1/assistant/permissions/accounts/primary/open", map[string]any{"open": true, "developers": []string{"dev"}})
	for _, c := range []struct {
		who  string
		id   string
		role authn.Role
		want bool
	}{{"admin", "ada", authn.Admin, true}, {"granted developer", "dev", authn.Developer, true}, {"other developer", "dev2", authn.Developer, false}, {"viewer", "view", authn.Viewer, false}} {
		ctx := context.WithValue(t.Context(), principalKey{}, Principal{UserID: c.id, Role: c.role})
		if got := m.srv.cliOnPrimary(ctx, c.role); got != c.want {
			t.Errorf("%s: %v, want %v", c.who, got, c.want)
		}
	}
	agent := context.WithValue(context.WithValue(t.Context(), principalKey{}, Principal{UserID: "dev", Role: authn.Developer}), agentScopeKey{}, &agentScope{})
	if m.srv.cliOnPrimary(agent, authn.Developer) {
		t.Error("an agent has no CLI on an open account")
	}
	m.admin.expect(200, "PUT", "/v1/assistant/permissions/accounts/primary/open", map[string]any{"open": false})
	ctx := context.WithValue(t.Context(), principalKey{}, Principal{UserID: "dev", Role: authn.Developer})
	if m.srv.cliOnPrimary(ctx, authn.Developer) {
		t.Error("protected again, a developer has no CLI on the primary account")
	}
}
