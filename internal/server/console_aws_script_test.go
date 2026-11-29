package server

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func call(service, operation, params string) awsCall {
	return awsCall{Service: service, Operation: operation, Params: json.RawMessage(params)}
}

func TestCheckCallsReadsOnly(t *testing.T) {
	good := []awsCall{call("ec2", "DescribeInstances", `{"Filters": []}`), call("ecs", "ListClusters", ""), call("sts", "GetCallerIdentity", "null"), {Service: "ecs", Operation: "ListClusters", Region: "ap-south-1"}}
	calls, err := checkCalls(good, false)
	if err != nil || len(calls) != 4 || calls[0].Args != `{"Filters":[]}` || calls[1].Args != "" || calls[3].Region != "ap-south-1" {
		t.Fatalf("calls = %+v, %v", calls, err)
	}
	many := make([]awsCall, maxScriptCalls+1)
	for i := range many {
		many[i] = call("ecs", "ListClusters", "")
	}
	bad := map[string][]awsCall{
		"none": {}, "too many": many,
		"write": {call("ec2", "TerminateInstances", "")}, "write ecs": {call("ecs", "UpdateService", "")},
		"a write after a read": {call("ecs", "ListClusters", ""), call("ecs", "UpdateService", "")},
		"secret":               {call("secretsmanager", "ListSecrets", "")}, "secret value": {call("ssm", "GetParameter", "")},
		"s3 data": {call("s3", "GetObject", "")}, "sts session": {call("sts", "GetSessionToken", "")}, "sts other": {call("sts", "GetAccessKeyInfo", "")},
		"upper service": {call("ECS", "ListClusters", "")}, "snake operation": {call("ecs", "list_clusters", "")},
		"a service with a space": {call("ecs x", "ListClusters", "")}, "code as an operation": {call("ecs", "ListClusters')", "")},
		"bad region":    {{Service: "ecs", Operation: "ListClusters", Region: "x y"}},
		"params a list": {call("ecs", "ListClusters", `[1]`)}, "params not json": {call("ecs", "ListClusters", `{"a":`)},
		"params too long": {call("ecs", "ListClusters", `{"a":"`+strings.Repeat("x", maxScriptParams)+`"}`)},
	}
	for name, asked := range bad {
		if _, err := checkCalls(asked, false); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestCheckCallsForProposedChanges(t *testing.T) {
	update := call("ecs", "UpdateService", `{"cluster": "payments", "desiredCount": 2}`)
	if calls, err := checkCalls([]awsCall{call("ecs", "DescribeServices", ""), update}, true); err != nil || len(calls) != 2 {
		t.Fatalf("calls = %+v, %v", calls, err)
	}
	if _, err := checkCalls([]awsCall{call("ecs", "ListClusters", "")}, true); err == nil {
		t.Error("reads alone were accepted as a change")
	}
	for name, op := range map[string][2]string{
		"delete": {"ecs", "DeleteCluster"}, "terminate": {"ec2", "TerminateInstances"}, "deregister": {"ecs", "DeregisterTaskDefinition"},
		"iam": {"iam", "CreateUser"}, "iam policy": {"iam", "PutRolePolicy"}, "organizations": {"organizations", "CreateAccount"},
		"cloudtrail": {"cloudtrail", "StopLogging"}, "kms": {"kms", "CreateKey"}, "secrets": {"secretsmanager", "PutSecretValue"},
		"s3 object": {"s3", "PutObject"}, "a delete in another spelling": {"ecs", "delete_cluster"}, "a lower-case delete": {"ecs", "deleteCluster"}, "token": {"ecr", "GetAuthorizationToken"}, "ssm": {"ssm", "SendCommand"}, "assume": {"sts", "AssumeRole"},
	} {
		if _, err := checkCalls([]awsCall{update, call(op[0], op[1], "")}, true); err == nil {
			t.Errorf("%s change was accepted", name)
		}
	}
}

func TestACallThatNamesNoRegionGoesToTheAccounts(t *testing.T) {
	calls, code, err := inRegion([]scriptCall{{Service: "ecs", Operation: "ListClusters"}, {Service: "ecs", Operation: "ListClusters", Region: "eu-west-1"}}, "ap-south-1", false)
	if err != nil || calls[0].Region != "ap-south-1" || calls[1].Region != "eu-west-1" {
		t.Fatalf("calls = %+v, %v", calls, err)
	}
	if got := callsIn(code); got[0].Region != "ap-south-1" || got[1].Region != "eu-west-1" {
		t.Errorf("script calls = %+v", got)
	}
}

// The script is run by a real Python, with a stand-in for call_boto3: what arrives is exactly what was listed, even
// when the text of a parameter looks like code.
func TestTheWrittenScriptMakesExactlyTheListedCalls(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 is not installed")
	}
	nasty := "\"\"\")\nimport os\n# ' \\ \\\" ${x} {0} é 日本 \u2028 😀 </b> \\u0041"
	params, _ := json.Marshal(map[string]any{"cluster": nasty, "n": 12345678901234567, "deep": []any{true, nil, 1.5}})
	run := func(write bool, calls ...awsCall) []map[string]any {
		t.Helper()
		_, code, err := callsScript(calls, write)
		if err != nil {
			t.Fatal(err)
		}
		// call_boto3 prints what it was given; one called "Fail" raises.
		program := "import asyncio, json, textwrap\nseen = []\nasync def call_boto3(**kw):\n    seen.append(kw)\n    if kw['operation_name'].endswith('Fail'):\n        raise ValueError('no')\n    return {'ok': True}\n" +
			"code = open('script.py', encoding='utf-8').read()\nlines = code.rstrip().split('\\n')\nsrc = 'async def main():\\n' + textwrap.indent('\\n'.join(lines[:-1]), '    ') + '\\n    return result\\n'\nexec(src)\n" +
			"try:\n    result = asyncio.run(main())\nexcept Exception as e:\n    result = 'raised ' + str(e)\nprint(json.dumps([{'seen': seen, 'result': result}]))\n"
		dir := t.TempDir()
		os.WriteFile(filepath.Join(dir, "script.py"), []byte(code), 0o600)
		os.WriteFile(filepath.Join(dir, "run.py"), []byte(program), 0o600)
		cmd := exec.Command(python, "-I", "run.py")
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		var got []map[string]any
		if err != nil || json.Unmarshal(out, &got) != nil {
			t.Fatalf("%v: %s\n%s", err, out, code)
		}
		return got
	}
	got := run(false, awsCall{Service: "ecs", Operation: "ListFail"}, awsCall{Service: "ecs", Operation: "DescribeClusters", Region: "eu-west-1", Params: params})
	seen := got[0]["seen"].([]any)
	if len(seen) != 2 {
		t.Fatalf("calls made: %v", seen)
	}
	second := seen[1].(map[string]any)
	p := second["params"].(map[string]any)
	if p["cluster"] != nasty || second["region_name"] != "eu-west-1" || second["service_name"] != "ecs" || len(second) != 4 {
		t.Errorf("arrived as %#v", second)
	}
	if first := seen[0].(map[string]any); first["region_name"] != nil || len(first["params"].(map[string]any)) != 0 {
		t.Errorf("first call: %#v", first)
	}
	// A read that fails is reported beside the others.
	if res := got[0]["result"].([]any); len(res) != 2 || !strings.Contains(res[0].(map[string]any)["failed"].(string), "ListFail: no") {
		t.Errorf("results: %v", got[0]["result"])
	}
	// A change that fails stops the rest.
	got = run(true, call("ecs", "UpdateFail", ""), call("ecs", "UpdateService", ""))
	if len(got[0]["seen"].([]any)) != 1 || got[0]["result"] != "raised no" {
		t.Errorf("after a failed change: %v", got[0])
	}
}

func TestOnlyAScriptWrittenFromItsCallsIsApplied(t *testing.T) {
	calls, code, err := callsScript([]awsCall{call("ecs", "UpdateService", `{"cluster":"a"}`)}, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := proposalScript(calls, code); err != nil {
		t.Fatal(err)
	}
	if err := proposalScript(calls, code+"await call_boto3(service_name='ec2', operation_name='TerminateInstances')\n"); err == nil {
		t.Error("other code was accepted")
	}
	// An older proposal kept the source text of each call's arguments, not their parameters.
	old := []scriptCall{{Service: "ecs", Operation: "UpdateService", Args: `service_name="ecs", operation_name="UpdateService"`}}
	if err := proposalScript(old, `r = await call_boto3(service_name="ecs", operation_name="UpdateService")`); err == nil {
		t.Error("an older proposal was accepted")
	}
	// A rule added since it was filed counts.
	never := []scriptCall{{Service: "iam", Operation: "CreateUser"}}
	written, _ := scriptFor(never, true)
	if err := proposalScript(never, written); err == nil {
		t.Error("a call that may not be proposed was accepted")
	}
}
