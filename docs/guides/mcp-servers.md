---
title: MCP servers
parent: Guides
nav_order: 35
---

# MCP servers

An administrator can add an MCP (Model Context Protocol) server so agents and the assistant can use its tools. A **remote**
one is reached by its HTTPS address; a **command** server is a package you run as its README says (`npx -y pkg@1.2.3`,
`uvx pkg==1.2.3`); a **container image** server runs as an image pinned by digest, like a plugin.

Use it when an agent needs a lookup Forgeline does not have: documentation search, a ticket system, a knowledge base.
Every tool starts off. An administrator turns on the ones to use, tools that change or delete things included.

## At a glance

| | |
| --- | --- |
| Where in the console | **Settings → Connections → Connectors** (a card per service) and **MCP servers** (a list, and a page per server with its tools) |
| Needs | For a remote server, its HTTPS address (and a token from Secrets, or a vendor account to sign in with); for a command, an npx or uvx package with an exact version and Docker on the server; for an image, one pinned by digest |
| Catalog | `GET /v1/mcp-catalog` (administrator), the list in the add form |
| Design notes | [042](../design/042-mcp-servers.md), [060](../design/060-local-mcp-launchers-and-connectors.md) |

## Who can do what

| Action | Minimum role | Extra rule |
| --- | --- | --- |
| See, add, change, remove a server | Administrator | |
| Read its tools, turn tools on | Administrator | |
| Use a turned-on tool in an agent | Developer | The tool must be in the agent's tools |
| Use it from the assistant | Developer | Any tool an administrator turned on |

## How it works

1. An administrator chooses **Add MCP server**. A remote server takes a token or header value taken from Secrets (never shown
   again). A local one is a fresh container per call, with no network unless you grant it (all of it, or only named
   hosts) and secrets from the vault as environment variables.
