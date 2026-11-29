package server

import "testing"

func TestKindOfAChange(t *testing.T) {
	for name, c := range map[string]struct {
		service, op, args string
		want              changeKind
	}{
		"list":                 {"ecs", "ListClusters", "", kindRead},
		"cli describe":         {"ec2", "describe-instances", "", kindRead},
		"head":                 {"s3api", "head-bucket", "", kindRead},
		"create queue":         {"sqs", "CreateQueue", `{"QueueName":"a"}`, kindOrdinary},
		"cli create table":     {"dynamodb", "create-table", "--table-name a", kindOrdinary},
		"tag":                  {"ec2", "CreateTags", "", kindOrdinary},
		"start":                {"ec2", "StartInstances", "", kindOrdinary},
		"scale":                {"ecs", "UpdateService", `{"desiredCount":2}`, kindOrdinary},
		"run small instance":   {"ec2", "RunInstances", `{"InstanceType":"t4g.nano"}`, kindOrdinary},
		"run big instance":     {"ec2", "RunInstances", `{"InstanceType":"m5.24xlarge"}`, kindNotable},
		"gpu instance":         {"ec2", "RunInstances", `{"InstanceType":"p4d.24xlarge"}`, kindNotable},
		"open to the internet": {"ec2", "AuthorizeSecurityGroupIngress", `{"CidrIp":"0.0.0.0/0"}`, kindNotable},
		"ingress from a peer":  {"ec2", "AuthorizeSecurityGroupIngress", `{"CidrIp":"10.0.0.0/8"}`, kindNotable},
		"bucket made public":   {"s3api", "put-public-access-block", "", kindNotable},
		"role created":         {"iam", "CreateRole", "", kindNotable},
		"policy attached":      {"iam", "AttachRolePolicy", "", kindNotable},
		"lambda permission":    {"lambda", "AddPermission", "", kindNotable},
		"key created":          {"kms", "CreateKey", "", kindNotable},
		"delete":               {"ecs", "DeleteCluster", "", kindDestructive},
		"terminate":            {"ec2", "TerminateInstances", "", kindDestructive},
		"stop":                 {"ec2", "StopInstances", "", kindDestructive},
		"cli delete":           {"sqs", "delete-queue", "", kindDestructive},
		"deregister":           {"ecs", "DeregisterTaskDefinition", "", kindDestructive},
		"purge":                {"sqs", "PurgeQueue", "", kindDestructive},
		"untag":                {"ec2", "DeleteTags", "", kindDestructive},
		"untag resource":       {"ecs", "UntagResource", "", kindDestructive},
		"stack update":         {"cloudformation", "UpdateStack", "", kindDestructive},
		"change set":           {"cloudformation", "ExecuteChangeSet", "", kindDestructive},
		"stack create":         {"cloudformation", "CreateStack", "", kindOrdinary},
		"stop logging":         {"cloudtrail", "StopLogging", "", kindDestructive},
		"delete trail":         {"cloudtrail", "DeleteTrail", "", kindDestructive},
		"config recorder off":  {"config", "StopConfigurationRecorder", "", kindDestructive},
		"guardduty disable":    {"guardduty", "DisableOrganizationAdminAccount", "", kindDestructive},
		"log retention":        {"logs", "PutRetentionPolicy", "", kindDestructive},
		"an operation we lack": {"ecs", "FrobnicateCluster", "", kindDestructive},
		"a new kind of verb":   {"lambda", "ObliterateFunction", "", kindDestructive},
		"empty name":           {"ecs", "", "", kindDestructive},
		"disable":              {"ec2", "DisableEbsEncryptionByDefault", "", kindDestructive},
		"route to the world":   {"ec2", "CreateRoute", `{"DestinationCidrBlock":"0.0.0.0/0"}`, kindNotable},
		"route inside":         {"ec2", "CreateRoute", `{"DestinationCidrBlock":"10.1.0.0/16"}`, kindOrdinary},
		"wildcard principal":   {"sqs", "AddPermission", `{"Principal":"*"}`, kindNotable},
	} {
		if got := kindOf(c.service, c.op, c.args); got != c.want {
			t.Errorf("%s: %s %s is %s, want %s", name, c.service, c.op, got, c.want)
		}
	}
}

func TestTheWorstCallDecides(t *testing.T) {
	calls := []scriptCall{{Service: "ecs", Operation: "ListClusters"}, {Service: "sqs", Operation: "CreateQueue"}}
	if k := worstKind(calls); k != kindOrdinary {
		t.Errorf("got %s", k)
	}
	calls = append(calls, scriptCall{Service: "ec2", Operation: "TerminateInstances"}, scriptCall{Service: "iam", Operation: "CreateRole"})
	if k := worstKind(calls); k != kindDestructive {
		t.Errorf("got %s", k)
	}
	if k := worstKind(nil); k != kindRead {
		t.Errorf("nothing is %s", k)
	}
}
