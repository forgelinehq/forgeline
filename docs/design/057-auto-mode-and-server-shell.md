# 057: Auto mode, and a shell on the server itself

Status: **accepted 2026-12-01** (the three answers below). Builds on note 053 (the modes) and decision D of note 052
(the server's own shell, which that note proposed and left unbuilt).

## What the maintainer asked for

1. The assistant should be able to reach the machine Forgeline runs on, when an administrator enables that in Settings,
   not only its sandbox.
2. With **Auto** or **Autopilot** chosen, the assistant should decide which way of working to use for the task (ask,
   accept edits, plan) instead of the person switching by hand.

## Decided

| Question | Decision |
| --- | --- |
| Who may use the server shell | Administrators, and developers an administrator grants (the same model as open AWS accounts, note 056) |
| How a host command is approved | Every command asks. A person may add an "always allow" rule for a harmless kind of command (one that only looks, such as `ls` or `df`); anything else asks every time |
| How Auto chooses | A fourth chip, **Auto**: the assistant picks Ask, Accept edits or Plan for each message. Under Autopilot it may also plan first and then carry on |

## Auto mode

The server decides what each mode allows, never the model. Auto only lets the model **choose among the three modes**; it
cannot widen what any of them allows, and it can reach neither autopilot nor the server shell by choosing.

- The message starts in **Ask**. A tool, `set_mode` (`mode`: `ask`, `edits` or `plan`, and `why`), is offered only when
  Auto is chosen or autopilot is on. Each choice is audited as `assistant.mode.choose` and shown in the chat as a small
  note ("Planning first: this touches several services").
- The model is told when to choose each: **plan** for work that is large, risky, spans several systems or is unclear
  (and it answers with the plan); **edits** for routine file work in its sandbox; **ask** otherwise.
- Plan is enforced where every call passes (note 053), so a model that chooses Plan cannot change anything, and a model
  that chooses Edits only skips the card for file changes under `/work` in the sandbox.
- Under **autopilot** the choice of mode is the same; autopilot still never approves what note 052 says it never does.
  A plan under autopilot is followed by the model choosing Ask or Edits again in the same run.
- Choosing a mode by hand, or switching Auto off, takes over at once. A mode never carries to another conversation.

## The server shell

An administrator switches it on under **Settings → AI → Assistant sandbox → Server shell** and names the developers who
may use it. It is **off by default**, and off for everyone until switched on.

- One tool, `run_host` (`command`, `why`), offered only when it is on, to a person who may use it, in a chat with that
  person present. An agent, a workflow and a background run never have it.
- It runs `bash -c` as **the user Forgeline runs as**, in a fresh empty directory, with a short list of environment
  variables (no Forgeline settings, tokens or cloud credentials), a time limit and the output cut at 12 KB.
- **The card** names the command, says it runs on the server as that user, and says what that user can reach: the files
  that user can read, the Docker socket if it can use it, and the network. Nothing in the card is written by the model
  except `why`, which is marked as the model's.
- **Always asks.** A command that only looks (the same short list note 053 uses for Plan) may be allowed for good by the
  person who is asked, as that person's own rule; anything else asks every time, and there is no "allow for this chat".
- **Never autopilot.** Autopilot does not approve it, not even for a command that only looks.
- **Plan only** refuses it unless the command only looks.
- Everything is audited: who, the command (secrets hidden), the answer, and the outcome.
- A command that reads the running server's own process environment (`/proc/*/environ`) is refused. This is a
  tripwire, not a wall: the user Forgeline runs as can read what it can read, as if the person had signed in to the server
  as that user. Run Forgeline as a user with no more than it needs, and enable this only where that is acceptable.

## Order of work

1. Auto mode (server state for the mode, `set_mode`, the chip, guidance, tests, a live check). **Built 2026-12-01 (#288).**
2. The server shell (setting and grants, `run_host`, card, rules for harmless commands, audit, tests, a live check on the
   Pi with harmless commands). **Built 2026-12-02** (`console_hostshell.go`): `GET`/`PUT /v1/assistant/host-shell`, the
   tool `run_host` (shown only when on, to people who may use it, in a chat), an `env -i` wrapper that runs the command in
   a fresh directory, a card for every command, person rules for commands that only look (`Tool: run_host`), and a hard
   refusal in the autopilot gate.

## What this gives up

The server shell is the one place the assistant acts outside a container. The protection is that it is off until an
administrator turns it on, that only named people have it, that a person reads and approves every command that is not a
look, that autopilot and agents never have it, and that every use is in the audit log. It is not a sandbox.
