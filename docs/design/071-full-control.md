# 071: Full control

Status: built (2026-12-23).

## Why

Someone who runs Forgeline for themselves wants the assistant to behave like a personal assistant: do the thing, without
cards, and read what they could read. The earlier rules (protected accounts, the autopilot floor, the reads that are
refused) are right for a team and in the way for one person who has decided to trust it.

## Decision

A switch an administrator turns on, **off by default**, under Settings › AI › Assistant permissions, and as "Allow all"
under the message box. While it is on, in an **administrator's own chat**:

- No approval cards: commands in the sandbox or on the server, secrets given to a command, custom tools, saving and
  running from cards, changes to Forgeline, and AWS changes on any connected account, protected ones included.
- Reads that return secrets or data are allowed (`secretsmanager`, `kms`, `s3`, `sts`, parameter values, logs, and the
  like), also in the read script.
- **What deletes or destroys still asks once.** An AWS call is classed by its operation; a shell command by its words.
  This is a check on what is written: a script that deletes from inside a file is not recognised.

It stays as it was for developers, agents, workflows, schedules and anything with nobody watching.

## What still holds

- An administrator's own deny and ask rules, and access policies that require approval.
- Plan mode, and where the assistant works (sandbox or server).
- The AWS command is one plain command that cannot name another endpoint or profile or a file on the server.
- The assistant cannot turn the switch on itself: the path is refused to its API tool.
- Everything is in the audit log.

## What it costs

Text the assistant reads (a web page, a log, an issue) can try to instruct it, and with full control there is no card in
between. Secrets it reads are sent to the model provider and kept in the chat history.

## Compared with autopilot

Autopilot (note 052) is a per-chat way of working that keeps a floor. Full control removes the floor, for administrators
only, and applies with autopilot on or off.
