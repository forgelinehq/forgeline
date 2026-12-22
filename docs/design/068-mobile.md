# 068: Forgeline on a phone

Status: **proposed 2026-12-22.** Nothing here is built.

## Why

The maintainer wants a mobile version. What people do away from a desk is small: hear that something needs them, decide,
ask a question, look at a failure. Drawing workflows and editing settings can stay on the desktop.

## Where it stands

Checked 2026-12-22 at 390 x 844 on a new, empty server: the console already fits the width. What is rough: the set-up
card's text is squeezed into a narrow column, page tabs run off the right edge, the search button is very small, and the
full-page chat hides the menu.

## Proposal: an installable web app first

The console is already one web app that loads nothing from other hosts. Make it installable (a manifest and a service
worker) with a phone layout, not a second codebase.

| Slice | What |
| --- | --- |
| 1 | Phone layout for Chat, Inbox, approval cards, runs and logs: a bottom bar (Home, Chat, Inbox, Activity), one column, large touch targets |
| 2 | Installable: manifest, icons, an offline page. Nothing private is cached |
| 3 | Web Push when something needs the person; the message says that it does, not what |
| 4 | Sign in again with a passkey before approving a destructive change |

A native app (iOS and Android) only if push or sign-in proves too weak; it would use the same API and the tokens of
[note 067](067-command-line.md).

## Limits to decide

- A service worker and install need HTTPS (a tailnet name or a reverse proxy).
- Web Push goes through the browser maker's push service, an outside host. It should be off until an administrator
  turns it on.
- On iOS, Web Push works only after the app is added to the Home Screen.
