# Connectors page, built-in Jenkins, sign-in scopes (note 060), 2026-12-03

Checked on a throwaway local Forgeline (empty data directory, 127.0.0.1) and a real Jenkins 2.346.3 LTS (2022) in a container.
Not checked: a completed sign-in with any vendor, Slack at all, a Jenkins with real credentials (the container has no security).

| Check | Result |
| --- | --- |
| Built-in Jenkins tools against Jenkins 2.346.3: `status`, `list_jobs`, `get_job`, `get_build`, `build_log` (last 4 lines of a failed build), `queue`; a job name with a space | all answered with the expected fields (`FORGELINE_TEST_JENKINS=… go test ./internal/server -run TestRealJenkins`) |
| Same tools against a stand-in: Basic header from `user:token`, a log of 100 000 lines read from its end, `..`, `?`, `\`, `%2f`, empty and non-numeric builds refused before reaching Jenkins, wrong credentials and a secret that is not `user:token` explained | pass; removing the `..` check fails the test |
| Console: Connectors → Connect on Jenkins → address and secret → MCP servers shows "built in", six tools "reads only", none on; turning one on names it `mcp_jenkins_status` | pass (screenshot kept outside the repository) |
| `scripts/uat/connectors-reach.mjs`: Connect on Atlassian and on Notion leaves for the vendor's login page (`id.atlassian.com`, `app.notion.com`); Jenkins connects and lists six read-only tools | pass; it never signs in |
| Atlassian's token endpoint with a fake code, four request shapes (with and without `resource`, without the verifier, JSON body) | always `invalid_request: authorization_code is invalid`: the request format is accepted, so a failed sign-in is not a format problem |
| The sign-in asked Atlassian for every scope it advertises, including `write`, `delete` and `manage` | **fixed**: when nobody chose scopes only read and search scopes are requested (`mcp.ReadScopes`); mutation-tested |

Open: why one maintainer's Atlassian sign-in ended in `signin=failed` is not known; the Connectors page now shows the reason.
