# Forgeline: instructions for Claude Code

Forgeline is an open-source, self-hostable delivery platform where AI agents run safely.
Read `README.md` for the vision, `docs/ROADMAP.md` for milestones, and **`docs/PLAN.md` for
what to do next**. The project is pre-alpha and maintained by one person.

## Commands

- `make ci` runs vet, tests with the race detector, and build. Run it before every push; CI runs
  the same thing, plus `make css-check`.
- `make build` builds `./bin/forgeline`. `make run-local` builds and starts the server and the
  console on 127.0.0.1:8080 (needs Docker for steps to run).
- The console stylesheet is generated: after changing any class name in `internal/server/ui`, run
  `make css` and commit `internal/server/ui/app.css`. `scripts/tailwind.sh` downloads the pinned
  Tailwind CLI into `.tools/` and verifies its checksum. No Node is needed.
- Postgres tests run only when `FORGELINE_TEST_DATABASE_URL` is set, for example against
  `docker run -d -p 54329:5432 -e POSTGRES_PASSWORD=test postgres:18-alpine` with
  `postgres://postgres:test@127.0.0.1:54329/postgres?sslmode=disable`. CI sets it. Run them
  whenever you touch `internal/store` or `internal/docstore`.
- `scripts/dev/` has a fake AWS CLI and a fake GitHub API for trying the console without real
  accounts. See its README.
- The Docker Agent export is checked against the real CLI only when `FORGELINE_DOCKER_AGENT` names a
  `docker-agent` binary (`go test ./internal/agentfile -run TestDockerYAMLLoadsInDockerAgent`). Run it after changing
  `internal/agentfile/docker.go`. Pushing to a registry is checked the same way with a local registry
  (`docker run -d -p 127.0.0.1:5055:5000 registry:3`, then `FORGELINE_TEST_REGISTRY=127.0.0.1:5055` as well, `go test
  ./internal/oci -run TestPushLoadsInDockerAgent`). Run it after changing `internal/oci`.
- Sending traces over OTLP is checked against a real Jaeger only when `FORGELINE_TEST_JAEGER=127.0.0.1` names one
  (`docker run -d -p 127.0.0.1:4318:4318 -p 127.0.0.1:16686:16686 jaegertracing/jaeger:2.23.0`, then
  `go test ./internal/trace -run TestSendReachesJaeger`). Run it after changing `internal/trace/otlp.go`.
- The documentation site (GitHub Pages) is Starlight in `site/`. Write pages in `docs/` as Markdown; `site/scripts/sync.mjs`
  copies them in at build time (titles from front matter or the first heading, `relative_url` paths, callouts, `.md`
  links). Preview with `cd site && npm ci && npm run dev`; `node --test site/scripts/sync.test.mjs` runs in CI. Add a new
  guide to the sidebar in `site/astro.config.mjs`; design notes appear on their own. The home page is `site/src/home.mdx`.
- Every guide is one feature in one layout (copy `docs/guides/runbooks.md`); screenshots are few, cropped with
  `scripts/docs/crop.py`, and a picture no page uses fails `site/scripts/docs.test.mjs`. After a change to the console or
  the API, run the `docs-review` skill (`.claude/skills/docs-review`) before the pull request.
- To test a feature like a user, on the UAT instance with real AWS, GitHub and the assistant, use the `feature-uat` skill
  (`.claude/skills/feature-uat`); `scripts/uat/smoke.mjs` walks every console page of a running instance. The instance's
  address and credentials are never written in the repository.
- The assistant has regression cases that run against the real model on the UAT instance: `scripts/uat/assistant-eval.mjs` with
  `scripts/uat/assistant-cases.json` (note 059). It scores what the assistant did, and answers every approval card "no", so
  nothing changes. Run it after changing the assistant's prompt or tools, and add a case for every failure a person reports.
- The assistant has the guides built in (`internal/server/knowledge/`). After editing `docs/guides/`, `docs/get-started.md`
  or `docs/status.md`, run `FORGELINE_UPDATE_KNOWLEDGE=1 go test ./internal/server -run TestKnowledgeMatchesTheDocs`.
- Regenerate the JSON Schema after changing types in `internal/pipeline`:
  `go test ./internal/pipeline -run TestSchemaMatchesCommittedFile -update`

## Layout

- `cmd/forgeline`: keep `run` testable (it takes args and writers).
- `schema/`: generated JSON Schema. Never edit by hand.
- `docs/design/`: numbered design notes. Spec, trust-model, and interface changes start here.

## Principles that shape the code

1. The Go types are the source of truth. Schema and the YAML form derive from them.
2. Agents and untrusted input are dangerous by default. A step must never combine untrusted
   input, secrets, and external actions unless each is declared and granted.
