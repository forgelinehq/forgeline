# 066: The Copilot CLI as the agent, on the server

Status: accepted 2026-12-15 by the maintainer ("work on all of it"); building. Follows notes 053 and 059.

## Why

A maintainer using Forgeline at work, where the model is GitHub Copilot, reported over several days that the assistant is "not an
agent": it prints `{"tool": ...}` as its answer, stops after one lookup, mixes up service names, fails with "copilot failed:", and
needs "continue" again and again. The same assistant on the maintainer's other instance, where Claude Code is the agent (note 053),
passed 18 of 18 long, negative and break-in-the-middle evaluation cases (2026-12-14).

The difference is architectural, not the model. The `copilot` backend runs the CLI once per step with **no tools and no agent
loop**: Forgeline sends one long prompt, reads text, and parses tool calls out of it. Every format slip loses a step. The agent
backends (note 053) run a real harness with native tool calling, its own planning and session, and Forgeline is its tools and
control plane. Copilot already has that path (`copilot --acp`, note 053 slice 3), but only **inside the Docker sandbox**. A work
server usually has no sandbox, so people get the weak backend.

## Decision

1. **Run `copilot --acp` on the server itself** when there is no sandbox for the person. Forgeline gives it its tools as an HTTP
   MCP server at the per-run address the Claude Code host mode already uses (`/mcp/engine/<token>`, this machine only), starts it in
   the person's workspace directory with the clean Copilot environment (the server user's login, proxy and CA settings, none of
   Forgeline's own secrets), and resumes the conversation's session. Checked against the real CLI 1.0.114: it advertises HTTP MCP
   and `loadSession`.
2. **The `copilot` backend becomes the agent when the installed CLI can.** If `copilot --help` lists `--acp`, an interactive chat
   runs the agent; otherwise, or if the agent cannot start, it falls back to the old text mode, and says so once. A setting,
   "Use Copilot in text mode", forces the old way. Background runs of agents and workflows keep the old way: nobody is there to
   answer a card.
3. **The agent's own tools are denied unless the person has the server's host** (note 053, host mode). Without it, Copilot may
   use only Forgeline's tools: lookups, plans, questions and cards, each with its own role checks, audit and approval. With it,
   its own shell and file tools ask through the same cards, in plan mode they are refused, and autopilot or "host without asking"
   decide exactly as for Claude Code. This is stricter than the old backend, which could never do more but also never did more.
4. **Nothing else changes for security.** Approvals, the audit log, definition pins and untrusted-output handling are as for the
   other backends. The agent never receives the server token, master key or cloud credentials.
5. **A service map** (`service_map`): one read-only lookup that lists the person's services with their cluster, repository,
   running image digest and tag, so the agent starts from real names and does not guess ("snap", "vib", "irsvc") or read the
   `latest` tag instead of what runs.
6. **Evaluation covers it.** `scripts/uat/assistant-cases-hard.json` runs against every backend; the Copilot agent must pass the
   cases Claude Code passes before this note is called done.

## Not in this slice

- Antigravity or Codex on the host (only the container, as before).
- Copilot's own subagents, skills and custom agents (`.github/agents` is not loaded).
- Streaming Copilot's reasoning to the person.

## Checked

2026-12-15, before the pull request:

- Tests (`make ci`, race detector): the Copilot agent on the host with a fake CLI that speaks ACP and HTTP MCP, its own tools
  asked for and refused, the launch deny rules, the text-mode fallback with a reason, no fallback after Stop, the sandbox-on
  case staying in text mode, an unreachable tool address, background runs staying in text mode, and the service map.
- Mutations (a rule removed, the test must fail): launch deny flags, sandbox check, tool-address probe, stop-then-fallback,
  background-run routing, and in the service map the digest comparison, name filter, access switch, tag attachment and task count.
  All were caught; the stop-then-fallback and background-run ones were first missed and a test was added for each.
- A real run: the installed Copilot CLI 1.0.114 as the agent on a throwaway server with a fake AWS, hard evaluation cases:
  15 of 18 passed. The three others were the fake AWS lacking Inspector and ECR, with correct "could not read" replies that a
  pattern written for a straight apostrophe missed, and a reply of "2" to a queue count where the case wanted the word queue;
  both patterns were widened.
- Not verified: the service map against real ECS and ECR (only fake and recorded calls); the Copilot agent on a real work
  instance; two chat tabs in a real browser; the CLI's own warning about an unfinished tool call after a stopped run, which
  shows in the reply, ahead of the answer.
