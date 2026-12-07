# 062: The console, agent first and one place for each job

Status: **accepted 2026-12-06; slices 1 to 6 built in part: Settings search, states, breadcrumb and tabs; MCP servers list and server page; search on the Agents, Workflows, Pipelines and People lists; Chat as a full page with recent chats in the sidebar; a canvas that opens by itself; each person's own connections and a My connections page (note 060 slice 5, with tests that break each trust rule); My activity (read only). Not built: Undo (needs a defined reverse per action), the access and policy page, a detail side panel, the list treatment for Providers, Resources, Services, Guard and Memory.** The maintainer's complaint, after looking at every page of the Pi instance:
the pages put all their information in one scroll with equal weight (the MCP page lists every server and every tool at once),
the arrangement wastes the screen, and the assistant is a drawer. They asked for a better arrangement for every page, a
**Chat** in the sidebar with sessions, a visual canvas of what the assistant is doing and configuring, and a design in which
people configure and run whatever an administrator has allowed, for one person or many (like Copilot or Claude Teams), with
sessions and MCP connections that differ from person to person.

Mockups (a design canvas, 14 boards) are kept by the maintainer and are not in the repository. This note is the decision and
the build order.

## What was seen (live, 2026-12-06, 15 pages)

- Three layers of navigation: a space in the sidebar, a tab row under the header, and on Settings pages a third menu with
  about 25 entries. Settings is also a hub page that lists the same entries.
- Lists inside lists. Settings › MCP servers shows each server as a tall card with every tool under it. Memory is one scroll
  of four sections. Providers pins a long call log beside its cards.
- Cards of equal weight with small text: Agents is 17 identical cards, most "No description"; Workflows mixes real flows with
  test leftovers; Resources repeats one red error block; Services is a grid of zeros and spinners.
- About half the width is used on wide screens; the rest is empty.
- Status (not signed in, tools not read, failing) is found only by opening a page.
- The assistant is a side panel with a history button. A long answer scrolls past and nothing shows what it read or changed.

## Decisions (proposed)

