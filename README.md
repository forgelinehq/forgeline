# Forgeline

Forgeline is an open-source, self-hostable delivery platform where AI agents run safely.
It aims to combine typed pipelines, isolated execution, built-in security gates, and
progressive delivery (canary and blue-green) in one tool you can run yourself.

Its assistant and agents do work, they do not only look. What an administrator allows, they may do: run commands and
code in a sandbox, use MCP tools that create, change and delete, and change AWS on the accounts marked for it. New
accounts start protected, and everything that changes something is audited.

> **Status: pre-alpha.** Pipelines run on a laptop in Docker, with a server, a web console and a
> GitHub trigger. The trust model is partly built. See [docs/ROADMAP.md](docs/ROADMAP.md) for what
> is done and what is not.

Documentation: https://forgelinehq.github.io/forgeline/ (get started, guides with screenshots, API reference).

## Install

One command, no root. It puts the binary, a data directory and a token under `~/.forgeline`, and on
Linux `--service` keeps the server running as a systemd user service. Run it again to update.

```sh
# from a clone (builds with Go; downloads the Go toolchain the repository asks for if you have none)
git clone https://github.com/forgelinehq/forgeline && cd forgeline && ./install.sh --service

# or without a clone (downloads the latest release for your machine and checks its checksum)
sh -c "$(curl -fsSL https://raw.githubusercontent.com/forgelinehq/forgeline/main/install.sh)" -- --service
```

It prints the link to open (the first visit creates the administrator) and the `forgeline onboard` command that
shows what is set up and what is left. `./install.sh --help` lists the options (`--dir`, `--listen`, `--version`).
Docker must be running for pipeline steps to run.

## Try the console

```sh
make run-local        # needs Go and Docker; builds and starts the server on 127.0.0.1:8080
```

