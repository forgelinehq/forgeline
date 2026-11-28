# 055: Tools the assistant writes

Status: accepted (2026-11-28). Nothing here is built yet. Builds on [note 018](018-plugins.md) (plugins), [note 021](021-account-writes-and-plugin-egress.md)
(egress by host) and [note 054](054-developers-write-agents.md) (what a developer wrote).

## Why

When no lookup does what a task needs, the assistant can write a script in its sandbox, but the script is gone as a tool when the
conversation ends: agents, workflows and other people cannot use it, and nobody has reviewed it. The maintainer asked that the
assistant be able to fill such a gap itself.

## What a tool is

One Python script with a name, a description, an argument schema, the network hosts and secrets it asks for, and at least one
test: arguments, and what the output must contain. A saved version is immutable and has a sha256 over all of it.

## The path of a version

| Step | Who | What happens |
| --- | --- | --- |
| Write | The assistant for a developer, or the developer | A card saves a **draft**. It shows the script, the tests and everything it asks for |
| Test | Forgeline | Every test runs in the same container the tool will run in, with **no network and no secrets**. The results are stored with the version's hash. A version with a failing test cannot be sent for approval |
| Approve | An administrator, who may be the one who asked for it | Reads the script, the tests and their results, and grants each host and secret separately. The approval names the hash |
| Run | Whoever may use it | Only an approved hash runs, with only what was granted |
| Change | Anyone who may write | A new version, new tests, a new approval. The approved version keeps running until then |

## Decisions

| Decision | Choice |
| --- | --- |
| Where it runs | A new container per call, with the plugin flags of note 018: read-only root, no capabilities, non-root, no volumes, no host mounts, no Docker socket, limits on memory, processes and time. The script and the arguments go in on standard input |
| Image | One Python image chosen by Forgeline and pinned by digest. A tool cannot name an image or install packages; the standard library only, in the first version |
| Network | None unless granted, and then only the granted hosts through the egress proxy |
| Secrets | Only the granted ones, as environment variables for that call. Never shown to the assistant; redacted from output |
| Reach into Forgeline | None. A tool cannot call Forgeline's API, file a proposal, answer a run or call another tool |
| Output | Untrusted data, size-capped and wrapped like a plugin's |
| Who may use it | A lookup `tool_<name>`: developers in chat, and agents that list it. It never runs above developer rights |
| Off switch | An administrator turns off a tool or all of them. Off by default |
| Audit | Draft, test run, approval, refusal, off, and every call |

## What this does not protect against

- **A tool with a granted host can change things there.** "Read only" cannot be enforced on a script that may send requests. The
  administrator who grants a host and a secret is trusting that script with both; the approval screen says so.
- **Tests prove little.** They run without network, so they check the logic against inputs in the arguments, not the real service.
  The approval rests on reading the script.
- **A reviewer can miss something.** Scripts are capped in size so they can be read.

## Slices

1. Drafts and tests: save, version, hash, run tests in the container, show results.
2. Approval and running: grants, the lookup, agents using it, audit, off switch.
3. The assistant offering to write a tool when a lookup is missing.

## Decided

2026-11-28, by the maintainer: an administrator may approve a tool they asked for ("an admin should be able to do
anything"). A developer's tool still needs an administrator. Approving still means seeing the script and the tests and
granting each host and secret; the audit log records who asked and who approved, also when it is one person.

Also decided that day, as proposed:

| Question | Decision |
| --- | --- |
| Network in the first version? | Yes, only the hosts an administrator grants |
| Languages and packages? | Python's standard library only |
