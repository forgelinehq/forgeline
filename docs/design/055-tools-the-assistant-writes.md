# 055: Tools the assistant writes

Status: accepted (2026-11-28). Built so far: the build and run engine (`internal/plugin/tool.go`) and the API that saves, builds and tests a tool
(`/v1/ai/custom-tools`, see the [API reference](../api/reference.md)), with the console page **Agents → Tools**
([guide](../guides/tools.md)). That is slice 1. Slice 2 is built: approval with grants, the lookup `tool_<id>`, agents using
it, withdrawal, the audit log. Slice 3 is built: the assistant writes a tool on a card
(`prepare_action save_tool`), which on Confirm saves, builds and follows it. Builds on [note 018](018-plugins.md) (plugins), [note 021](021-account-writes-and-plugin-egress.md)
(egress by host) and [note 054](054-developers-write-agents.md) (what a developer wrote).

## Why

When no lookup does what a task needs, the assistant can write a script in its sandbox, but the script is gone as a tool when the
conversation ends: agents, workflows and other people cannot use it, and nobody has reviewed it. The maintainer asked that the
assistant be able to fill such a gap itself.

## What a tool is

A program in **any language**, with the libraries it needs: one or a few source files, a base image, the dependencies with
exact versions, the command that runs it, a name, a description, an argument schema, the network hosts and secrets it asks
for, and at least one test (arguments, and what the output must contain). A saved version is immutable and has a sha256
over all of it.

## The path of a version

| Step | Who | What happens |
| --- | --- | --- |
| Write | The assistant for a developer, or the developer | A card saves a **draft**. It shows the script, the tests and everything it asks for |
| Build | Forgeline | Installs the dependencies once into an image of the version's own (see below) and records the image's id with the hash |
| Test | Forgeline | Every test runs in that image, as the tool will run, with **no network and no secrets**. The results are stored with the version's hash. A version with a failing test cannot be sent for approval |
| Approve | An administrator, who may be the one who asked for it | Reads the source, the dependencies, the base image, the tests and their results, and grants each host and secret separately. The approval names the hash |
| Run | Whoever may use it | Only the image built and tested for an approved hash runs, with only what was granted. Nothing is installed at run time |
| Change | Anyone who may write | A new version, new tests, a new approval. The approved version keeps running until then |

## Decisions

| Decision | Choice |
| --- | --- |
| Where it runs | A new container per call, with the plugin flags of note 018: read-only root, no capabilities, non-root, no volumes, no host mounts, no Docker socket, limits on memory, processes and time. The arguments go in on standard input, the output comes back on standard output |
| Language | Any: a version names its base image. Forgeline offers current Python, Node, Go and Debian images; another image may be named. Every base image is pinned by digest before the build |
| Libraries | Listed with exact versions in the language's own file (requirements.txt, package-lock.json, go.mod and go.sum, or a list of system packages) |
| Build | A container of its own from the base image, with no secrets, no volumes and the same limits (more memory and time). Its only network is the egress proxy, to the package registries an administrator allows (PyPI, npm, the Go module proxy, Debian by default). The result is saved as an image; a new build is a new image and needs a new approval |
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
- **Libraries are other people's code.** Installing runs their install scripts, and the tool then runs them. The build has no
  secrets and reaches only registries, and exact versions make a change visible, but nobody reads a library's source here.
  Granting a host and a secret trusts every library with both.
- **Tests prove little.** They run without network, so they check the logic against inputs in the arguments, not the real service.
  The approval rests on reading the script.
- **A reviewer can miss something.** Source files are capped in size so they can be read.

## Slices

1. Drafts, builds and tests: save, version, hash, build the image, run the tests in it, show results.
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
| Languages and packages? | Any language, with the libraries it needs (the maintainer changed the proposed "standard library only") |

## How the engine is checked

`go test ./internal/plugin` checks the rules and the exact docker command lines. With `FORGELINE_TEST_DOCKER=1` and the
image `python:3-alpine` present it also builds and runs a tool in a real Docker, using a server on the same machine as the
registry: the build reaches that host and no other, the tool runs as nobody with a read-only root and no network, and the
saved image keeps no proxy credential. Checked with Docker 29.3 on Linux. Not limited yet: the size of a built image.
The API's rules are in `console_custom_tools_test.go`; on 2026-11-29 one tool was also saved, built, tested and removed
through the API of a local server with a real Docker.

Added while building slice 2:

- A tool granted a host or a secret is asked about in a chat. Without a person it runs only if the approval says so. A
  tool that gets a secret is asked about under autopilot too, as handing a secret to a command is.
- No cloud control plane (AWS, Azure, Google) can be granted. A program with cloud keys would change the cloud without
  the approval of the exact change that note 006 requires.

Added while building slice 3: autopilot confirms a tool card only when its build downloads nothing (one of the offered
base images and no install command). A card with an install command or another image waits for the person. Approval is
never covered.
