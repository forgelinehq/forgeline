# 059: What the assistant is built on: base skills, layered instructions, skill and plugin bundles

Status: **accepted 2026-12-02** (the maintainer confirmed all four points under "To confirm", and the order). The maintainer asked for research on how the leading assistants do it
("base skills and instruction already applied to the base assistant, and on top of that the user can add their own or
custom skills, or from the market or GitHub"), and for it to be "as good as, or better than, OpenClaw or anything in the
market". Slices are built in the order at the end; each one says what it proved.

## Why

The assistant fails in demos in the same way each time: it stops and says "you do it" (a runbook it could have written), it
stops on the first missing thing, it reports a table of "not checked" as if it were a result. Fixing each case with another
hand-made tool has not worked. Two audits explain why, one of our code, one of how Claude Code, GitHub Copilot, Codex,
Gemini CLI, OpenClaw, Cursor, Goose, Cline, Warp and Kiro are built (sources at the end).

## What the strong assistants share

1. **A few general tools plus MCP**, not a tool per task. Narrow tools are loaded on demand (Claude Code defers MCP schemas
   behind tool search; OpenClaw has `skills_search`).
2. **Layered plain-text instructions** converging on `AGENTS.md` (Copilot, Codex, Cursor, Gemini and Claude Code all read it):
   organisation, personal, project; the closest file wins; subdirectory files load only when touched; size is capped
   (Codex 32 KiB, Claude Code advises 200 lines).
3. **Skills as the open `SKILL.md` format** (Claude Code, Copilot, Codex, Gemini, Warp, OpenClaw), with *progressive
   disclosure*: only name and description are always in context (a budget: Codex 2% of the window, Claude Code 1,536
   characters per entry, OpenClaw a character cap with a search fallback), the body loads when the model or the person
   invokes it, and linked files and scripts load or run only when needed. Scripts are executed, not read.
4. **Plugins as a manifest that bundles** skills, commands, subagents, hooks and MCP servers (Claude Code, Codex, Gemini,
   OpenClaw), validated (`claude plugin validate`), versioned, namespaced (`plugin:skill`), with secrets kept out of the file.
5. **Modes, allow/deny rules, a sandbox, and admin-managed policy above the user's.** Sub-agents inherit the parent's limits.
6. **Subagents** keep noisy work out of the main context and run in parallel or the background.
7. **Hooks** enforce what instructions only ask for.
8. **Memory as plain files** with compaction before the window fills and a flush of durable notes first.
9. **Self-extension that is scoped, announced and reversible** (OpenClaw Skill Workshop: private until published, old version kept).
10. **A way to check their own work.** Claude Code's own guidance names "said done, wasn't" as the main failure when the
    agent has nothing to check against, and recommends measuring a skill against a run without it.

## Where ours is behind (from the code, not from belief)

| Gap | Evidence |
| --- | --- |
| The assistant cannot see or use skills | Skills reach only agents, each inlined whole (`compose`). No skill list, no way to load one, no matching |
| Skills are one 8 KB text | No frontmatter, no reference files, no scripts, no import from GitHub; a market package's skills reach agents only |
| No layered instructions | No organisation, project or personal instruction text for the assistant; org memory shows as a 2 KB file index |
| Three base prompts | API, Claude Code engine and ACP/Copilot each get different text, so behaviour differs by backend |
| 55 hand-made tools, about 22 KB sent every turn, on the API path twice | No tool search; hiding is by role, not by relevance |
| Nothing tells it to check its work | No "definition of done", no dry run of what it built, told not to poll runs |
| No test of the assistant itself | Evals exist for agents only; its tests use stand-in models, so quality is found in demos |
| No parallel work, no hooks | `ask_agent` blocks, calls are serial; the engine disables hooks; deny is per tool name only |
| Shallow memory | 8 notes, 1.5 KB, ranked by word overlap |

## Proposal

**1. Measure first, and fix the base.**
- An *assistant eval suite*: real prompts (the Jenkins disk check, "write a runbook", "find why this run failed", "what is in
  my projects folder") with checks on what it did, not only what it said, run against the real model on the UAT instance and
  kept as the regression bar for every prompt or tool change. Each skill and instruction added later is measured against
  the same prompts with and without it.
- **One base prompt**, built in one place for every backend, with the console map generated from the navigation so it does not
  go stale, and a short "how you work" section: use the general tools and the console API before saying you cannot; build
  what is missing; run what you built and read the result before saying it is done; report what you could not check.

**2. Skills in the `SKILL.md` format, for the assistant and for agents.**
- Format: a folder with `SKILL.md` (frontmatter `name`, `description`, `when_to_use`, `allowed-tools`,
  `disable-model-invocation`, `requires` for what must be connected) and optional `references/`, `scripts/`. Existing skills
  convert with no loss. Import and export are the same format other tools use, so a skill from a GitHub repository or
  another assistant works.
- Progressive disclosure: the assistant's prompt carries a budgeted index (name and description); a `use_skill` tool loads
  the body; files load on request; scripts run in the sandbox. A skill that needs a tool the person may not use is not
  offered.
- **Built-in base skills shipped in the binary and versioned with it**, loaded for everyone: writing and testing a runbook,
  a pipeline, a workflow, a blueprint, reading a failed run, an incident check, making an AWS change, writing a new skill.
  Written once, covered by the eval suite.
- **Scopes with a fixed order**: built-in, organisation (administrator), personal, plugin (namespaced). A person's skill never
  silently replaces a built-in; it shows as an override.
- **Where custom skills come from**: written by the assistant from a conversation ("make that a skill"), written by hand,
  pasted or uploaded, imported from a GitHub repository, installed from the market.
- **Trust**: an imported skill is shown whole, pinned to a content hash, never updates by itself, its `allowed-tools` are
  listed before it is turned on, and an organisation skill needs an administrator. OpenClaw's marketplace had hundreds of
  malicious skills; the rule here is that a skill is code that steers an assistant holding your credentials.
- **Self-made skills** start private to the person, are announced, keep the earlier version for undo, and are published to
  the organisation only on purpose.

**3. Layered instructions.** One short instruction text per layer, each with a size cap and a preview of the combined result:
built-in, organisation (administrator), personal, and page or project scope. Reads `AGENTS.md` from an allowed GitHub
repository when the person works on it. Closest wins. Kept short on purpose: research found long context files raised
cost without improving results, so the editor warns past the cap and points to a skill instead.

**4. Plugin bundles.** A package gains a manifest that bundles skills (assistant-facing too), instructions, agents,
workflows, MCP servers, custom tools and policy packs as one installable, versioned unit, namespaced, validated before it
installs, with secrets in the vault and a permission summary the administrator reads. Signed packages stay the only
auto-trusted source; the rest are reviewed.

**5. Tools: fewer in context.** Keep the general tools (the console API, shell, AWS, runbooks, cards) always on. Move the
narrow lookups behind a `find_tool` search so the prompt stops carrying 22 KB and each tool twice.

**6. Delegation.** A `delegate` tool for read-heavy work (inspect these four hosts, review these two runs) in parallel, with
the person's permissions and never more.

**7. Hooks and memory, later.** Organisation rules that run before and after a tool (block a pattern, require a ticket
id), and an auto-written memory file with a flush before the summary.

## What stays as it is

Who may do what does not change: a person's own role bounds the assistant; an administrator's own work needs no second
administrator; agents never write runbooks, skills or settings; protected cloud accounts keep their proposals. A skill
can steer the assistant and can narrow what it does, never widen what the person may do.

## Order, and what each step proves

1. Evals and the single base prompt (with the work-checking section). *Proof:* the Jenkins workflow and the "write a
   runbook" request pass on the real model, and the suite runs in CI against stand-ins and on the UAT instance against
   the real one.
2. `SKILL.md` skills with progressive disclosure, the built-in base skills, import from GitHub. *Proof:* the suite scores
   better with the base skills than without.
3. Layered instructions.
4. Plugin bundles.
5. Tool search and `delegate`.
6. Hooks and memory.

## To confirm

- Adopt the open `SKILL.md` format, so skills move between Forgeline and other assistants (recommended).
- Built-in skills ship in the binary and update with Forgeline, rather than being installed from the market.
- Importing a skill from GitHub needs an administrator for the organisation scope, and any person may import for themselves
  with the hash shown.
- The order above.

## Sources

Claude Code: code.claude.com/docs (memory, skills, plugins-reference, hooks, sub-agents, permissions, best-practices);
Copilot: docs.github.com/copilot (custom instructions, agent skills, CLI); Codex: learn.chatgpt.com/docs (build-skills,
agents-md, subagents); Gemini CLI: geminicli.com/docs; OpenClaw: github.com/openclaw/openclaw and docs.openclaw.ai (skills,
memory, security); Warp, Goose, Cline and Kiro documentation. Skills: Anthropic engineering, "Equipping agents for the
real world with Agent Skills" (2025-10-16). Context files: arXiv:2602.11988. ClawHub malicious skills: Koi Security via
The Hacker News (2026-02), Palo Alto Unit 42. Cursor's current documentation moved and could not be read; its column is
unverified. Some pages were cut off while being read; what the pages did not say is not claimed.
