# 063: The MCP config file, and the assistant configuring its own MCP servers

Status: **accepted 2026-12-07 by the maintainer's request; built (one slice).** The request: the assistant should be able to
configure MCP servers for itself, and test local and remote ones, using a config file like Copilot or Claude Code.

## What the others do

Claude Code reads `.mcp.json` (`mcpServers`: `type` http or stdio, `url`, `headers`, `command`, `args`, `env`); VS Code and Copilot
read `mcp.json` with the same entries under `servers`. Both expand `${VAR}` for secrets. Neither stores a credential for you.

## Decisions

1. **Same format.** Forgeline reads either top-level name and writes `mcpServers`. What the format cannot say goes in an optional
   `forgeline` object: runner, network hosts, `allow_scripts`, OAuth, whose account (note 062), private network.
2. **No credential in the file.** A header or environment value is `${secret:name}` (or `${name}`), naming a vault secret; a
   literal is refused and never echoed. The file can be pasted into a chat or a repository. Plain (non-secret) environment values
   are not supported yet; Forgeline stores only secret names for a program's environment.
3. **One set of checks.** The file is turned into the same requests the console sends, and each goes through `checkMCPServer`; a
   file cannot do what the form cannot. All-or-nothing: one wrong entry changes nothing. It adds and updates, never removes, and
   refuses a server made as a local image or a built-in connector.
4. **Testing.** `test` runs discovery on each saved server: a program is started, a remote server called. Tools start off and a
   changed server turns its tools off, exactly as before. Pins and the audit log are unchanged ("(config file)" in the detail).
5. **The assistant uses the API, as the person.** `GET` and `POST /v1/mcp/config` are administrator routes reachable through
   `forgeline_api`, so the assistant has the person's role (a developer's chat cannot), asks the person to approve the exact
   request (or autopilot does), and is audited. The tool's help says to write `${secret:name}` and never to ask for a key. It
   cannot create secrets (`/v1/secrets` stays closed to it): the person adds them.
6. **Not built:** a file on disk the server watches or loads at start (for GitOps); plain environment variables; removing servers
   from a file; per-server tool lists in the file (turning tools on stays a separate step).