2. **Settings › Connections › MCP servers** is a short list: one row per server with its type, its sign-in, how many of its
   tools are on and when they were read last. **Needs attention** shows the servers that are not signed in, whose sign-in
   broke or whose last read failed. **Open** (or the server's name) goes to its own page, with three tabs: **Tools**,
   **Sign-in** and **Settings**. **Read its tools** shows what it offers. Every tool starts off.
3. On the **Tools** tab the administrator turns tools on, any of them. Tools are in three groups, **Reads**, **Changes
   things** and **Can delete**; the search box and the chips (All, On, Reads, and so on) narrow the list, and **Turn on all
   reads** switches on every tool that only reads in one step (it skips a tool that has a problem, and never turns on one that
   changes things). Each group has its own **Select all** and **Clear**, so you do not tick tools one by one; search or
   filter first and the group buttons act on what is shown (a tool with a problem is skipped, and tools in other groups keep
   their state). Each shows what its server says about it: **reads only**, **changes
   things** or **can delete**. Whatever you turn on, agents and the assistant can use; there is no second approval. The
   audit log records who turned each tool on and marks every call to one that can change things.
4. A turned-on tool is named `mcp_<server>_<tool>`. Agents get it only when you add it to their tools.
5. Arguments are checked against the tool's own schema before the call. Every call is in the audit log, and what the tool
   returns is shown to the model as untrusted data.

### What turns a tool off

| Event | Result |
| --- | --- |
| The server later offers a different description or arguments | The tool turns itself off (and loses your mark) until you read it again |
| You change the server's address, image or command (including its version), or its OAuth settings | All its tools turn off, and an OAuth sign-in is forgotten |

### Local servers

A local server runs as the unprivileged user nobody. Some images (Docker's `mcp/time` and `mcp/fetch`, for example) keep
their program where only root can reach it and fail with `Permission denied`; for those, tick **Run as the image's own
user**. The file system stays read-only, with no extra privileges and the same network.

### Connectors page

**Settings → Connections → Connectors** shows one card per service in the catalog: GitHub, Linear, PagerDuty, Jenkins,
Microsoft Learn, Notion, Slack, Atlassian and Atlassian with an API token (the way scripts connect). **Connect** adds the server for you and, for a service with its own sign-in,
takes you to its sign-in page and back. A token service asks which secret holds the token; Slack asks for the client id of
the app you registered and the secret that holds its client secret (Slack's MCP server accepts only an app internal to your workspace or
published in its directory, signs in as the person, and needs the redirect URL `https://<console>/v1/mcp/oauth/callback` on the
app; Forgeline asks for search, channel history, channel and user lists, and `chat:write` to post messages; no direct messages); Jenkins (built in, below) asks for your Jenkins address and the secret holding `user:api-token`. Connecting
gives access to nothing: **Manage tools** opens MCP servers, where every tool starts off. **Slack and both Atlassian cards are marked
"not yet tested"**: their addresses come from the vendors' pages, but nobody has completed a sign-in with them yet, so they
may need a fix.

### Jenkins, built in

Jenkins is reached by tools Forgeline has itself, not by an MCP server, so it works on **any Jenkins version** (checked on
2.346.3 from 2022) and nothing is installed on Jenkins. On **Connectors**, press **Connect** on Jenkins, give its address
(with its path if it has one; `http://` is accepted on your own network) and a secret holding `user:api-token`: the Jenkins
user name, a colon, and an API token made on that user's page. Forgeline builds the login header itself, so no base64.
The server is of kind **built in** and has six tools: `status`, `list_jobs`, `get_job`, `get_build`, `build_log` (the last
lines only; at most 2000) and `queue`. Every one only reads, each starts off, and a job name can only name a job: slashes
for folders, nothing that leaves the job's address. Forgeline must be able to reach Jenkins from where it runs. Starting or
stopping a build is not offered yet (it will wait for approval cards, note 060 decision 4).

### Start from a known server

In **Add MCP server**, the **Start from a known server** list fills in the address and how it signs in for GitHub, Linear,
PagerDuty, Jenkins (your own, through its MCP Server plugin), Microsoft Learn and Notion. It only fills in the form: you still
choose a token from Secrets, press **Add**, read its tools and turn each one on. Notion signs in with OAuth (below). Slack and
Atlassian can be added but are marked not yet tested. Each entry's address was checked against the
vendor's own documentation on the date in the catalog; change the address in the form if yours differs (PagerDuty's EU
accounts, your Jenkins).

### Add by address

On **Settings › Connectors**, **Add by address** takes only the server's address (the MCP endpoint, usually ending in `/mcp`).
Forgeline sends one request without credentials, as other MCP clients do, and tells you what it found:

- **No sign-in needed**: it adds the server.
- **A sign-in page**: it registers itself with the vendor where the vendor allows (Atlassian, Notion and Linear do) and sends
  you to sign in. Where it does not (Slack, GitHub, PagerDuty), it asks for the client id of an app you made, and the client
  secret from Secrets if the vendor gives one.
- **A token or header**: it says whether the server wants a Bearer or a Basic credential and asks which secret holds it.

Tick *This server is on my own network* for a plain-http address. Nothing is added until you press the button.

### Signing in with OAuth

Some servers (Notion, Atlassian, Slack) have no token to paste: you sign in on the vendor's own page. Choose **Sign in with
OAuth** under *How it signs in*, add the server, then press **Connect** on its row or on its page.

- Forgeline reads how the server wants to be signed in to, registers itself with the vendor where that is allowed (Notion
  does), and sends you to the vendor. It uses PKCE and names the server the token is for. A vendor that needs an app you
  create (Slack) takes its client id, and its client secret from Secrets.
- The sign-in is **one shared connection**: an administrator signs in once and Forgeline uses it for everyone who may call
  the server's tools, so the vendor sees that one account. Every call is still in the audit log with who asked. Signing in
  per person comes later.
- The access and refresh tokens are kept in the vault, never shown, logged or given to a model, and are renewed by themselves.
  If the vendor revokes the sign-in, calls fail with "sign in again", the server's page says why, and **Sign in again** fixes it.
  **Disconnect** (and removing the server) makes Forgeline forget the tokens; revoke the app at the vendor too if you want it gone there.
- You must open the console at the address people use (the sign-in comes back to it), and it must be reachable by your browser
  from the vendor's page.

### Command servers (npx, uvx)

Most MCP servers are shipped as an npm or Python package with a one-line command in their README. Choose **Command**,
paste the command and Forgeline runs it for you:

- `npx -y @modelcontextprotocol/server-memory@2.2.2` or `uvx mcp-server-time==2026.11.27`. The command is run as written,
  **without a shell**. A package needs an **exact version**; `latest`, ranges and git or URL packages are refused, so an
  update is a change you see (change the version and save: the old process stops and the tools turn off until you read them
  again).
- **In a container (the default).** A pinned Node or uv image runs the command, read-only, as the unprivileged user, with
  limits. The only network it has is the package registry (`registry.npmjs.org`; `pypi.org` and `files.pythonhosted.org`)
  and any **hosts** you list, through Forgeline's proxy; or tick the whole network. A cache volume per server keeps the
  download, so only the first start is slow. npm install scripts are off unless you tick **Let npm run the package's install
  scripts**.
- **On this machine.** For a server that needs the machine itself (local files, a browser). It runs as the Forgeline user in
  its own folder (`<data>/mcp/<id>`) with an empty environment: only the secrets you name reach it, not Forgeline's own
  settings or cloud credentials. When `bwrap` is installed it is wrapped so the rest of the machine is read-only. It is off
  unless whoever starts Forgeline sets `FORGELINE_MCP_HOST_RUNNER=1`, and only an administrator can choose it. It can read
  whatever the Forgeline user can read; use the container unless you need this.
- The process **stays running** between calls and stops after ten idle minutes. Removing the server deletes its cache.

### Private addresses

A remote server on a private or cloud-internal address is refused unless you tick **It is on a private network**.
Redirects are never followed.

## The config file, and asking the assistant

Servers can be written as a config file, the way Claude Code (`.mcp.json`) and VS Code or Copilot (`mcp.json`) write them, so
a file from either works here and an export works there. On this page, **Config file** shows your servers as one; edit it,
press **Check** to see what would change, then **Apply and test**.

```json
{"mcpServers": {
  "docs": {"type": "http", "url": "https://mcp.example.com/mcp", "headers": {"Authorization": "Bearer ${secret:DOCS_TOKEN}"}},
  "time": {"command": "uvx", "args": ["mcp-server-time==2026.11.27"], "env": {"API_KEY": "${secret:TIME_KEY}"}}}}
```

- A credential is never written in the file: a header or environment value names a secret from **Settings › Secrets** as
  `${secret:name}`. A literal value is refused, so a file pasted into a chat or committed to a repository carries nothing to steal.
  Variables that are not secrets cannot be set from the file yet.
- What the common format has no place for (the runner, network hosts, OAuth, whose account) goes in an optional `"forgeline"`
  object that other clients ignore. A server made as a local image or a built-in connector is not in the file; edit it here.
- A file adds and updates; it never removes a server. One wrong entry refuses the whole file and changes nothing. Changing a
  server's address or program turns its tools off, as editing it does.
- **Apply and test** starts each program (or calls each remote server) and says how many tools it offers. Every tool starts off:
  you turn on the ones you want, as before.

An administrator can ask the assistant instead: "add the DeepWiki server", or paste a file. It reads and writes the same file
through the API (`GET` and `POST /v1/mcp/config`), shows you the exact request and waits for your answer (autopilot answers it
if you switched that on), tests each server, and then asks which tools to turn on. It never sees a secret's value and is told
to ask you to add secrets yourself. A developer's chat cannot do this: the role is the person's.

Checked 2026-12-07: tests for the format, a literal credential, an unknown secret, an all-or-nothing file, a server made another
way, an export that is applied again unchanged, and the assistant's path (each fails when its check is removed); in a browser
against the real DeepWiki server (3 tools, all off). **Not checked:** a local program started from a file on the host runner
(the container runner is only tested with a stand-in), a real model writing the file, a server that needs OAuth.

## Each person's own account

For a server that signs in with OAuth, an administrator chooses **Whose account** on its Settings tab:

- **One shared connection** (the default): an administrator signs in once and everyone uses it.
- **Each person can link their own**: a person connects theirs under **My connections** (user menu). The assistant uses it
  when that person asks, so the service shows only what they may see. Agents, workflows, schedules and runbooks keep the
  shared connection.
- **Each person signs in with their own account**: there is no shared connection. A person who has not connected is told to,
  and an agent or an unattended run cannot use the server.

A person's sign-in is stored under their name in the vault, is not in the secrets list and cannot be read by another person,
administrators included. A call never falls back to the shared connection or to someone else's when a person has no link of
their own. Disconnecting, removing the server, or removing the person deletes the link. Every call is audited with the person
who asked. Tests break each of these rules (a person's token used by an agent, by an unattended run, by another person, or
kept after removal) and fail. **Not checked:** a real vendor's per-person sign-in (only a stand-in sign-in server), several
people at once on a live server.

## Security model

- Every tool starts off. What an administrator turns on, writes and deletes included, runs without a second approval, and each such call is marked in the audit log.
- A tool's definition is pinned when it is turned on.
- A command server needs an exact package version, runs in a container by default, and a program on this machine gets a
  scrubbed environment and is off unless the person running Forgeline turns it on.
- Local servers run with a read-only file system, no extra privileges, and no network unless granted.
- Secrets come from the vault and are never shown again.
- Results are untrusted data for the model; every call is audited.
- The assistant gets every tool you turn on, for developers and above. There is no separate switch on the server.

## Limits and verification

At most 30 servers, and the first 200 tools of a server are kept.

{: .warning }
**Checked against real servers on 2026-11-13** ([test note](../testing/2026-11-13-mcp-servers.md)): two public remote
servers and real local servers in containers, with a real model, on the maintainer's Raspberry Pi. Servers that do not
mark their tools read-only (DeepWiki, for example) can have a tool turned on like any other.

{: .warning }
**Command servers (npx, uvx) checked on 2026-12-02** ([test note](../testing/2026-12-02-stdio-mcp-servers.md)): a real
`uvx` and a real `npx` server in containers on the Pi, called by an agent with a real model. Not yet checked: the console
form in a browser and the host runner with a real program.

{: .warning }
**The list and the server page (note 062, slice 2) were checked on 2026-12-06** on a local server as an administrator, against a
stand-in MCP server with eight tools (reads, writes and a delete): the list and its Needs attention filter, the tool groups, the
search, the chips, **Turn on all reads**, and a single switch with a search active. **Select all and Clear (2026-12-08) are tested in the list logic and checked in a browser against a stand-in server with 53 tools (the page stays where it is after each switch).** **Not checked:** a real vendor's tools, the
UAT instance, a phone, and the Sign-in and Settings tabs (written, not opened in a browser).

## Troubleshooting

| Symptom | Likely cause |
| --- | --- |
| A tool cannot be turned on | Its name has characters Forgeline does not pass on, or its arguments use JSON Schema Forgeline cannot check (an unknown type). What a tool does is never the reason. |
| A tool turned itself off | The server's description or arguments changed; read its tools again. |
| All tools are off after an edit | Changing a server's address, image or command turns all its tools off. |
| A command server says it needs an exact version | Write `name@1.2.3` for npx or `name==1.2.3` for uvx. |
| A command server is slow the first time | It is installing the package; the next start uses the cache volume. |
| A command server cannot reach its API | It only reaches the package registry; add the API's host under **Hosts**. |
| The host runner is refused | Start Forgeline with `FORGELINE_MCP_HOST_RUNNER=1` if you accept it. |
| A local server fails with `Permission denied` | The image keeps its program where only root can reach it; tick **Run as the image's own user**. |
| A local server with a host list always runs out of time | See `FORGELINE_EGRESS_PORTS` in [Get started]({{ '/get-started/' | relative_url }}#server-settings). |
| A call says "sign in again" | The vendor revoked the sign-in or it cannot be renewed; press **Sign in again** on the server. |
| Connect says the server does not say how to sign in | It uses a token instead; choose **A token from Secrets**. |
| A remote address is refused | The console says `refused: ... is a private or reserved address (tick "private network" for a server on your own network)`; tick **It is on a private network**. |
| Adding a 31st server fails | "at most 30 MCP servers" (409). |
| A call fails with "the secret ... no longer exists" | The secret the server uses was deleted from the vault; add it again under **Settings → Secrets**. |
| The assistant does not offer the tool | The tool is not turned on, the person is a viewer, or its definition changed and it turned itself off. |

## Related

- [Agents](agents.md)
- [Assistant](assistant.md)
- [People and security](people-and-security.md)
