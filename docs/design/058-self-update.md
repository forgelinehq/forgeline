# 058: Updating a Forgeline server by itself

Status: **accepted 2026-12-02** (the maintainer asked for it: "I am running it apart from the Pi in other places, how can we
auto update them? can you add that too").

## The problem

The maintainer's own servers on the Pi and a workstation follow `main` through a script outside the repository (a systemd
timer that builds the latest green commit, swaps the binary, checks `/healthz` and rolls back). Every other machine has
only `install.sh`, which updates when someone runs it again, and the only release is v0.1.0. A server should be able to
update itself, safely, from one setting.

## What it does

| Part | Decision |
| --- | --- |
| Where updates come from | GitHub Releases of this repository, over HTTPS, nothing else |
| Two streams | **stable**: tagged releases (`v0.2.0`). **edge**: a rolling pre-release `edge`, rebuilt by CI for every `main` commit whose CI is green |
| Default | **Off.** An administrator chooses *Off*, *Stable* or *Edge* under Settings › Updates, and whether to apply updates by itself |
| What is trusted | The release's own `SHA256SUMS`, fetched from the same release. This catches a damaged or truncated download; it does not defend against someone who can publish a release. A signature is a later step |
| When it applies | Automatically only when the server is idle (no run queued or running, no assistant run working); *Update now* asks first when something is running, because a restart fails running runs |
| How it swaps | Downloads the file for this operating system and architecture beside the running binary, checks the SHA256, keeps the old binary as `forgeline.previous`, renames the new one into place and re-executes itself with the same arguments |
| If the new one is bad | A pending-update file is written before the swap. If the new binary does not stay up for a minute, the next start counts an attempt; at the third start it puts the previous binary back, marks that version bad (never tried again) and starts it |
| Where it cannot work | In a container (update the image), on Windows, from a directory the server cannot write to, or a development build. The page says which, and offers the command to run by hand instead |

Never a downgrade, never a pre-release on the stable stream, and never a version marked bad.

## Who

Administrators only change the setting or apply an update; it is audited (`settings.updates`, `update.apply` with the two
versions). Updating replaces the code that runs with the server's powers, which is why it is off until someone chooses it.

## The release stream

`.github/workflows/edge.yml` runs after the `ci` workflow succeeds on `main`, builds the six binaries as the release
workflow does, and replaces the `edge` release (assets `forgeline_edge_<os>_<arch>`, `SHA256SUMS`, and `VERSION` holding
the `git describe` string, for example `v0.1.0-253-g7bf5c15`). It has write permission to releases only.

## Also

`forgeline update [--check] [--channel stable|edge]` does the same from the command line for a server that is not
running, and `install.sh` keeps working for a first install.

## What this gives up

A server that updates itself takes whatever `main` or a release contains next. The protection is that it is off by
default, that edge is a deliberate choice, that CI must be green first, that it waits for idle, and that a build that
cannot stay up is rolled back. It is not a defence against a compromised repository.
