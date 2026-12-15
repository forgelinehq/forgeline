package server

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/forgelinehq/forgeline/internal/authn"
)

// The service map gives the names that belong together and the digest that runs, not the tag.
func TestServiceMapShowsWhatRunsAndWhetherTheTagMovedOn(t *testing.T) {
	m := newMCPHarness(t)
	m.turnOn()
	const ecr = "123456789012.dkr.ecr.ap-south-1.amazonaws.com/"
	var calls []string
	var callMu sync.Mutex
	m.srv.run = func(_ context.Context, name string, args ...string) ([]byte, string, error) {
		j := strings.Join(args, " ")
		callMu.Lock()
		calls = append(calls, j)
		callMu.Unlock()
		switch {
		case strings.Contains(j, "ecs list-clusters"):
			return []byte(`{"clusterArns":["arn:aws:ecs:ap-south-1:1:cluster/Snap-prod-1","arn:aws:ecs:ap-south-1:1:cluster/cluster-bpprod"]}`), "", nil
		case strings.Contains(j, "ecs list-services --cluster Snap-prod-1"):
			return []byte(`{"serviceArns":["arn:aws:ecs:ap-south-1:1:service/Snap-prod-1/submission-prod","arn:aws:ecs:ap-south-1:1:service/Snap-prod-1/vib-prod"]}`), "", nil
		case strings.Contains(j, "ecs list-services --cluster cluster-bpprod"):
			return []byte(`{"serviceArns":["arn:aws:ecs:ap-south-1:1:service/cluster-bpprod/portal-bpprod"]}`), "", nil
		case strings.Contains(j, "ecs describe-services --cluster Snap-prod-1"):
			return []byte(`{"services":[{"serviceName":"submission-prod","status":"ACTIVE","desiredCount":2,"runningCount":2,"taskDefinition":"arn:aws:ecs:ap-south-1:1:task-definition/submission-prod:41"},
				{"serviceName":"vib-prod","status":"ACTIVE","desiredCount":1,"runningCount":0,"taskDefinition":"arn:aws:ecs:ap-south-1:1:task-definition/vib-prod:7"}]}`), "", nil
		case strings.Contains(j, "ecs describe-services --cluster cluster-bpprod"):
			return []byte(`{"services":[{"serviceName":"portal-bpprod","status":"ACTIVE","desiredCount":1,"runningCount":1,"taskDefinition":"arn:aws:ecs:ap-south-1:1:task-definition/portal-bpprod:3"}]}`), "", nil
		case strings.Contains(j, "ecs list-tasks") && strings.Contains(j, "submission-prod"):
			return []byte(`{"taskArns":["arn:t1","arn:t2"]}`), "", nil
		case strings.Contains(j, "ecs list-tasks") && strings.Contains(j, "portal-bpprod"):
			return []byte(`{"taskArns":["arn:t3"]}`), "", nil
		case strings.Contains(j, "ecs describe-tasks") && strings.Contains(j, "arn:t1"):
			return []byte(`{"tasks":[{"containers":[{"name":"app","image":"` + ecr + `submission-prod:latest","imageDigest":"sha256:aaaaaaaaaaaaaaaaaaaaaaaa"}]},
				{"containers":[{"name":"app","image":"` + ecr + `submission-prod:latest","imageDigest":"sha256:aaaaaaaaaaaaaaaaaaaaaaaa"}]}]}`), "", nil
		case strings.Contains(j, "ecs describe-tasks") && strings.Contains(j, "arn:t3"):
			return []byte(`{"tasks":[{"containers":[{"name":"web","image":"` + ecr + `portal-bpprod:v3","imageDigest":"sha256:cccccccccccccccccccc"}]}]}`), "", nil
		case strings.Contains(j, "ecs describe-task-definition") && strings.Contains(j, "vib-prod:7"):
			return []byte(`{"taskDefinition":{"containerDefinitions":[{"name":"api","image":"` + ecr + `vib-prod:stable"}]}}`), "", nil
		case strings.Contains(j, "ecr describe-images") && strings.Contains(j, "submission-prod"):
			return []byte(`{"imageDetails":[{"imageDigest":"sha256:bbbbbbbbbbbbbbbbbbbbbbbb","imagePushedAt":1796000000.0}]}`), "", nil
		case strings.Contains(j, "ecr describe-images") && strings.Contains(j, "portal-bpprod"):
			return []byte(`{"imageDetails":[{"imageDigest":"sha256:cccccccccccccccccccc","imagePushedAt":"2026-11-02T10:00:00+05:30"}]}`), "", nil
		}
		return []byte(`{"Account":"111122223333","Arn":"arn:aws:sts::111122223333:assumed-role/A/x","UserId":"x"}`), "", nil
	}
	viewer := Principal{Name: "view", Role: authn.Viewer}
	vctx := context.WithValue(context.Background(), principalKey{}, viewer)
	out, err := m.srv.runLookup(vctx, viewer, lookupCall{Tool: "service_map", Args: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"3 services in 2 clusters",
		"cluster Snap-prod-1", "cluster cluster-bpprod",
		"service submission-prod: active, 2 of 2 running, task definition submission-prod:41",
		"container app: repository submission-prod, tag latest, running digest aaaaaaaaaaaa (2 tasks)",
		`the tag "latest" points to bbbbbbbbbbbb now (pushed 2026-`, "a DIFFERENT digest from the one that runs", "check before calling it stale",
		"service vib-prod: active, 0 of 1 running", "repository vib-prod, tag stable", "nothing is running; the images are from its task definition",
		"container web: repository portal-bpprod, tag v3, running digest cccccccccccc (1 tasks)", "the same image",
		"report on the digest",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the map lacks %q:\n%s", want, out)
		}
	}
	// A name narrows it before the expensive calls: only that cluster's service is read in depth.
	calls = nil
	out, err = m.srv.runLookup(vctx, viewer, lookupCall{Tool: "service_map", Args: json.RawMessage(`{"name":"PORTAL"}`)})
	if err != nil || !strings.Contains(out, "1 services in 1 clusters") || strings.Contains(out, "submission-prod") {
		t.Errorf("name filter: %v\n%s", err, out)
	}
	for _, c := range calls {
		if strings.Contains(c, "submission-prod") && strings.Contains(c, "list-tasks") {
			t.Errorf("a service outside the filter was read in depth: %s", c)
		}
	}
}

