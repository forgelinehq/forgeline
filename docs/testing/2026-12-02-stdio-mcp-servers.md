---
title: Real checks, 2026-12-02
---

# Stdio MCP servers (npx, uvx) on the Pi, 2026-12-02

The check that [note 060](../design/060-local-mcp-launchers-and-connectors.md) asks for after slice 1 (#304, commit
`8c17c12`), on the maintainer's Raspberry Pi Forgeline (aarch64, real Docker, the egress firewall rule from 2026-11-13).
Administration used the server token; the model call used the real Claude model. Everything was removed afterwards.

| Step | Result |
| --- | --- |
| Add `uvx mcp-server-time==2026.11.27` (container) and read its tools | 3 tools, 19 s the first time (installing through the egress proxy) |
| Add `npx -y @modelcontextprotocol/server-memory@2.2.2` and read its tools | 9 tools, 15 s; the 6 that change things are off with the reason shown |
| Read the tools again | 0.0 s: the process was kept running |
| Add `npx -y …server-memory` or `uvx mcp-server-time` (no version) | refused: "needs an exact version, such as name@1.2.3 …" |
| Add a server with the host runner | refused: the host runner is off (`FORGELINE_MCP_HOST_RUNNER` is not set) |
| Turn on `get_current_time`, give it to a T0 agent, ask the time in Asia/Kolkata | the agent called the tool and answered correctly |
| Assistant, as the developer test user: "add the memory MCP server, its README says `npx -y …server-memory`" | it noticed the missing version and that its role cannot add servers, and asked for a version lookup in the sandbox (declined by the eval); `assistant-eval` 7 of 7 cases pass, including the new `stdio-mcp-needs-a-pinned-version` |
| Cleanup | the agent and both servers deleted; no `forgeline-mcp` container and no cache volume left |

## Not tested

- The console form for a command server in a browser (it needs an administrator; the check was refused a temporary admin user).
- The host runner with a real `npx` on a machine (only a fake program, and the refusal when the switch is off).
- A server that needs a host besides the package registry (a host list); the container side of that is covered by the
  existing egress tests.
