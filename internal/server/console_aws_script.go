package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// The AWS MCP Server runs Python in a sandbox, and the script calls AWS with call_boto3. Forgeline writes that script
// itself, from a list of calls (design note 056, step 1): the model gives each call's service, operation, region and
// parameters as data, never code. So the calls that are checked, shown to a person and counted are the calls that run.
// For reads each operation must be Describe, List or Get; for proposed changes the same list is shown to the approver
// and certain operations are never allowed.

type scriptCall struct {
	Service   string `json:"service"`
	Operation string `json:"operation"`
	Region    string `json:"region,omitempty"`
	Args      string `json:"args,omitempty"` // the call's parameters, as JSON
}

// awsCall is one call as the model gives it.
type awsCall struct {
	Service   string          `json:"service"`
	Operation string          `json:"operation"`
	Region    string          `json:"region"`
	Params    json.RawMessage `json:"params"`
}

const (
	maxScriptCalls  = 20
	maxScriptParams = 6000 // the parameters of all calls together, so a person can read them
	callsExample    = `give "calls", each {"service":"ecs","operation":"ListClusters","region":"ap-south-1","params":{}}; code is not accepted`
)

var (
	scriptService = regexp.MustCompile(`^[a-z][a-z0-9-]{0,49}$`)
	scriptOpName  = regexp.MustCompile(`^[A-Z][A-Za-z0-9]{1,99}$`)
	scriptReadOp  = regexp.MustCompile(`^(Describe|List|Get)[A-Za-z0-9]+$`)
	scriptNeverOp = regexp.MustCompile(`(?i)(SecretValue|Password|Credential|Token|Authorization|Session|Federation|Decrypt|GetObject|LogEvents|LogRecord|QueryResults|ConsoleOutput|ConsoleScreenshot|GetFunction|GetLayer|Download|Export|Presign|Generate|GetParameter|KeyMaterial|Login|Presigned|AccessDetails|GetDataAccess|DescribeUserPoolClient|^(BatchGet|TransactGet|Get)Items?$|^Get(File|Blob)$|^ListApiKeys$)`)
	// s3 objects and secrets are never read or written this way.
	scriptNeverSvc = map[string]bool{"sso": true, "sso-oidc": true, "secretsmanager": true, "kms": true, "s3": true}
	// For proposed changes only: services whose changes can hand out access or remove the guard rails.
	scriptWriteNeverSvc = map[string]bool{"iam": true, "organizations": true, "sts": true, "account": true, "cloudtrail": true, "guardduty": true, "securityhub": true, "config": true, "ssm": true}
	scriptWriteBadOp    = regexp.MustCompile(`^(Delete|Terminate|Remove|Deregister|Disable|Detach|Revoke|Purge|Destroy|Disassociate|Reset|Cancel|Release)`)
)

// checkCalls checks the calls asked for. With write false every call must be a read; with write true changes are
// allowed except the ones in scriptWriteBadOp and the services in scriptWriteNeverSvc, and at least one call must be a
// change.
func checkCalls(asked []awsCall, write bool) ([]scriptCall, error) {
	return checkCallsWith(asked, write, false)
}

// checkCallsWith is checkCalls; open (full control, note 071) lets reads return secrets and data.
func checkCallsWith(asked []awsCall, write, open bool) ([]scriptCall, error) {
	switch {
	case len(asked) == 0:
		return nil, errors.New("no AWS calls: " + callsExample)
	case len(asked) > maxScriptCalls:
		return nil, fmt.Errorf("at most %d calls at once", maxScriptCalls)
	}
	calls := make([]scriptCall, 0, len(asked))
	size, changes := 0, 0
	for i, a := range asked {
		at := fmt.Sprintf("calls[%d]", i)
		c := scriptCall{Service: a.Service, Operation: a.Operation, Region: a.Region}
		switch {
		case !scriptService.MatchString(c.Service):
			return nil, fmt.Errorf("%s.service: the name boto3 uses, in lower case, such as ecs", at)
		case !scriptOpName.MatchString(c.Operation):
			return nil, fmt.Errorf("%s.operation: the API operation name, such as ListClusters", at)
		case c.Region != "" && !awsRegionRE.MatchString(c.Region):
			return nil, fmt.Errorf("%s.region: %q is not a region name", at, c.Region)
		}
		if p := bytes.TrimSpace(a.Params); len(p) > 0 && string(p) != "null" {
			var out bytes.Buffer
			if p[0] != '{' || json.Compact(&out, p) != nil {
				return nil, fmt.Errorf("%s.params: a JSON object", at)
			}
			c.Args = out.String()
		}
		if size += len(c.Args); size > maxScriptParams {
			return nil, fmt.Errorf("the parameters are longer than %d characters altogether, more than a person can check", maxScriptParams)
		}
		check := checkScriptOp
		if open && !write {
			check = checkOpenRead
		}
		if err := check(c, write); err != nil {
			return nil, err
		}
		if !scriptReadOp.MatchString(c.Operation) {
			changes++
		}
		calls = append(calls, c)
	}
	if write && changes == 0 {
		return nil, errors.New("these calls only read; look it up instead of proposing it")
	}
	return calls, nil
}

