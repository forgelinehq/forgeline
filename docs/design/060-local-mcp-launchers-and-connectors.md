# 060: Local MCP servers (npx, uvx) and a connector catalog

Status: **accepted 2026-12-02; slices 1 (stdio servers), 2 (catalog) and 3 (OAuth, one shared connection) built (the maintainer approved the stdio runners and the org and personal scopes); decision 1 revised the same day after the maintainer chose to run npx/uvx packages directly.** The maintainer asked for (1) local stdio MCP servers "run via uv, uvx, npx or anything else"
and (2) plugins like the connectors in Claude on the web (Slack, Jenkins, Atlassian, Microsoft 365 and others).
Extends note 042 (MCP servers you add) and note 018 (plugins). Built in the slices below; the catalog has its own console page (Settings › Connectors) since 2026-12-03.

## Why

Note 042 takes two kinds of server: a remote one (HTTPS) and a local one that is **a container image you name**. Most MCP
servers people find are not shipped that way. They are a line in a README: `npx -y @scope/server`, `uvx mcp-server-x`,
`python -m ...`. An administrator today has to build and publish an image first, so most of the ecosystem is out of reach.
And the best-known servers (Slack, Atlassian, Notion, Linear, Microsoft 365) are remote servers that need **OAuth sign-in**,
which note 042 left for later. Claude on the web makes both one click. Forgeline should too, without giving up its rules.

## Decisions proposed

### 1. Stdio servers run as written (`npx`, `uvx`, `python -m`, any command), in a sandbox Forgeline chooses

The maintainer's direction (2026-12-02): many MCP servers exist as npm and PyPI packages, and Forgeline should run them as
they are documented, not require an image first. This **relaxes note 042's "no program outside a container" and
principle 3 for stdio MCP servers only**; steps and everything else stay containers. The rules move from "never on the host"
to "always contained, and the administrator says how".

A new local kind, **stdio**: a command line (`npx -y @scope/pkg@1.2.3`, `uvx pkg==1.2.3`, or any command), environment
variables from the vault, and a **runner**:

- **Container runner (default when Docker answers).** A Forgeline-pinned runtime image (node for `npx`, uv for `uvx`; by
  digest, listed in the repository) runs the command. A per-server cache volume holds the npm or uv cache, mounted for nothing
  else, so the first call installs and later ones start fast; no separate build step. Network is the registry hosts
  (`registry.npmjs.org`; `pypi.org`, `files.pythonhosted.org`) plus any hosts the administrator grants, through the existing
  egress proxy. Read-only root, dropped capabilities, non-root, limits, as in note 042.
- **Host runner (opt-in per server, administrator only).** For servers that need the machine: local files, a browser, a desktop
  app. The process runs as an unprivileged service user in its own working directory, with a **scrubbed environment**
  (nothing inherited from Forgeline; only the vault secrets named), wrapped in `bwrap` or `systemd-run` where they exist,
  with CPU, memory and time limits. The card says in red that it runs on this machine and can read what that user can read.
  Turned on by a setting that is off by default, and never reachable from the assistant or an agent: only an administrator
  adds or changes a stdio server.
- **Long-lived sessions.** `npx` starts slowly, so a server's process is kept between calls and stopped after an idle
  timeout (default 10 minutes), restarted when it dies, one request at a time per server unless it proves it can multiplex.
  This replaces "one fresh container per call" for stdio servers.

Rules that stay: an **exact version** is required for a package launcher (`latest`, ranges and git URLs are refused, so an
update is a visible change); npm lifecycle scripts are off unless the administrator ticks them; tools start off, write tools
stay off until decision 4, definitions are pinned by hash so a changed tool turns itself off; output is untrusted data;
calls run as the asker and are audited with the command's name, never its secrets.

### 2. A connector catalog: one click adds a server, the rules do not change

