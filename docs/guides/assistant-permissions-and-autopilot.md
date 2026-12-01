---
title: Assistant permissions and autopilot
parent: Guides
nav_order: 31
---

# Assistant permissions and autopilot

The assistant can change AWS as you, after you approve the exact command. Permission rules let you decide ahead of time
which commands are allowed, asked about or denied, and **autopilot** lets it keep going on a task without asking each
time.

Use permissions when you want the assistant to carry out an AWS change you have in mind and you are the person who would
approve it anyway. Every other account stays on the normal path: a proposal that an administrator approves.

## At a glance

| | |
| --- | --- |
| Where in the console | **Settings → AI → Assistant permissions**; **Autopilot** under the message box |
| Needs | An [AWS connection](connect-aws.md); an account marked **allow with my own approval** |
| Design notes | [028](../design/028-assistant-acts-with-confirmation.md), [052](../design/052-assistant-that-works-like-a-colleague.md) |

## Who can do what

| Action | Minimum role | Extra rule |
| --- | --- | --- |
| Approve an AWS change the assistant asks for | Administrator | Only in the chat with you present, and only on an account marked **allow with my own approval** |
| Mark an account "allow with my own approval", or open it, and choose the developers who may change an open account | Administrator | Every account is protected by default |
| Change an **open** account with the assistant | Administrator, or a developer an administrator granted on that account | Only in the chat; an agent or a background run never does. Developers never run `iam`, `organizations`, `account`, `sso-admin`, `identitystore` or `sts` changes, or turn off CloudTrail or Config: those are proposals an administrator runs |
| Add, see or remove your own rules | Developer | Up to 100 for you |
| Add or remove an organisation rule | Administrator | Up to 100 for the organisation |
| Switch autopilot on or off in a conversation | Developer | |
| Turn autopilot off for everyone | Administrator | Under **Settings → AI → Assistant permissions** |

## How it works

1. A read runs at once.
2. For a change, the assistant shows a card with the command, the account and why it is asking. You choose **Allow
   once**, **Always allow** that kind of command (for example `aws ecs update-service *`), or **Deny**. No answer in five
   minutes is a no.
3. **Always allow** makes a rule that is yours, listed under **Settings → AI → Assistant permissions**. You can remove it.

A change only happens when all of these are true:

- you are an **administrator** (a developer is told to propose the change instead);
- it is the **chat** with you present (an agent or a background run never changes anything this way);
- the account is marked **allow with my own approval** by an administrator on the same page (every account is
  *protected* by default: a change to it is a proposal that an administrator approves, as before);
- the service is not switched off or set to Look only under Connections → AWS.

The card shows the command and the region it runs in. An address is refused in a command, except a queue's own SQS
address after `--queue-url`.

With the [AWS MCP Server](connect-aws.md) on, the primary account is otherwise reached only through that server, whose
scripts here only read. So marking the primary connection also lets an **administrator in the chat** use the AWS command
line on it, for reads and for changes you approve. Developers, agents and background runs still cannot.

### The server shell

By default the assistant works in its sandbox. An administrator can also let it run a command on **the machine Forgeline
runs on**, as the user Forgeline runs as: **Settings → AI → Assistant permissions → Server shell**. It is off until an
administrator turns it on, and only administrators and the developers they name may use it.

- **Every command asks.** The card shows the exact command, says it runs on the server and not in the sandbox, and
  shows the assistant's one-line reason, marked as the assistant's.
- **Always allow** is offered only for a command that just looks (`ls`, `df`, `cat`, `ps` and the like). It becomes your
  own rule, listed below with your others, and it never covers a longer command chained to something else.
- **Autopilot never runs it**, nor do agents, workflows and background runs. Plan only allows only commands that look.
- A command starts in an empty directory with almost no environment variables (Forgeline's own settings, tokens and cloud
  credentials are not passed), has a time limit and its output is cut at 12 KB. A command that reads another process's
  environment is refused.
- It is not a sandbox: the user Forgeline runs as can read what it can read, as if you had signed in to the server as
  that user. Run Forgeline as a user with no more than it needs, and turn this on only where that is acceptable. An
  organisation rule such as `deny` on `rm *` still applies. Every use is in the audit log (`assistant.host.command`).

### Open accounts

An administrator can **open** an account under **Settings → AI → Assistant permissions**, and name the developers who may
change it as well. On an open account the assistant changes things for those people **without asking each time**:

| Kind of change | What happens |
| --- | --- |
| Creating, tagging, starting, adjusting | Runs, and is in the audit log |
| Worth knowing: permissions and policies, anything opened to the internet, large sizes | Runs, and administrators are told under **Security → Notifications** (and in chat, if a chat address is set) |
| Destructive: delete, terminate, remove, stop a protection or a log, empty | You type the name of each resource (for a queue, its name, not its address; or how many, when there are more than three) before it runs; administrators are told, and the notice is written before the command runs. If it cannot be written, it does not run |