// Turned off for the AI, the service map says so and asks AWS nothing about services.
func TestServiceMapObeysTheAccessSwitch(t *testing.T) {
	m := newMCPHarness(t)
	m.turnOn()
	var asked bool
	m.srv.run = func(_ context.Context, name string, args ...string) ([]byte, string, error) {
		if strings.Contains(strings.Join(args, " "), "ecs ") {
			asked = true
		}
		return []byte(`{"Account":"111122223333","Arn":"arn:aws:sts::111122223333:assumed-role/A/x","UserId":"x"}`), "", nil
	}
	m.admin.expect(200, "PUT", "/v1/integrations/aws/services", map[string]any{"off": []string{awsSwitchForInventory("ecs")}})
	if _, err := m.srv.lookupServiceMap(context.Background(), json.RawMessage(`{}`)); err == nil || asked {
		t.Errorf("turned off: err %v, asked AWS %v", err, asked)
	}
}

func TestImageParts(t *testing.T) {
	for _, c := range []struct{ in, host, repo, tag, digest string }{
		{"123.dkr.ecr.ap-south-1.amazonaws.com/team/app:v1", "123.dkr.ecr.ap-south-1.amazonaws.com", "team/app", "v1", ""},
		{"123.dkr.ecr.ap-south-1.amazonaws.com/app@sha256:ab", "123.dkr.ecr.ap-south-1.amazonaws.com", "app", "", "sha256:ab"},
		{"datadog/agent:7", "", "datadog/agent", "7", ""},
		{"nginx", "", "nginx", "", ""},
		{"localhost:5000/x:t", "localhost:5000", "x", "t", ""},
	} {
		h, r, tg, d := imageParts(c.in)
		if h != c.host || r != c.repo || tg != c.tag || d != c.digest {
			t.Errorf("%s: %q %q %q %q", c.in, h, r, tg, d)
		}
	}
}

// A name finds a service in a cluster past the unfiltered cap, and a repository name finds the services that run it.
func TestServiceMapNameReachesEveryClusterAndRepository(t *testing.T) {
	m := newMCPHarness(t)
	m.turnOn()
	var arns []string
	for i := 0; i < 25; i++ {
		arns = append(arns, fmt.Sprintf(`"arn:aws:ecs:ap-south-1:1:cluster/c%02d"`, i))
	}
	m.srv.run = func(_ context.Context, name string, args ...string) ([]byte, string, error) {
		j := strings.Join(args, " ")
		switch {
		case strings.Contains(j, "ecs list-clusters"):
			return []byte(`{"clusterArns":[` + strings.Join(arns, ",") + `]}`), "", nil
		case strings.Contains(j, "ecs list-services --cluster c23"):
			return []byte(`{"serviceArns":["arn:aws:ecs:ap-south-1:1:service/c23/payments-prod"]}`), "", nil
		case strings.Contains(j, "ecs list-services"):
			return []byte(`{"serviceArns":[]}`), "", nil
		case strings.Contains(j, "ecs describe-services --cluster c23"):
			return []byte(`{"services":[{"serviceName":"payments-prod","status":"ACTIVE","desiredCount":1,"runningCount":0,"taskDefinition":"arn:aws:ecs:ap-south-1:1:task-definition/payments-prod:2"}]}`), "", nil
		case strings.Contains(j, "ecs describe-task-definition"):
			return []byte(`{"taskDefinition":{"containerDefinitions":[{"name":"api","image":"1.dkr.ecr.ap-south-1.amazonaws.com/ledger-api:v9"}]}}`), "", nil
		}
		return []byte(`{"Account":"111122223333","Arn":"arn:aws:sts::111122223333:assumed-role/A/x","UserId":"x"}`), "", nil
	}
	call := func(args string) string {
		out, err := m.srv.lookupServiceMap(context.Background(), json.RawMessage(args))
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if out := call(`{}`); !strings.Contains(out, "The first 20 of 25 clusters") || strings.Contains(out, "payments-prod") {
		t.Errorf("unfiltered: the cap is not said, or the 24th cluster was read:\n%s", out)
	}
	if out := call(`{"name":"payments"}`); !strings.Contains(out, "service payments-prod") || strings.Contains(out, "first 20 of 25") {
		t.Errorf("a name did not reach the 24th cluster:\n%s", out)
	}
	if out := call(`{"name":"ledger-api"}`); !strings.Contains(out, "service payments-prod") || !strings.Contains(out, "repository ledger-api") {
		t.Errorf("a repository name did not find its service:\n%s", out)
	}
	if out := call(`{"name":"nothing-like-this"}`); !strings.Contains(out, "No ECS services matched") {
		t.Errorf("an unknown name: %s", out)
	}
}