A built-in, reviewed list (`internal/server/connectors/catalog.json`, shipped in the binary, same pattern as the knowledge
files) of services people ask for. Each entry says: name, logo, kind (remote or launcher), address or package and **pinned
version**, how it signs in, the vault secrets or OAuth app it needs, the host list it needs, links to the vendor's own
documentation, and suggested read-only tools. Choosing one opens the normal MCP server form, filled in. Everything after is
note 042 unchanged: administrator adds, tools discovered and off, each turned on by hand, definitions pinned, calls run as the
asker and are audited. The catalog is **a convenience and never a grant**; an entry cannot turn a tool on or widen a host.

First entries (addresses from public catalogs; **each must be checked against the vendor's own documentation before it is
committed**, and the catalog test fails an entry without a documentation link):

| Connector | Kind | Sign-in | Notes |
| --- | --- | --- | --- |
| Slack | remote (`mcp.slack.com/mcp`) | OAuth, fixed Slack app | Slack does not offer dynamic client registration; the administrator creates the app and enters its client id and secret |
| Atlassian (Jira, Confluence) | remote (`mcp.atlassian.com/v2/mcp`) | OAuth 2.1 | |
| GitHub | remote (`api.githubcopilot.com/mcp/`) | token or OAuth | already connected another way; read-only tools first |
| Linear, Notion | remote | OAuth or API key | |
| PagerDuty, Datadog | remote | token | feeds the alarm and incident work |
| Jenkins | remote, **your own Jenkins** (the Jenkins MCP Server plugin serves MCP on the Jenkins itself) | token | URL is the administrator's, so "private network" is usual and shown on the card |
| Microsoft 365 (mail, calendar, Teams, SharePoint) | to decide: a vendor server if one is documented, else a community launcher (`npx`) | Entra app, delegated or app permissions | the largest consent surface of all; see C |
| Microsoft Learn | remote, public, no sign-in | none | documentation lookups |

Entries are data in the repository, added by pull request. Users can still add any server by hand. A later source for the
list is the official MCP registry; that is out of this note.

### 3. OAuth sign-in for remote servers

Needed by most of the table. Follows the MCP authorization specification: protected-resource metadata discovery, authorization
server metadata, **PKCE** (S256), dynamic client registration where the server allows it, otherwise a client id and secret the
administrator pastes in. Rules:

- Forgeline is the client. The administrator clicks Connect; the browser goes to the vendor and returns to
  `/api/console/mcp/oauth/callback` with `state` bound to the session; the code is exchanged by the server.
- Tokens go to the **vault** (write-only, never shown, never sent to a model, never in a log or trace). Refresh is automatic;
  a failed refresh turns the server's tools off and shows "sign in again".
- Discovery requests and the token endpoint use the same address checks as note 042 rule 5 (no redirects, no private
  addresses unless the administrator ticked private network).
- **Scopes are shown and kept minimal**: Forgeline asks for the read scopes the enabled tools need; a connector never
  requests a write scope until write tools exist (decision 4) and an administrator turns one on.
- **Whose identity: two scopes (recommended 2026-12-02).**
  - **Org connection**: a service account or bot an administrator connects once. It serves agents, workflows, schedules and
    runbooks (anything unattended) and anyone granted it. Writes need an administrator's approval.
  - **Personal connection**: a person links their own account by their own sign-in, for a connector an administrator has
    approved. Their token is filed under them in the vault, unreadable by others including administrators, used only when
    that person is the asker (the assistant, their interactive runs), so the vendor shows only what they may see. Their
    writes are approved by them.
  - Each connector has an **identity mode** set by an administrator: Org, Personal, or Either (personal for the assistant, org
    for unattended). Slack, mail and Microsoft 365 default to Personal; Jenkins, PagerDuty and Datadog to Org.
  - **An agent or unattended run never uses a personal token.** A call with no personal link asks the person to connect;
    it never falls back to someone else's token. Turning a connector off or removing a person revokes their links.
  - Developers may link their own accounts but cannot add or change servers (a stdio server runs code on this machine:
    administrators only; note 054). Every call is audited with the identity used (org or personal, whose account).
  - Order: org connection in slice 3, personal connections in slice 5 (a token per person, the connect card, revocation).

### 4. Tools that change things go through an approval card