Open the link it prints. The first visit asks you to create an administrator, using the token
the server printed. From the console you can write and run pipelines, add secrets, connect GitHub,
see the Docker host, connect an AWS account, and propose cloud changes that an administrator
approves. The sidebar has seven spaces: **Home** (what needs you, an ask bar for the assistant, spend and
security at a glance), **Agents**, **Workflows**, **Delivery**, **Cloud**, **Operations** and **Security**, with the
pages as tabs inside each, and setup behind the Settings gear. In Settings › Connections › AWS › Services you choose,
for each AWS service (S3, ECS, ECR and so on), whether the assistant and agents may not see it, only look,
or propose changes that someone else approves. People can sign in with
your company login (OpenID Connect: Google, Entra ID, Okta, Keycloak) with roles from their groups, and
approval rules can ask for two approvals, or named approvers, for the changes that matter. Administrators can
download the audit log as CSV or JSON Lines and choose how long it is kept. Agents › Teams holds teams of agents: give one a goal and its lead
splits the work, the members look into it at the same time with their own tools, and the lead writes one answer. Below
the teams, every agent is listed with what each is doing, when it wakes next and how much of its monthly budget it has used (a deleted agent
is archived and can be restored for 30 days); an
agent that uses up its budget stops before its next model call. A new server shows **Set up Forgeline** on Home (and `forgeline onboard` in a terminal) until it is set up.
Under the message box you pick the harness that does the work (Forgeline's own loop, Claude Code, Copilot, Codex or Antigravity, whichever are set up) and its model. Typing `/` in the assistant's message box lists your agents, skills, MCP servers and commands, read from what is set up now. The assistant knows the page you are on and has Forgeline's guides built in, so it answers about a feature from the documentation instead of guessing; it can write skills, agents and workflows for you to confirm. Agents are built from parts (instructions, skills, MCP server tools, tools, guardrails) picked in one side panel, and tried in a Playground where you pick the agent and its version and come back to earlier chats (kept in your browser). An agent can be downloaded as a bundle with Agent Skills folders or as a Docker Agent file, with no key in either, a bundle imported into another Forgeline, and a version pushed to a container registry (once an administrator approves) so it runs anywhere with `docker agent run`. The assistant can run commands and write and run code in a sandbox container, in any language, with the network on and no access to the server's own credentials. The assistant can change AWS as an administrator after approving the exact command on a card (allow once, always for that kind, or deny), only on accounts marked for it; every other account stays protected. It keeps what it learns as memory files you can read, edit and delete, and finds them in later conversations by their words and letters (a typo still finds the file) and by the names they share (a Memory page lists what it has learned and which notes mention each name); it does not match synonyms. An administrator can also turn on full control ("Allow all", off by default): the assistant then acts for administrators without approval cards on any connected account, asking only before it deletes or destroys. Autopilot, a switch per conversation with a time and step limit you can see and stop, lets it keep working without stopping to ask: a change that would only have asked runs without a card and is shown and audited, but never on a protected account, IAM, Organizations, accounts, SSM or STS, or against a rule. With the Copilot CLI it runs as an agent on the server, with Forgeline's tools (including a service map that joins ECS services to the digest that runs and what its tag points to now), and falls back to a text mode that says why. The assistant shows a plan as a checklist and stops to ask you a question, with options, when the answer changes what it would do. When a lookup returns records (Jira tickets, pull requests, AWS resources, costs), the assistant can answer with a view instead of a long list: counts, rows grouped by status or priority with badges, ages and links, a table you sort, a bar chart or a timeline, with a filter box and buttons for the next step. The rows come from the data, never from the model's text. Runbooks (Operations › Runbooks) check and fix servers through AWS Systems Manager: one administrator writes a script with typed parameters and another reviews it; checks run when people or agents ask, and every fix waits for an administrator. Every agent run, assistant chat and workflow run is kept as a trace (model calls, tool calls, tokens, cost, errors, on one time scale) under Agents › Runs and traces. Workflows and teams run on schedules (weekdays at nine, monthly, or cron, in your time zone), all listed under Workflows › Schedules with pause and run now. Workflows are drawn on an n8n-style canvas that fills the page: agents, lookups, decisions, questions for a person and merges, added from a searchable side panel with a node's **+** and wired by dragging, with pan, zoom and fit; each run is drawn on the same canvas. Pipelines can build container images and push them to ECR, without GitHub Actions; only pushes to branches an administrator allows publish an image. Administrators can connect model providers (Anthropic, OpenAI, Gemini, Azure OpenAI, AWS Bedrock through a connected AWS account, and OpenAI-compatible servers such as Ollama, vLLM or OpenRouter) with prices, monthly limits and a fallback, and give each agent its own `provider/model`, with every model call in a live log. Administrators connect services such as Slack, Atlassian, Notion, GitHub and Jenkins from a Connectors page (or just give a server's address: Forgeline finds out whether it needs a sign-in, a token or nothing), and can add MCP servers (remote, an npx or uvx package run as written in a container or, if the host allows it, on the machine, or a container image), and turn on their tools one by one for agents and the assistant, tools that change things included: what an administrator turns on, agents may use. The Marketplace installs ready-made agents and whole teams (an incident triage team, a weekly platform review,
an AgentCore readiness advisor, repository to pipeline, an architecture review) as versions you can review.
Missions give an agent a goal: it reads, proposes
fixes for an administrator to approve, checks its work and reports, and every finding must name the lookup
that showed it. Cloud › Map shows your AWS account with
resources inside the stack that made them and lines where AWS says one uses another; Operations › Services reads each
service on its own, tile by tile, and gives every service its own page. Cloud › Canvas and
Blueprints draw what should exist (a front door with paths, apps that call each other and scale with load, tables, files, queues, MySQL or Postgres databases, Redis, secrets, AI agents on Amazon Bedrock AgentCore, and any other AWS resource type an administrator allows) with safe settings chosen for you, say
in plain words what it means, and show the OpenTofu code it generates. Preview changes shows what OpenTofu would do in AWS and checks it against guardrails (nothing but web ports open to
the internet, data encrypted, no IAM users or wildcard permissions) and against any policy packs an administrator turned on (Trivy, Checkov, or your own Conftest rules, each run in a locked-down container); a different
administrator approves, and exactly that plan is applied. An app or agent can name its GitHub repository (Forgeline suggests which one fits, from its Dockerfiles): the blueprint makes a private image repository and a push role for
that branch, and Forgeline suggests the workflow that builds the image; **Run a new image…** then lists what was pushed and previews running the one you pick. **Remove…** takes it away again the same way, keeping tables,
buckets, databases and secrets unless you choose to remove everything. The assistant beside the canvas suggests changes in
plain words; you choose whether to use them. The
console serves its own fonts and loads nothing from other hosts. [design note 006](docs/design/006-console.md)
show what each page does and what has not been checked.