1. **One level of navigation.** The sidebar holds places; tabs hold views inside a place; a detail opens beside the list (or
   as its own page with tabs). Settings becomes one searchable hub of four groups with a state on every row (for example "2
   need sign-in"), with no second menu. Related pages become tabs of one page: Connections holds Connectors, MCP servers,
   Secrets and Registries.
2. **List, then detail.** A list is a table with a status per row and filters (All, On, Needs attention). Selecting a row opens
   a panel beside it; opening it fully gives a page with tabs. MCP servers: the list shows sign-in, tools on of total and who
   uses it; a server's page has **Tools** (searchable, grouped Reads, Writes, Deletes, a switch per tool, "turn on all
   reads", a "definition changed" warning), **Sign-in**, **Settings** and **Activity**. The same shape applies to Agents,
   Workflows, Pipelines, Resources, Services, Guard, Providers, Memory and People.
3. **Chat is a place, a full page like claude.ai.** A "New chat" button and the recent sessions (with a state dot) sit at the
   top of the sidebar. The page is a centred conversation with the composer at the bottom, the mode (Ask, Plan, Autopilot),
   the connections in use and the model under it. The existing side panel stays for quick questions on another page and
   opens the same session in full.
4. **The canvas opens by itself when it helps.** It is closed by default. When the assistant has a graph, a diff, a form or a
   built view to show, it opens beside the conversation (the conversation narrows), shows the nodes it is working on with a
   state each (planned, working, done), and can be closed or kept as a tab. Clicking a node opens that thing's own page. It
   reuses the graph code of the workflow and cloud canvases (`ui/lib/canvas.js`, `agraph.js`), not a new engine.
5. **Rights.** Effective rights are what an administrator allowed, limited to what the person's own account can do. Inside
   that a person and the assistant act at once, with an audit line and an Undo where the change can be reversed. A
   confirmation appears only where an administrator chose "ask first" for an action. This is CLAUDE.md's fourth change
   applied to the console: no warnings of the kind "this bypasses approvals". Solo use is the same model with the
   administrator and the person being one: the policy layer is implied and there is nothing to approve.
6. **Personal and shared connections** (the identity modes of note 060 decision 3, unchanged): a personal connection is the
   person's own sign-in, used when they are the asker; a team connection is one account an administrator set up. An
   unattended run (schedule, workflow trigger, alarm) uses only team connections and never a personal token. A person
   sees four tabs on Connections: Yours, Team, Available to add (allowed, not yet linked), Not allowed (with Ask an admin).
   They choose which tools they use inside what policy allows.
7. **Access and policy page (administrators).** One table of connectors: available to (everyone, a group, nobody), sign-in
   (each person, shared account), tools (reads, reads and writes, choose), ask first for (nothing, deletes, a named
   action). Also who may add servers by kind (remote address, command in a container, command on this machine: unchanged,
   administrators only) and budgets per person and per team. Groups come from SSO (existing) or are made by hand.
8. **Activity.** One stream of what people, agents and the assistant did and what needs a person, each line with who asked,
   who did it, under whose account, what changed, cost and Undo. A person sees their own and what was shared with them;
   administrators see all and can export. It builds on the audit log (no new store) and the notifications of note 056.
9. **A command palette that can ask.** Ctrl K keeps finding pages and adds "Ask the assistant" and actions. The assistant may
   answer with a view it builds (for example why a run failed, with the cost and the log) that can be pinned to Home or
   shared. A built view is a normal read-only page made from existing data, never one that acts by itself.

## Build order (each is its own pull request)

1. **Shell and Settings hub.** One navigation level; Settings hub with search, groups and states; Connections as one page
   with tabs. No API change. Needs the console CSS, the smoke script and the docs-review pass.
2. **List and detail.** MCP servers first (list, server page, Tools tab), then Agents (table and panel), then the rest.
   Archive filters hide test and old items instead of deleting them.
3. **Chat as a place.** Sessions in the sidebar from `/v1/assistant/conversations`, the full-page chat (the full-page mode
   exists from note 059), the mode and connection chips.
4. **Canvas that opens by itself.** The assistant's tool calls and proposals produce nodes (a small, typed event on the run
   stream); the canvas draws them and follows the run; Undo and Audit link to existing records.
5. **Personal connections and the policy page** (note 060 slice 5). Needs the maintainer's yes on the open decisions below.
6. **Activity and built views.** The stream, Undo where a change is reversible, pin and share.

Slices 1 and 2 touch only the front end and the documentation. Slice 3 needs no new trust decision. Slices 4 to 6 change what
a person can do, so each starts with a short check against note 005 (threat model) and a test that breaks the rule it adds
(for example a personal token read by another person must fail).

## Not decided

- **A. Undo.** What can be reversed: turning tools on or off, agent and workflow edits and connections can; a message already
  sent to Slack or a merged pull request cannot. Proposed: Undo only where Forgeline holds the previous state, and say so
  on the line otherwise.
- **B. Sharing a session.** Private by default. Proposed: share by link with people in the same workspace, read only, with
  the connections they themselves have (a shared session never carries the sharer's tokens).
- **C. Groups without SSO.** Proposed: administrators make named groups by hand; SSO groups are used as they are when SSO is on.
- **D. The Pi and UAT.** The pages above were seen on the Pi; the mockups use invented rows. Each slice is checked on the UAT
  instance with the `feature-uat` skill before its guide is called done.

## Not checked

Nothing here is built or tested. The MCP tool list in the mockups comes from the page code: the two servers on the Pi were
not signed in, so their tools were not seen live. The pages not walked (Runbooks, Traces, Evals, Infrastructure, Kubernetes,
Library, Schedules, Missions) are assumed to follow the same pattern and are looked at when their slice is built.
