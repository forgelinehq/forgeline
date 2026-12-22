# 067: A command line for everything a person does

Status: **proposed 2026-12-22.** Nothing here is built.

## Why

The maintainer wants a CLI version. Today the binary can run a pipeline (`run`), send one to a server (`submit`), show
what is left to set up (`onboard`) and bridge MCP (`mcp`). Everything else needs the browser.

## What it does

| Command | Does |
| --- | --- |
| `forgeline login <url>` | Signs in and keeps a personal token; `logout` revokes it |
| `forgeline chat` / `forgeline ask "..."` | The assistant in the terminal: streamed steps, questions and approval cards answered in place |
| `forgeline agents`, `forgeline agent run <name>` | List and talk to agents |
| `forgeline workflow run <name>`, `forgeline runs`, `forgeline logs <run> -f` | Start, list and follow |
| `forgeline inbox`, `forgeline approve <id>`, `forgeline deny <id>` | What needs you |

Every command takes `--json`. In a pipe or CI, nothing prompts: a question or approval ends the command with its own exit
code and the id to answer later.

## How

- One binary, the same one: subcommands of `cmd/forgeline` over the HTTP API the console already uses. No second client
  logic on the server.
- The terminal shows the server's approval cards; it does not decide anything itself.

## Trust change to decide

Personal tokens (`flt_`, note 020) work on `/mcp` only. The CLI needs them on the REST API. Proposed:

- A token has a **use** (`mcp` or `cli`). Existing tokens stay `mcp`.
- A `cli` token has the person's role at most, expires, is listed under My connections and can be revoked there.
- `forgeline login` uses a browser code (the person sees a code and approves it while signed in), so no password is typed
  into the terminal and single sign-on works.
- It is stored in a file only the user can read. CI uses `FORGELINE_CLI_TOKEN`.
- A token still cannot create tokens.

## Order

1. Token use, login by code, `inbox`, `runs`, `logs -f`.
2. `ask` and `chat`, with questions and approval cards.
3. Agents and workflows. Shell completion.

## Not decided

Whether `forgeline chat` may let the assistant read and change files in the current folder, the way coding agents do.
It would be a second kind of sandbox and needs its own note.
