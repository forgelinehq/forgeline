---
title: Updates
parent: Guides
nav_order: 48
---

# Updates

A Forgeline server can update itself from the project's releases on GitHub. Off until an administrator chooses a
channel; it waits until nothing is running; the download is checked; the old program is kept; and a version that cannot
stay up is undone.

Use it for servers you do not want to babysit: a workstation, a Raspberry Pi, a team server. A server in a container
updates by pulling a new image instead.

## At a glance

| | |
| --- | --- |
| Where in the console | **Settings → Workspace → Updates** |
| Command line | `forgeline update [--check] [--channel stable\|edge]` |
| Needs | Nothing to set up. The server must be able to write beside its own program, outside a container, on Linux or macOS |
| Design | [Note 058](../design/058-self-update.md) |

## Who can do what

| Action | Minimum role | Extra rule |
| --- | --- | --- |
| See the page, choose a channel, check, update now | Administrator | Each is in the audit log (`settings.updates`, `update.check`, `update.apply`) |

## Channels

| Channel | What it follows | Use it for |
| --- | --- | --- |
| **Off** (the default) | Nothing | Updating by hand |
| **Stable** | Tagged releases, such as `v0.2.0` | Servers that should change rarely |
| **Edge** | The newest commit of `main` whose CI passed, published as a rolling `edge` pre-release | Servers that should follow the project closely, such as the maintainer's own |

It never goes backwards, never takes a pre-release on the stable channel, and never tries a version again that could not
stay up.

## How it works

1. **Check.** Every six hours (or **Check now**) it asks GitHub what the channel offers. The page shows the newest
   version and when it looked.
2. **Update.** Either you press **Update to …**, or, if you ticked *Update by itself, when nothing is running*, it
   updates when no pipeline run is queued or running and no assistant answer is being written. If something is running,
   **Update now** asks before it stops it (running work fails, as with any restart).
3. **Download and check.** It downloads the file for this operating system and processor from the release, and checks it
   against the release's `SHA256SUMS`. Anything that does not match is thrown away.
4. **Swap and restart.** The old program stays beside the new one as `forgeline.previous`, the new one is put in place in
   one step, and the server restarts itself into it with the same arguments. The page reloads when the server is back.
5. **Prove it.** For the first minute the update counts as unproven. If the new program stops before then, the next start
   counts an attempt; after two failed starts the previous program is put back, the bad version is remembered and never
   tried again, and the server starts as before.

## What it trusts

The checksum comes from the same GitHub release as the program. It catches a damaged or incomplete download; it does
not protect you if someone can publish a release in the project's repository, so keep it off, or on a channel you trust,
for anything that matters. A signature is a later step.

## When it cannot update itself

The page says why, and offers the command to run by hand:

| Reason | What to do |
| --- | --- |
| It runs in a container | Pull the new image |
| It is a development build, or built with local changes | Install a release with `install.sh` (`--edge` for the newest build of main), or update by hand |
| The folder of the program is not writable by the server's user | Make it writable, or update by hand |
| Windows | Update by hand |

## From the command line

`forgeline update --check` says whether a newer version exists. `forgeline update` downloads it, checks it and swaps it
in; restart a running server to use it. Use `--channel edge` to follow `main`.

## Troubleshooting

| Symptom | Likely cause |
| --- | --- |
| "choose a channel first" | The channel is Off. |
| Update by itself never happens | Something is always running, the server cannot write beside its program, or *by itself* is not ticked. |
| "was tried before and could not stay up" | That version failed after an update and is skipped. A newer one will be tried. |
| "does not match its checksum" | The download was damaged. Check again later. |
