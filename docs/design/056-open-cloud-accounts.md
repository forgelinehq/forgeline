# 056: Open cloud accounts: create freely, tell the administrators, stop at destruction

Status: **accepted 2026-11-29**, including the three recommendations under "Also decided". All four steps are built (2026-11-30). An administrator opens an account
under Settings; none is open until they do. It
changes a rule of note 006 and of CLAUDE.md for accounts an administrator opens.

## What the maintainer asked for

A person who has access to create something in AWS should not be blocked: it should work naturally. Administrators
should be told when they need to know, where Forgeline can capture it, and destructive activity should raise an alert
or be stopped.

## Decided

| Question | Decision |
| --- | --- |
| Who may create and change directly | Administrators, and the developers an administrator grants, account by account |
| An ordinary create or change | Runs without asking, and is in the audit log |
| A destructive change | The person confirms by typing the resource's name; administrators are alerted. No second person |
| Where administrators are told | A list in the console, and a chat webhook (Slack or Teams) |

## Accounts

Each account has one of three levels, set by an administrator. **Protected** stays the default.

| Level | Who changes it | How |
| --- | --- | --- |
| Protected | Anyone proposes | A different administrator approves (note 006), as now |
| Own approval | Administrators | Each command asks (note 052), as now |
| **Open** (new) | Administrators and granted developers | This note |

An open account changes nothing about the credential: what the AWS role allows is still the outer limit, and an
administrator should give an open account a role that allows only what its people may do.

## Three kinds of change

Forgeline reads each command before it runs and puts it in one kind. The server decides, never the model.

| Kind | What is in it | What happens |
| --- | --- | --- |
| Ordinary | Operations known to create, tag, start or adjust | Runs |
| Worth knowing | Permissions and policies, anything opened to the internet, resources that cost much | Runs, and administrators are told |
| Destructive | Delete, terminate, remove, purge, disable or stop a protection or a log, empty data, a stack update that can replace or remove | Waits for the typed name, then runs; administrators are alerted |

**Anything Forgeline cannot place is treated as destructive.** A command that names several resources asks for each
name, or for the count where there are many. Autopilot runs ordinary and worth-knowing changes; it never answers for
the typed name.

Only single commands (`call_aws`) can change an open account, because one command can be read reliably. Free-form
scripts become a list of calls that Forgeline can read the same way, and are held to the same three kinds.

## Telling administrators

A **Notifications** list in the console: who, what exactly, which account and region, the kind, whether it succeeded,
and when. Unread ones show on Home. An administrator may add a chat webhook; the address is kept in the vault and a
message holds no secret and no command output. A message that cannot be delivered is shown as undelivered, never
silently dropped. Alerts for a destructive change are written **before** the command runs; if that fails, it does not
run.

**What is not captured:** anything done in the AWS console, by another tool or by a pipeline's own credentials.
Capturing those needs CloudTrail, which is a later note.

## Also decided

1. **Permission changes** (`iam`, `organizations`, `account`, identity services) stay a proposal for developers: someone
   who may create roles and policies can give themselves full control of the account. Administrators run them, and they
   are "worth knowing".
2. **Where nobody is present** (agents, workflows, schedules), nothing changes the cloud directly, as now. "People with
   access" are people.
3. **Turning off audit logging** (CloudTrail, Config) is destructive and for administrators only: typed name and alert.

Blueprints and runbooks keep their own approval, unchanged, in the first version.

## Order of work

1. Scripts as a list of calls. **Built 2026-11-29:** `aws_script` and `propose_aws_change` take `calls` (service,
   operation, region, params as data) and Forgeline writes the Python; free-form code is not accepted, and a proposal
   filed before is not applied (ask for it again).
2. The classifier, tested against every operation it places. **Built 2026-11-29** (`console_aws_kind.go`: read, ordinary,
   notable, destructive; anything unplaced is destructive). Wired in by step 4.
3. Notifications and the webhook. **Built 2026-11-30** (`console_notify.go`): a notice is stored with who, what, account,
   region, kind and status; `raise` writes it **before** the chat message and before the caller's command, and returns an
   error (so the command must not run) if it cannot be written; a message that fails is kept as `undelivered` with a reason
   that never carries the address. The chat address is an internal vault secret; it must be `https://`, and the client
   refuses private and reserved addresses. Each administrator has their own unread count; Home shows unseen changes.

4. The open level, granted developers, running without asking, and the typed confirmation. Last, so nothing runs
   freely before it can be classified and reported. **Built 2026-11-30** (`console_aws_open.go`) for single commands
   (`call_aws`): `PUT /v1/assistant/permissions/accounts/{id}/open` opens an account and names the developers;
   `permitChange` sends an open account's commands to `permitOpenChange`, which refuses agents, developers who are not
   granted, developers' access-service changes and any developer's turning off CloudTrail or Config, honours deny rules,
   asks for the typed names (or the count above three, or the operation name when no resource can be named) on a
   destructive change, and writes the notice before the command and settles it after. **Not done:** a call list
   (`aws_script`, `propose_aws_change`) still goes through proposals, not directly; the AWS role, not Forgeline, is the
   outer limit; blueprints and runbooks are unchanged.

## What this gives up

On an open account, one person can create and, with a typed name, destroy, without anyone else agreeing. The
protection is the choice of which accounts are open, the role behind them, the typed name, and administrators hearing
about it. Production accounts should stay protected.