Anything Forgeline cannot place is treated as destructive. Autopilot never types a name for you. A rule an administrator
wrote to forbid a command still holds. Opening an account does not change what the AWS role allows: give it a role that
allows only what its people may do, and keep production protected. Changes made in the AWS console or by a pipeline's own
credentials are not captured.

### Rules

Rules let you decide ahead of time: allow, ask or deny a command pattern for yourself, or (administrators) for everyone.
`*` stands for any characters.

- A deny always wins. An organisation "ask" cannot be skipped by your own allow.
- An allow must name its service and operation.
- A rule is for AWS commands only and starts with `aws ` (for example `aws ecs update-service *`), up to 200 characters.
  An allow whose service or operation is a `*` is refused when you save it.
- Changes under `iam`, `organizations`, `account`, `ssm`, `sts`, `sso-admin` and `identitystore` always ask and cannot be
  allowed by a rule, and operations that would hand a secret to the assistant are refused.
- Every decision is in the audit log.

![The assistant asks before it changes AWS]({{ '/console/assistant-allow-change.png' | relative_url }})

## Use autopilot

1. Switch **Autopilot** on under the message box. You can do this at any time, also while the assistant is waiting for an
   answer: what it is waiting on is answered yes, and what it asks next runs.
2. Optionally **Set a limit**: minutes, steps, or both (at most 10,080 minutes, 7 days). With no limit it works until you stop it.
3. **Stop autopilot** ends it at once.

A change that would only have asked runs without a card. The chat shows each one ("Autopilot ran: ...") and the audit log
records it. With [Claude Code as the agent](assistant-agent-engines.md) and the sandbox on, autopilot also covers the
agent's own Bash, Edit, Write and fetches inside your container, each one shown and audited. On the server itself (sandbox
off) they still ask.

### What autopilot approves, and what it never does

| Approves | Never approves |
| --- | --- |
| AWS changes the permission check left as a plain ask | Running a pipeline |
| The agent's own commands and file changes inside the sandbox | Turning the sandbox or AWS changes on |
| Changes made through the `forgeline_api` tool | A secret for a command |
| Cards that save a pipeline, skill, agent or workflow (they show as done) | A protected account |
| A memory file, when the conversation has read nothing you did not type | A rule that denies or asks |
| | IAM, Organizations, accounts, SSM, STS, SSO admin and identity store |

Autopilot is on for **one conversation** and never carries over to another, or past a restart. An administrator can turn it
off for everyone under Settings → Assistant permissions.

## Security model

- **You approve the exact command**, as yourself, or a rule you wrote did.
- **Protected by default.** An account that was not marked keeps the proposal path and an administrator.
- **Fixed floor.** IAM, Organizations, accounts, SSM, STS, SSO admin and identity store always ask, and are never covered by autopilot.
- **Present only.** Agents and background runs never change anything this way.
- **Audited.** Every decision and every autopilot action is in the audit log.

## Limits and verification

{: .warning }
**Checked against a fake AWS CLI only**, not a real account, and only for AWS. `az`, `gcloud` and `kubectl` are next.
On 2026-11-27 (main at `487f373`) the settings page, its roles and the account list were read on the UAT instance as a developer; rules, autopilot and an AWS change were not run there. See the [note 2026-11-27](../testing/2026-11-27-uat-assistant-agents.md).

## Troubleshooting

| Symptom | Likely cause |
| --- | --- |
| A developer is told to propose the change | Only an administrator can have the assistant change a protected or own-approval account. On an open account the developer must be granted on it. |
| The change becomes a proposal, not a card | The account is protected, not marked **allow with my own approval**. |
| It still asks under autopilot | It is one of the things autopilot never approves (see the table), or the sandbox is off and the command is the agent's own. |
| The change is refused | The service is switched off or Look only under Connections → AWS, or a rule denies it. |
| It says a function's code cannot be given | The AWS command line reads code from a file, which the assistant may not do. It creates the function with CloudFormation and the source written in the template, which you read on the card. |
| The card disappeared | No answer in five minutes is a no. |
| "No answer, so it did not run" on a card you did not see in time | The run ended, or five minutes passed. Ask it to carry on. |
| "the agent took too long" | With Claude Code or another agent, the assistant has 15 minutes of work for one message. Time waiting for your answers is not counted (up to an hour of it in all). Ask it to carry on, or use autopilot for a long job. |

## Related

- [Assistant](assistant.md)
- [Assistant sandbox](assistant-sandbox.md)
- [Connect AWS](connect-aws.md)
- [People and security](people-and-security.md)
