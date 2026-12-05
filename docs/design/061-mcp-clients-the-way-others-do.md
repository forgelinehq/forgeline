# 061: Adding an MCP server the way other clients do

Status: **accepted 2026-12-05; slice 1 (add by address) built.** The maintainer's correction: Forgeline's connectors kept
breaking because features were built before looking at how the major MCP clients behave, and a person should give an address,
not choose an authentication type.

## What the major clients do (researched 2026-12-05)

- **MCP authorization specification (2025-11-25, 2026-07-28):** a client sends a request without credentials; a 401 carries
  `WWW-Authenticate: Bearer resource_metadata="…"` (and may name a `scope`). The client reads the protected-resource
  metadata, finds the authorization server, reads its metadata, and registers: **client ID metadata documents** first when
  the server advertises `client_id_metadata_document_supported`, then a **pre-registered** client, then **dynamic client
  registration** (deprecated in 2026-07-28 but still what most servers offer), and asks the person only when none works. It
  uses PKCE and names the resource. Without the header it falls back to the well-known addresses.
- **VS Code:** adds a remote server from its URL, gets the 401, discovers and registers by itself (dynamic registration,
  then a client-credentials fallback), or takes `oauth.clientId` in the configuration.
- **Claude Code:** `claude mcp add --transport http <name> <url>`; OAuth starts from `/mcp` › Authenticate; a vendor that does
  not register clients takes `--client-id` (and `--client-secret`, `--callback-port`); fixed headers are a separate option.
- **MCP Inspector (the MCP TypeScript SDK):** the same sequence, and it asks for every scope the server advertises.

None of them asks the person which authentication type the server uses.

## What Forgeline did wrong

It made the administrator choose "token" or "OAuth" and kept a hand-written catalog of which is which. Besides that: a callback
limit rejected Atlassian's 2,300-character code (#316); read-only scopes and a refusal of write tools worked against the
point (#318); the argument checker refused ordinary shapes (#317). Each was found by testing the real server late.

## Decision

1. **Add by address (built):** `POST /v1/mcp/probe` sends the one unauthenticated request and says what it found:
   `none` (it answered), `oauth` (with `registration` `automatic` or `client_id`, the advertised scopes and the host that
   signs people in) or `token` (Bearer or Basic, no sign-in page). Settings › Connectors › **Add by address** shows the
   finding in words and asks only for what is missing: nothing, a client id for a vendor that does not register apps, or a
   secret holding the credential. The sign-in prefers the scope the server names when it refuses the first request.
2. **Checked against real servers on 2026-12-05:** Atlassian (both addresses), Notion and Linear: OAuth, registers itself.
   Slack, GitHub and PagerDuty: OAuth, needs the administrator's own app. Microsoft Learn and DeepWiki: no sign-in. A name that
   does not resolve: a clear error.
3. **Next (not built):** client ID metadata documents (needs a public address for Forgeline, which a laptop does not have, so
   only when a public URL is set); a catalog entry that is only a name and an address, with the finding doing the rest;
   per-person sign-in (note 060 slice 5); the "whatever an administrator has allowed, it may do" audit of other areas
   (CLAUDE.md, fourth change).
4. **Process:** before a connector, client or protocol slice, read the specification and how two or three major clients
   behave, and try the real server with a script before writing the console. This note is the example.
