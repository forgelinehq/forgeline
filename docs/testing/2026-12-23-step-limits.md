---
title: Step container memory and process use, measured 2026-12-23
---

# How much memory and how many processes typical steps use

Before choosing default limits ([note 005](../design/005-threat-model.md), T11) typical steps were run with real containers on
the development machine (Docker, amd64, 16 CPUs) and each container's own peaks were read from its cgroup (`memory.peak`, which
includes page cache, and `pids.peak`). The figures are the higher of two runs where a step ran twice.

| Step | Peak memory | Peak processes and threads |
|---|---|---|
| `apk add curl git` (alpine) | 72 MB | 6 |
| `apt-get install jq build-essential` (ubuntu) | 691 MB | 12 |
| `go build` and `go test` on this repository (golang) | 1611 MB | 162 |
| `npm install` and build of a new Vite app (node) | 481 MB | 75 |
| `npm ci` and build of this documentation site (node) | 1437 MB | 214 |
| `pip install boto3 requests pytest` (python) | 223 MB | 6 |
| `checkov` on a small file | 404 MB | 95 |

## Defaults chosen

**4096 MB of memory, 4096 processes, no CPU limit.** That is about two and a half times the most memory and nineteen times the most
processes measured. A CPU limit would only slow steps down: the kernel already shares CPUs fairly, and asking for more CPUs than a
machine has is an error in Docker.

A test in CI runs real containers: a step that passes its memory limit is killed, and one that starts too many processes cannot
fork.

Not measured: arm64 (the Raspberry Pi), Java or Rust builds, and large monorepos. Such a step may need `resources.memory`.
