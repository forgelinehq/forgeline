package server

import (
	"context"
	"encoding/json"
	"github.com/forgelinehq/forgeline/internal/authn"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestParseAWSCommandAllowsReadsAndRefusesEverythingElse(t *testing.T) {
	ok := map[string]string{
		"aws ecs list-clusters":                                           "ecs list-clusters",
		"ecs describe-services --cluster payments --services web":         "ecs describe-services --cluster payments --services web",
		`aws ec2 describe-instances --filters "Name=tag:Env,Values=prod"`: "ec2 describe-instances --filters Name=tag:Env,Values=prod",
		"aws sts get-caller-identity":                                     "sts get-caller-identity",
		"aws ecs list-tasks --cluster c --query taskArns":                 "ecs list-tasks --cluster c --query taskArns",
	}
	for in, want := range ok {
		got, _, err := parseAWSCommand(in)
		if err != nil || strings.Join(got, " ") != want {
			t.Errorf("%q -> %v, %v; want %q", in, got, err, want)
		}
	}
	if _, region, err := parseAWSCommand("aws ecs list-clusters --region eu-west-1"); err != nil || region != "eu-west-1" {
		t.Errorf("region = %q, %v", region, err)
	}
	refused := []string{
		"", "aws", "aws ecs", "aws --profile x ecs list-clusters",
		"aws ec2 run-instances --image-id ami-1",         // not a read
		"aws ec2 terminate-instances --instance-ids i-1", // not a read
		"aws iam create-user --user-name x",
		"aws s3 ls", "aws s3api get-object --bucket b --key k out", // blocked service / data
		"aws secretsmanager get-secret-value --secret-id x",
		"aws ssm get-parameter --name /x --with-decryption",
		"aws ssm get-parameters-by-path --path /x",
		"aws kms decrypt --key-id k", "aws kms list-keys", "aws secretsmanager list-secrets", "aws sts get-access-key-info --access-key-id AKIA1", "aws sso list-accounts --access-token x",
		"aws sts get-session-token", "aws sts assume-role --role-arn r --role-session-name s",
		"aws ecr get-login-password", "aws ecr get-authorization-token",
		"aws lambda get-function --function-name f", "aws logs get-log-events --log-group-name g --log-stream-name s",
		"aws ec2 get-password-data --instance-id i-1", "aws ec2 get-console-output --instance-id i-1",
		"aws ecs list-clusters --endpoint-url http://evil.example.com",
		"aws ecs list-clusters --profile other",
		"aws ecs list-clusters --output text", "aws ecs list-clusters --debug",
		"aws ecs list-clusters --cli-input-json file:///etc/passwd",
		"aws ecs describe-services --cluster file:///etc/passwd",
		"aws ecs describe-services --cluster=http://169.254.169.254/",
		"aws ecs list-clusters | cat", "aws ecs list-clusters; aws ecs list-services", "aws ecs list-clusters $(id)",
		"aws ecs list-clusters `id`", "aws ecs list-clusters > /tmp/x", "aws ecs list-clusters\naws ec2 describe-instances",
		"aws ecs list-clusters --region 'x y'", "aws ecs list-clusters --region",
		"aws configure list", "aws sso get-role-credentials --role-name r", "aws ecs list-clusters 'unclosed",
		"aws " + strings.Repeat("a", maxAWSCommand),
	}
	for _, in := range refused {
		if got, _, err := parseAWSCommand(in); err == nil {
			t.Errorf("%q was accepted as %v", in, got)
		}
	}
}

// A queue is named by its address: --queue-url may hold one of SQS's own, and nothing else may hold any address.
func TestOnlyAQueuesOwnAddressMayBeGiven(t *testing.T) {
	url := "https://sqs.ap-south-1.amazonaws.com/123456789012/orders"
	for _, in := range []string{
		"aws sqs get-queue-attributes --queue-url " + url + " --attribute-names All",
		"aws sqs delete-queue --queue-url=" + url,
		"aws sqs send-message --queue-url https://sqs.us-gov-west-1.amazonaws.com/123456789012/orders.fifo --message-body hello",
	} {
		if _, _, _, err := parseAWSCall(in); err != nil {
			t.Errorf("%q was refused: %v", in, err)
		}
	}
	for _, other := range []string{
		"http://sqs.ap-south-1.amazonaws.com/123456789012/orders", "https://evil.example.com/123456789012/orders",
		"https://sqs.ap-south-1.amazonaws.com.evil.example.com/123456789012/orders", "https://evil.example.com/?u=" + url,
		url + "?x=1", url + "/more", "https://sqs.ap-south-1.amazonaws.com/orders", "https://sqs.ap-south-1.amazonaws.com@evil.example.com/123456789012/orders",
		"file:///etc/passwd",
	} {
		for _, in := range []string{"aws sqs delete-queue --queue-url " + other, "aws sqs delete-queue --queue-url=" + other} {
			if _, _, _, err := parseAWSCall(in); err == nil {
				t.Errorf("%q was accepted", in)
			}
		}
	}
	for _, in := range []string{
		"aws sqs send-message --queue-url " + url + " --message-body " + url, // an address anywhere else
		"aws sqs send-message --queue-url " + url + " " + url,
		"aws sqs delete-queue --queue-name " + url,
		"aws ecs delete-cluster --queue-url " + url,
		"aws sqs delete-queue " + url,
	} {
		if _, _, _, err := parseAWSCall(in); err == nil {
			t.Errorf("%q was accepted", in)
		}
	}
}

// A command that could only fail is refused before anyone is asked, with the way that works.
func TestAFunctionsCodeIsRefusedWithTheWayThatWorks(t *testing.T) {
	for _, in := range []string{
		"aws lambda create-function --function-name f --zip-file UEsDBBQ",
		"aws lambda update-function-code --function-name f --zip-file=UEsDBBQ",
		"aws lambda create-function --function-name f --code ZipFile=UEsDBBQ",
		"aws lambda create-function --function-name f --code=ZipFile=UEsDBBQ",
	} {
		if _, _, _, err := parseAWSCall(in); err == nil || !strings.Contains(err.Error(), "cloudformation create-stack") {
			t.Errorf("%q: %v", in, err)
		}
	}
	for _, in := range []string{
		"aws lambda create-function --function-name f --code S3Bucket=b,S3Key=k",
		`aws cloudformation create-stack --stack-name s --template-body '{"Resources":{"F":{"Properties":{"Code":{"ZipFile":"x"}}}}}'`,
		"aws s3api head-bucket --bucket b",
		"aws ec2 create-tags --resources i-1 --tags Key=ZipFile=yes", // another service's own value
	} {
		if _, _, _, err := parseAWSCall(in); err != nil {
			t.Errorf("%q was refused: %v", in, err)
		}
	}
	if _, _, change, err := parseAWSCall("aws s3api head-bucket --bucket b"); err != nil || change {
		t.Errorf("head-bucket is a read: change %v, %v", change, err)
	}
	if _, _, change, err := parseAWSCall("aws s3api head-bucket-and-delete --bucket b"); err != nil || !change {
		t.Errorf("only head-bucket itself: change %v, %v", change, err)
	}
}

func TestAssistantCallAWSRunsAReadWithTheConsoleConnection(t *testing.T) {
	llm := newScriptedLLM(t, "", "There is one cluster, payments.")
	h, admin, dev, _ := assistantHarness(t, llm, "x")
	var mu sync.Mutex
	var seen [][]string
	// Only AWS commands count: the setup text asks Docker about the host, which is not an AWS call.
	calls := func() [][]string {
		mu.Lock()
		defer mu.Unlock()
		var out [][]string
		for _, c := range seen {
			if c[0] == "aws" {
				out = append(out, c)
			}
		}
		return out
	}
	reset := func() { mu.Lock(); seen = nil; mu.Unlock() }
	h.srv.run = func(_ context.Context, name string, args ...string) ([]byte, string, error) {
		mu.Lock()
		seen = append(seen, append([]string{name}, args...))
		mu.Unlock()
		return []byte(`{"clusterArns":["arn:aws:ecs:ap-south-1:111122223333:cluster/payments"]}`), "", nil
	}
	ask := func(c *browser, reply string) ChatReply {
		llm.mu.Lock()
		llm.replies, llm.reqs = []string{reply, "done"}, nil
		llm.mu.Unlock()
		var r ChatReply
		json.Unmarshal(c.expect(200, "POST", "/v1/assistant/chat", map[string]any{"message": "what clusters?"}), &r)
		return r
	}

	// Not connected: the model is told, nothing runs.
	ask(admin, lookupReply("call_aws", map[string]string{"cli_command": "aws ecs list-clusters"}))
	if !strings.Contains(llm.lastUser(1), "AWS is not connected") || len(calls()) != 0 {
		t.Fatalf("not-connected result = %s (calls %v)", llm.lastUser(1), calls())
	}

	admin.expect(200, "PUT", "/v1/integrations/aws", map[string]any{"enabled": true, "profile": "dev", "region": "ap-south-1"})
	reset()
	r := ask(admin, lookupReply("call_aws", map[string]string{"cli_command": "aws ecs list-clusters --region eu-west-1"}))
	if len(r.Lookups) != 1 || !strings.Contains(llm.lastUser(1), "cluster/payments") {
		t.Fatalf("result = %s", llm.lastUser(1))
	}
	if len(calls()) != 1 {
		t.Fatalf("calls = %v", calls())
	}
	line := strings.Join(calls()[0], " ")
	if !strings.HasPrefix(line, "aws ") || !strings.Contains(line, "--profile dev") || strings.Count(line, "--region") != 1 || !strings.Contains(line, "--region eu-west-1") || !strings.HasSuffix(line, "--output json") {
		t.Errorf("command line = %q", line)
	}

	// A change to a protected account (the default) never reaches the CLI, and the model is told why.
	reset()
	ask(admin, lookupReply("call_aws", map[string]string{"cli_command": "aws ecs delete-cluster --cluster payments"}))
	if len(calls()) != 0 || !strings.Contains(llm.lastUser(1), "this account is protected") {
		t.Errorf("a write reached the CLI: %v / %s", calls(), llm.lastUser(1))
	}

	// Developers may use it (design note 051, decision 3), so a workflow running as a developer can; viewers may not,
	// and their prompt does not offer it.
	reset()
	ask(dev, lookupReply("call_aws", map[string]string{"cli_command": "aws ecs list-clusters"}))
	if len(calls()) != 1 {
		t.Errorf("a developer could not run call_aws: %v / %s", calls(), llm.lastUser(1))
	}
	viewer := Principal{Name: "vera", Role: authn.Viewer}
	reset()
	if _, err := h.srv.runLookup(context.WithValue(context.Background(), principalKey{}, viewer), viewer, lookupCall{Tool: "call_aws", Args: json.RawMessage(`{"cli_command":"aws ecs list-clusters"}`)}); err == nil || len(calls()) != 0 {
		t.Errorf("a viewer ran call_aws: %v / %v", calls(), err)
	}
	if help := h.srv.lookupHelp(context.Background(), authn.Viewer); strings.Contains(help, "call_aws") {
		t.Error("a viewer is offered call_aws")
	}

	// The audit log records the command that was run.
	if a := string(admin.expect(200, "GET", "/v1/audit", nil)); !strings.Contains(a, "call_aws: aws ecs list-clusters --region eu-west-1") {
		t.Errorf("command not audited: %s", a)
	}
}

func TestAShortenedOptionAndAFileWordAreRefused(t *testing.T) {
	dir := t.TempDir()
	for _, in := range []string{
		"aws ecs list-clusters --prof other", "aws ecs list-clusters --pro=other", "aws ecs list-clusters --endpoint-u x",
		"aws ecs list-clusters --cli-input-j x", "aws ecs list-clusters --reg eu-west-1", "aws ecs list-clusters --no-verify",
		"aws apigateway get-sdk --rest-api-id a --stage-name s --sdk-type t " + dir + "/key",
		"aws apigateway get-sdk --rest-api-id a ../key", "aws apigateway get-sdk --rest-api-id a x/../../key",
		"aws apigateway get-sdk --rest-api-id a ~/key",
	} {
		if args, _, _, err := parseAWSCall(in); err == nil {
			t.Errorf("%s was accepted: %v", in, args)
		}
	}
	for _, in := range []string{
		"aws logs describe-log-streams --log-group-name /aws/lambda/forgeline-no-such-folder",
		"aws iam list-users --path-prefix=/",
		"aws ec2 describe-instances --instance-ids i-1 i-2 --no-paginate",
		"aws ecs list-clusters --region eu-west-1",
	} {
		if _, _, _, err := parseAWSCall(in); err != nil {
			t.Errorf("%s: %v", in, err)
		}
	}
}

func TestTheAWSCommandRunsInADirectoryOfItsOwn(t *testing.T) {
	bin := t.TempDir()
	// A stand-in for the command line that says where it runs, and writes a file there.
	if err := os.WriteFile(filepath.Join(bin, "aws"), []byte("#!/bin/sh\npwd\necho x > made-here\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	out, errText, err := execRunner(t.Context(), "aws", "x")
	if err != nil {
		t.Fatal(err, errText)
	}
	dir := strings.TrimSpace(string(out))
	here, _ := os.Getwd()
	if dir == here || !strings.Contains(dir, "forgeline-aws-") {
		t.Errorf("ran in %s", dir)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("%s was left behind", dir)
	}
}

// Reading the next page of findings needs the page token in the command, and those tokens are over a thousand
// characters: a limit that refused them left the assistant unable to read past the first page.
func TestAPageTokenFitsInACommand(t *testing.T) {
	token := strings.Repeat("eyJuZXh0IjoiYWJjIn0+/", 80) + "=="
	cmd := "aws ecr describe-image-scan-findings --repository-name submission-prod --image-id imageDigest=sha256:0123 --next-token " + token
	if len(cmd) < 1500 {
		t.Fatalf("test command is only %d characters", len(cmd))
	}
	if args, _, err := parseAWSCommand(cmd); err != nil {
		t.Fatalf("a page token was refused: %v (%v)", err, args)
	}
}