The useful half of Slack, Jira, Jenkins and mail is writing: post a message, move a ticket, start a build. Note 042 keeps
those off because they would bypass proposal and approval. Proposed, as its own slice after read-only connectors work: a tool
the server does not mark read-only can be turned on as an **action**. The assistant or an agent calling it does not run it; it
produces an approval card with the exact arguments (as note 052 does for the assistant acting as the person), and it runs only
after the person approves. Rules that stay: administrators decide which actions exist; developers' and agents' actions wait for
an administrator (the 2026-12-02 rule: an administrator may approve their own); a destructive-hinted tool also needs the
resource named; every approval and run is audited. An agent in a workflow that has no person watching cannot run an action at
all, only propose one.

### 5. What does not change

Principle 2 holds: a connector's output is untrusted data, wrapped as in note 042. A step cannot combine untrusted input,
secrets and external actions unless each is declared and granted: a launcher server that needs both a secret and open network
shows both, as separate grants, on its card. The AWS rule of note 006 is untouched; this note adds no path that changes the
cloud.

### 6. Built-in connectors for services whose MCP server does not fit (decided 2026-12-03, in the maintainer's absence)

The maintainer's Jenkins is old and migrating it is a risk, so the Jenkins MCP Server plugin (decision 2) cannot be used, and
a custom Node script is not something a container runner accepts (it runs `npx` and `uvx` only). A few connectors are
therefore **written in Forgeline against the service's own web API**, as an MCP server of kind `builtin`. They share
everything the other kinds have (discovery, a switch per tool, definition pinning, read-only only, untrusted output,
audit); nothing about trust changes. Rules: every built-in tool only reads until decision 4 exists; the address is the
administrator's and the only address a call reaches; what a caller sends can name a job and nothing else. First: Jenkins
(six tools). Others (Jira, Slack) are added only where their MCP route does not work for the people using it. **Revisit
when the maintainer is back**; the price is a client to keep up with each vendor's API.

## Slices, in order

1. **Stdio servers** (container runner, long-lived sessions, version pin, review screen; then the host runner). Check: a real
   `npx` server and a real `uvx` server (for example `mcp-server-time`) discovered and called on the Pi; a floating version
   refused; an install script not run; a host-runner process that cannot see Forgeline's environment or data directory; a
   changed version turning its tools off. Mutation-test the version pin, the scrubbed environment and the script flag.
2. **Catalog**, with the form prefilled and the documentation-link test. Check: every entry loads in the form; a catalog entry
   cannot enable a tool.
3. **OAuth for remote servers, one shared connection.** Check against a real Atlassian or Notion site and a local stand-in
   authorization server; tests for `state` reuse, a wrong redirect, token never in logs; a refresh failure turning tools off.
4. **Actions through approval cards.**
5. **Per-person connections.**

The assistant needs a word with each slice (the guides are built in): `docs/guides/mcp-servers.md` gains the launcher and the
catalog, a new `connectors` guide covers sign-in, and `scripts/uat/assistant-cases.json` gets a case for "add the Jira
connector". Console changes need the docs-review pass.

## Open decisions (the maintainer's)

- **A. Decided in direction 2026-12-02:** stdio servers run as written, in a container by default or on the host by explicit
  opt-in (decision 1). To confirm: is the host runner built in the first slice, or after the container runner? Proposed:
  container runner first, host runner in the same slice only if `bwrap` is present.
- **B. Cache volume.** Proposed: one named volume per server, never shared, removed with the server. Alternative: a build step
  (smaller trust surface, slower to add, no benefit for the common case).
- **C. Microsoft 365.** Which route: a Microsoft-published server (needs checking what is documented and its licence/consent
  terms), a community npx server, or leave it until per-person OAuth exists? Consent for mail and files is the broadest of
  any connector.
- **D. Catalog scope for the first release.** Proposed: Slack, Atlassian, GitHub, Linear, Notion, PagerDuty, Jenkins, Microsoft
  Learn; Datadog and Microsoft 365 once their endpoints and sign-in are confirmed.

## Not in this note

MCP resources and prompts, a catalog fed from the public MCP registry, sharing a server session between calls, running a
connector for a whole organisation as a hosted service (the SaaS direction), and any connector that needs a desktop.
