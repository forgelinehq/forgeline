---
title: Tools
parent: Guides
nav_order: 46
---

# Tools

A tool is a small program, in any language, with the libraries it needs. Forgeline builds it into an image and runs its
tests with no network and no secrets, so that you can read what it does and see that it works.

{: .warning }
**Nothing can use a tool yet.** Saving, building and testing are built; approving a tool and letting the assistant and
agents call it come next ([note 055](../design/055-tools-the-assistant-writes.md)).

## At a glance

| | |
| --- | --- |
| Where in the console | **Agents → Tools** |
| Needs | Docker on the server; an administrator turns tools on |
| Design note | [055](../design/055-tools-the-assistant-writes.md) |

## Who can do what

| Action | Minimum role | Extra rule |
| --- | --- | --- |
| Turn tools on or off, set the registries a build may reach | Administrator | Off until turned on |
| See tools, their source and their test results | Developer | |
| Save a tool or a new version | Developer | |
| Build and test a version | Developer | From `python:3.14-slim`, `node:26-slim`, `golang:1.27-alpine` or `debian:trixie-slim`. Another image is an administrator's to build. One build at a time |
| Delete a tool | Developer | Only one they created; an administrator, any |

## How it works

1. You write the source files, name a base image, say how to install the libraries and how to run the program, list its
   arguments and write at least one test.
2. **Save** keeps it as a version that never changes.
3. **Build and test** pins the base image, runs the install command once in a container whose only network is the
   registries an administrator allows, and saves the result as an image.
4. Each test calls the program in that image: the arguments arrive as one JSON object on standard input, and the output
   must contain the texts the test names. A test has no network and no secrets, and the program runs as an ordinary user
   that cannot write to its own files.

## Try it: a tool with a library

1. As an administrator, open **Agents → Tools** and choose **Turn on tools**.
2. Choose **New tool**. The form starts with a working example that counts words.
3. To try a library, set **Install command** to `pip install --target . six==1.17.0` and add `import six` to `main.py`.
4. **Save**, then **Build and test**. The page shows each test, and the build log.

## Limits and verification

- Up to 100 tools, 20 versions each; 16 files of 32 KiB, 128 KiB together; 10 tests.
- A build has 10 minutes, 1 GB of memory and one processor. The size of the image it makes is not limited yet.
- Libraries are other people's code: installing runs their install scripts. Give exact versions.
- Hosts and secrets a tool asks for are recorded and shown, and not granted to anything yet.

## Troubleshooting

| Symptom | Likely cause |
| --- | --- |
| "tools run in containers and docker did not answer" | Docker is not running, or the server may not use it. |
| The build log shows a download refused | The registry is not on the list. An administrator adds it under **Registries**. |
| A build with a registry list fails before installing | A host firewall may block containers from reaching the server; see [MCP servers](mcp-servers.md) on the egress proxy's ports. |
| "another tool is being built" | One build runs at a time. |
| "interrupted by a restart" | The server restarted during the build; build it again. |