Accounts, pipelines, secrets and settings are kept in `<data-dir>/console.json`, encrypted where
they hold secrets; set `FORGELINE_DATABASE_URL` to keep them (and run history) in Postgres instead.

## Why

Research done in October 2026 pointed to four gaps:

- Most teams self-host their main CI/CD tool, and few plan to switch, so migration has to be easy.
- Teams want fewer tools: build, scan, and deploy in one place.
- AI agents inside CI have already leaked credentials through prompt injection, so agent
  execution needs isolation by design, not as an afterthought.
- Progressive delivery is usually stitched together by hand from separate tools.

## Principles

1. **Config as code, with real types.** Pipelines are typed objects with a published schema.
   A plain YAML form compiles to the same model.
2. **Local first.** The same pipeline runs on a laptop and in a cluster.
3. **Agents are untrusted by default.** A job never combines untrusted input, secrets, and
   external actions unless it explicitly declares and is granted each one.
4. **Small core, no in-process plugins.** Steps run as containers. Extensions use versioned,
   typed interfaces.
5. **The administrator decides how far it may go.** Accounts start protected, where a person approves each change.
   An administrator can let people approve their own, or open an account so changes run without approval. What an
   administrator has turned on is not asked for twice. Every AI action is audited.

## Layout

| Path | Purpose |
| --- | --- |
| `cmd/forgeline` | The command-line entry point |
| `internal/` | Private packages |
| `docs/ARCHITECTURE.md` | How Forgeline is built today |
| `docs/ROADMAP.md` | Milestones and their exit criteria |

## Build

```
make build   # builds ./bin/forgeline
make test
./bin/forgeline version
./bin/forgeline schema   # prints the pipeline JSON Schema
```

The schema is generated from the Go types in `internal/pipeline` and committed at
`schema/pipeline.v1alpha1.schema.json`. After changing the types, regenerate it with
`go test ./internal/pipeline -run TestSchemaMatchesCommittedFile -update`.

Requires Go 1.27 or newer.

## Try the example

`examples/hello/pipeline.yaml` has three steps: two independent ones feed a third that needs
both. It runs each step in a `docker run` container, so Docker must be running.

```
make build
./bin/forgeline run examples/hello/pipeline.yaml   # all steps: ran
./bin/forgeline run examples/hello/pipeline.yaml   # all steps: cached
echo "changed" > examples/hello/src/a.txt
./bin/forgeline run examples/hello/pipeline.yaml   # shout-a and combine: ran; shout-b: cached
```

The workspace is the pipeline file's directory, mounted at `/workspace`. A step is cached only
if it declares `inputs` and its last run with the same image, command, env, workdir and input
file contents succeeded. Cache records live in `.forgeline/cache`; `--no-cache` ignores them.
See [design note 002](docs/design/002-spec-extensions.md) for the exact key and its limits.
Containers run as the image's default user, so on Linux files they create (`out/`) may be
owned by root.

## Run everything on your laptop

You need Go 1.27+ and Docker. No cloud account, no database, no other setup.

```
make run-local     # builds, then starts the server on 127.0.0.1:8080 with in-memory history
```

It prints a link like `http://127.0.0.1:8080/#token=...`. Open it and you are signed in; the token
in the link is generated for that run only and is removed from the address bar. Then, in another
terminal, with the `export` line it printed:

```
./bin/forgeline submit --wait examples/hello/pipeline.yaml
```

Or skip the server entirely: `./bin/forgeline run examples/hello/pipeline.yaml` runs a pipeline
straight from the command line, with step caching.

