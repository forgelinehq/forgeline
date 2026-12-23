# 070: Choosing the harness and model of a chat

Status: built (2026-12-23).

## Why

The assistant could run on Forgeline's own loop, Claude Code, Copilot, Codex or Antigravity, but only as one setting for
everyone, changed by an administrator. People used to coding agents expect to pick the harness and the model where they
type.

## Decision

- Two lists under the message box: harness and model. The administrator's setting stays the default.
- Only what is set up is offered: a stored key or token for the sandbox, a program on the server for administrators
  (it runs with the server user's login), and whatever the administrator chose for everyone.
- The choice travels with one message (`harness`, `model` on `POST /v1/assistant/runs`). The server checks it against the
  same list and refuses anything else. Agents, workflows and schedules keep the configured setting.
- A model is one of the listed ones. Copilot has its own list that Forgeline cannot read, so a name may be typed; it is
  held to letters, digits and `._:-` because it goes on a command line.
- The browser remembers the choice per chat and uses the last one for a new chat.
- A program keeps its own session. When a chat changes harness, the old session is dropped and the new program is given
  the conversation as text.
- The audit entry of each message names the harness and model.

## Trust

Nothing new runs without the permissions that already apply: cards, autopilot's floor, the sandbox and the audit log do
not depend on which harness answers. What changes is that a developer can send a chat to another model provider than the
default, among those an administrator has already given a key to.

## Not included

The harness of an agent or a workflow step. Agents already choose their model.