3. No in-process plugins. Steps run as containers.
4. Local first: anything that runs in a cluster must also run on a laptop.
5. The assistant and agents act, they are not read-only. An administrator sets how far: protected accounts (the default)
   keep a person's approval; what an administrator has opened or turned on runs without a second one. AI actions are
   audited.

## Conventions

- Go 1.27. Run `gofmt` and `go vet`. Table-driven tests. Error messages say what is wrong and
  where (for example `steps[2].needs[0]: unknown step "x"`).
- Small commits with a message that explains why. Keep `docs/ROADMAP.md` statuses accurate.
- Versions: research the current stable release before choosing one (Go, dependencies, base
  images) and use it. If the latest forces a wider change, say so and ask; never silently pin
  an older one.
- Dependencies: keep them few. Each new one needs an Apache-2.0-compatible license (MIT, BSD,
  Apache-2.0, MPL-2.0 are fine; no GPL or AGPL) and a one-line reason in the commit message.
- GitHub Actions: pin every third-party action to a full commit SHA, never a tag. Keep
  `permissions: contents: read` by default. Verify a SHA against the action's repository
  before using it.
- Never commit secrets, tokens, or personal data. Use the GitHub noreply email for commits
  (`git -c user.name=<login> -c user.email=<id>+<login>@users.noreply.github.com commit`; the
  maintainer's login is `cstripathy`). Do not put cloud account numbers, hostnames, usernames or
  local paths in the repository or in screenshots.
- Never push to `main`. Work on a branch and open a pull request. The maintainer has said (2026-11-01)
  that you may merge pull requests yourself, without asking each time, once CI passes: squash merge
  (`gh pr merge <n> --squash`). Never merge with a failing or pending check, or a conflict. Merge a
  stack of pull requests from the bottom: after each merge, rebase the next branch onto the new `main`,
  force-push that feature branch only (never `main`), retarget its pull request to `main`, and wait for
  its CI. Say in your reply what you merged.
- The console builds all markup from text nodes (`ui/lib/dom.js`). Never use `innerHTML` or inline
  styles; a test enforces it, and the CSP would block the latter.
- Security rules are tested by breaking them: after adding a check, remove it and confirm a test
  fails. Several checks in this repository were found to be untested that way.
- Cloud changes only happen through proposal and approval (note 006). Do not add a path that
  changes the cloud directly. Exception, accepted by the maintainer on 2026-11-21 (note 052): the assistant may act as
  the person, after the person approves the exact action, on an account an administrator has marked "allow with my own
  approval". Every other account is "protected" (the default) and keeps a proposal that an administrator approves.
  Second exception, accepted by the maintainer on 2026-11-29 (note 056, built 2026-11-30): on an account an administrator
  marks "open", administrators and granted developers change it without approval; destructive changes need the
  resource's name typed and tell the administrators. Protected stays the default. Built in that note's order.
  Third change, by the maintainer on 2026-12-02: there is no "different administrator" rule anywhere. An administrator approves
  their own proposals, pushes, blueprints and runbooks (one administrator is a normal setup). A developer's or an agent's work
  still waits for an administrator; approval counts an administrator sets in approval rules (note 032) still apply.
  Fourth change, by the maintainer on 2026-12-05 (direction for the whole product): make the assistant and agents more
  powerful and do not block people. Whatever an administrator (or the only user) has allowed, the assistant and agents may do,
  with no second approval; the administrator's switch is the approval. First built for MCP tools (any tool, writes included,
  note 060 decision 4). Do not add warnings of the kind "this would bypass approvals" or refusals of what an administrator
  has allowed; keep the audit log, definition pins and untrusted-output handling. Other areas (the AWS proposal path above)
  change when a slice is built for them, not silently.

## Working here

- Go 1.27.3 may not be on `PATH`. If `go` is missing, install the release from go.dev into your
  home directory, verify its checksum, and put its `bin` on `PATH`.
- Never `pkill -f 'forgeline server'` from a shell command containing that text; it kills the
  shell. Stop a dev server by its PID (`scripts/dev/demo.sh` keeps it in `<data-dir>/server.pid`):
  `pkill -x forgeline` stops every Forgeline on the machine, including a live one.
- Browser checks with Playwright: save screenshots under the workspace root, and force a layout
  (`document.body.offsetHeight` in an evaluate) before a screenshot, or the headless page may show
  a stale frame. Keep `127.0.0.1` and `localhost` for two servers, because cookies ignore ports.
- The maintainer's own AWS and GitHub credentials are on this machine. Reading is fine when asked;
  anything that creates, changes or costs money needs the maintainer's explicit go-ahead first.
- Do not claim a feature works until a test or a run shows it. Say what is unverified.