To keep history across restarts, set `FORGELINE_DATABASE_URL=postgres://...` (and a fixed
`FORGELINE_TOKEN` of at least 16 characters, which is mandatory for any address other than
loopback). A throwaway Postgres: `docker run -d -p 5432:5432 -e POSTGRES_PASSWORD=dev postgres:18`.

## Run the server (pre-alpha)

```
export FORGELINE_TOKEN=$(head -c 24 /dev/urandom | base64 | tr -d '/+=')   # 16+ characters
export FORGELINE_DATABASE_URL=postgres://...   # optional; without it runs live in memory
./bin/forgeline server                           # listens on http://127.0.0.1:8080

# in another terminal, with the same FORGELINE_TOKEN:
./bin/forgeline submit --server http://127.0.0.1:8080 --wait examples/hello/pipeline.yaml
```

The API is in [design note 003](docs/design/003-control-plane.md): `POST /v1/runs`,
`GET /v1/runs`, `GET /v1/runs/{id}`, `POST /v1/runs/{id}/cancel`,
`GET /v1/runs/{id}/steps/{step}/logs`. Open `http://127.0.0.1:8080/` in a browser for the web UI: a run list, and a run page with the
step graph, live logs and a cancel button. It asks for the same token and keeps it for that
browser tab only.

**Warning:** there is almost no sandbox until milestone M3 is done. Each step can set
`permissions: {network: none}` to run with no network at all, and every step runs with
`no-new-privileges` and with most Linux capabilities dropped (an administrator can drop all of them, and a step can ask for
one back; see the pipelines guide); beyond that you get container defaults (root in the container, internet
on).
Each step has memory and process limits. See [the threat model](docs/design/005-threat-model.md). Anyone with the
token can run containers on the host, so keep the default loopback address or put the server
behind TLS and a network you trust. Server runs do not use the step cache.

Status: run on real Docker on 2026-10-21 (Amazon Linux 2023 on arm64, Docker, Alpine 3.24): the
example ran, a second run was served from cache, and changing `src/a.txt` re-ran only `shout-a`
and `combine`. The same example also passed through `forgeline server`. On 2026-10-27 the server
was also run on x86_64 Linux (Ubuntu 24.04 on WSL2, Docker 29, Postgres 18): success, a failing
step with skipped dependents, a step timeout, and cancel, all against real containers, and the
web UI was checked in a browser. Not tried on macOS, Windows, Podman, or a rootless Docker setup.

### Trigger runs from GitHub

```
export FORGELINE_GITHUB_WEBHOOK_SECRET=...   # 16+ characters; the same value goes in the webhook
export FORGELINE_GITHUB_TOKEN=...            # fine-grained token: Contents read, Commit statuses write
./bin/forgeline server --public-url https://ci.example.com \
    --github-allow yourname/yourrepo:main,release/*
```

Then add a webhook to the repository: payload URL `https://ci.example.com/webhooks/github`,
content type `application/json`, your secret, and the **push** and **pull request** events.
GitHub has to reach the server, so run it behind TLS (a reverse proxy or a tunnel); the server
itself speaks plain HTTP. The repository needs a `forgeline.yaml` at its root.

On a push to an allowed branch, or a pull request into one, the server downloads that commit,
runs the pipeline, and reports a commit status named `forgeline`: `pending` when queued, then
`success` or `failure`, with a link to the run. A problem before a run exists (commit not
downloadable, no pipeline file, invalid pipeline) is reported as an `error` status. The
signature is checked before anything else. Limits to know:

- Only repositories and branches in `--github-allow` can start runs, and pull requests from
  forks never do. Until M3 there is no sandbox, so allow only repositories whose writers you
  would trust with a shell on the host.
- Symlinks in the repository are not checked out; a step that needs one will not find it.
- The step cache is not used for server runs, as above.
- A run interrupted by a server restart is reported as `failure`; the delivery is not retried.
- Tested against a stand-in GitHub API and a real GitHub tarball, not against real webhook
  deliveries and real commit statuses.

## License

Apache License 2.0. See [LICENSE](LICENSE).

Copyright 2026 Chandra Sekhar Tripathy.
