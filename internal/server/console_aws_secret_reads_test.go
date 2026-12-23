package server

import (
	"encoding/json"
	"testing"
)

// Reads that hand back a secret or stored data are refused, however they are written; their harmless neighbours still work.
func TestSecretReturningReadsAreRefused(t *testing.T) {
	refused := []string{
		"aws apigateway get-api-keys --include-values",
		"aws apigateway get-api-key --api-key abc --include-value",
		"aws apigateway get-api-keys --include-val",
		"aws lightsail get-instance-access-details --instance-name web",
		"aws s3control get-data-access --account-id 1 --target x --permission READ",
		"aws codecommit get-file --repository-name r --file-path .env",
		"aws codecommit get-blob --repository-name r --blob-id b",
		"aws cognito-idp describe-user-pool-client --user-pool-id p --client-id c",
		"aws dynamodb get-item --table-name t --key x",
		"aws dynamodb batch-get-item --request-items x",
		"aws appsync list-api-keys --api-id a",
	}
	for _, cmd := range refused {
		if _, _, err := parseAWSCommand(cmd); err == nil {
			t.Errorf("allowed: %s", cmd)
		}
	}
	for _, cmd := range []string{
		"aws apigateway get-api-keys",
		"aws codecommit get-repository --repository-name r",
		"aws cognito-idp describe-user-pool --user-pool-id p",
		"aws dynamodb describe-table --table-name t",
		"aws lightsail get-instances",
	} {
		if _, _, err := parseAWSCommand(cmd); err != nil {
			t.Errorf("refused: %s: %v", cmd, err)
		}
	}

	call := func(service, op, params string) error {
		_, err := checkCalls([]awsCall{{Service: service, Operation: op, Params: json.RawMessage(params)}}, false)
		return err
	}
	for _, c := range [][3]string{
		{"apigateway", "GetApiKeys", `{"includeValues": true}`},
		{"apigateway", "GetApiKey", `{"apiKey":"a","includeValue":true}`},
		{"apigateway", "GetApiKeys", `{"include\u0056alues":true}`},
		{"lightsail", "GetInstanceAccessDetails", `{}`},
		{"s3control", "GetDataAccess", `{}`},
		{"codecommit", "GetFile", `{}`},
		{"codecommit", "GetBlob", `{}`},
		{"cognito-idp", "DescribeUserPoolClient", `{}`},
		{"dynamodb", "GetItem", `{}`},
		{"dynamodb", "BatchGetItem", `{}`},
		{"appsync", "ListApiKeys", `{}`},
	} {
		if call(c[0], c[1], c[2]) == nil {
			t.Errorf("allowed: %v", c)
		}
	}
	for _, c := range [][3]string{
		{"apigateway", "GetApiKeys", `{"includeValues":false}`},
		{"codecommit", "GetRepository", `{}`},
		{"dynamodb", "DescribeTable", `{}`},
	} {
		if err := call(c[0], c[1], c[2]); err != nil {
			t.Errorf("refused: %v: %v", c, err)
		}
	}
}