// scriptFor is the Python that makes exactly these calls, in order. The calls reach it as one JSON text, so nothing in
// them is ever read as code. A read that fails is reported beside the others; a change that fails stops the rest.
func scriptFor(calls []scriptCall, write bool) (string, error) {
	type pyCall struct {
		Service   string          `json:"service_name"`
		Operation string          `json:"operation_name"`
		Region    string          `json:"region_name,omitempty"`
		Params    json.RawMessage `json:"params"`
	}
	list := make([]pyCall, len(calls))
	for i, c := range calls {
		params := json.RawMessage("{}")
		if c.Args != "" {
			params = json.RawMessage(c.Args)
		}
		list[i] = pyCall{c.Service, c.Operation, c.Region, params}
	}
	data, err := json.Marshal(list)
	if err != nil {
		return "", errors.New("the parameters are not valid JSON")
	}
	// A JSON string is also a Python string literal.
	literal, err := json.Marshal(string(data))
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("import json\ncalls = json.loads(" + string(literal) + ")\nresults = []\nfor c in calls:\n")
	if write {
		b.WriteString("    results.append(await call_boto3(**c))\n")
	} else {
		b.WriteString("    try:\n        results.append(await call_boto3(**c))\n    except Exception as e:\n        results.append({\"failed\": c[\"service_name\"] + \" \" + c[\"operation_name\"] + \": \" + str(e)})\n")
	}
	b.WriteString("result = results\nresult\n")
	return b.String(), nil
}

// callsScript checks the calls and writes their script.
func callsScript(asked []awsCall, write bool) ([]scriptCall, string, error) {
	calls, err := checkCalls(asked, write)
	if err != nil {
		return nil, "", err
	}
	code, err := scriptFor(calls, write)
	return calls, code, err
}

// inRegion is the script of calls with the account's region on each call that names none. Without one the sandbox uses
// a region of its own, not the account's, and an approver would not see where a call goes.
func inRegion(calls []scriptCall, region string, write bool) ([]scriptCall, string, error) {
	for i := range calls {
		if calls[i].Region == "" {
			calls[i].Region = region
		}
	}
	code, err := scriptFor(calls, write)
	return calls, code, err
}

// proposalScript says whether a saved proposal's code is still the script of its calls, checked by today's rules.
func proposalScript(calls []scriptCall, code string) error {
	asked := make([]awsCall, len(calls))
	for i, c := range calls {
		asked[i] = awsCall{Service: c.Service, Operation: c.Operation, Region: c.Region, Params: json.RawMessage(c.Args)}
	}
	_, want, err := callsScript(asked, true)
	if err != nil {
		return err
	}
	if want != code {
		return errors.New("its code was not written from its list of calls")
	}
	return nil
}

// asksForKeyValues says whether a parameter makes an ordinary read return key values. The parameters are decoded first,
// so an escaped spelling of the name is the same name.
func asksForKeyValues(args string) bool {
	var p map[string]any
	if json.Unmarshal([]byte(args), &p) != nil {
		return false // no parameters; anything malformed was refused before this
	}
	for k, v := range p {
		if (strings.EqualFold(k, "includeValue") || strings.EqualFold(k, "includeValues")) && v != false {
			return true
		}
	}
	return false
}

// checkOpenRead holds a read under full control only to being a read.
func checkOpenRead(c scriptCall, _ bool) error {
	if !scriptReadOp.MatchString(c.Operation) {
		return fmt.Errorf("%s %s is not a read operation (Describe, List or Get); to change something use call_aws", c.Service, c.Operation)
	}
	return nil
}

func checkScriptOp(c scriptCall, write bool) error {
	switch {
	case scriptNeverSvc[c.Service]:
		return fmt.Errorf("the %s service is not available to the assistant", c.Service)
	case scriptNeverOp.MatchString(c.Operation):
		return fmt.Errorf("%s %s can return secrets, credentials, code or data and is not available", c.Service, c.Operation)
	case asksForKeyValues(c.Args):
		return fmt.Errorf("%s %s with includeValue returns key values and is not available", c.Service, c.Operation)
	case !write && !scriptReadOp.MatchString(c.Operation):
		return fmt.Errorf("%s %s is not a read operation (Describe, List or Get). To change something, propose a change", c.Service, c.Operation)
	case c.Service == "sts" && c.Operation != "GetCallerIdentity":
		return errors.New("for sts only GetCallerIdentity is available")
	case write && scriptWriteNeverSvc[c.Service] && !scriptReadOp.MatchString(c.Operation):
		return fmt.Errorf("changes to %s cannot be proposed by the assistant; make them by hand", c.Service)
	case write && scriptWriteBadOp.MatchString(c.Operation):
		return fmt.Errorf("%s %s removes or disables something; the assistant can advise on it but cannot propose it", c.Service, c.Operation)
	}
	return nil
}
