# 065: Answers that are views: datasets, their shape, and typed views in the chat

Status: **Decided 2026-12-11 (the maintainer approved the mock-up and the order); slice 1 (datasets, shape, list, table,
stats, bar chart, timeline, detail, grouping, search, links, action buttons) built. Pin to Home not built.**
Builds on notes 024 (the event stream), 027 (saved conversations), 052 (the assistant as a colleague) and 005 (threat model).

## Question

Asked "what are my Jira tickets?", the assistant answers with 41 bullet points. The data had keys, priorities, statuses,
dates and links; the answer lost all of it. How does the assistant show what a tool returned as something a person can
read and work with (grouped, filtered, linked, charted) without the model writing HTML, without copying every row into its
answer, and without giving text from Jira, GitHub or a cloud account a way into the page?

## Decisions

| Decision | Choice | Why |
| --- | --- | --- |
| Who writes markup | **Nobody.** The model writes a small JSON spec in a fenced block marked `forgeline-view`. The console draws it with `h()` from typed building blocks; every value is a text node | The console never uses `innerHTML` and the CSP blocks inline styles. A ticket title is untrusted text (note 005) and stays text |
| Where the rows come from | **Datasets.** In a chat, every tool result that is JSON with a list of records (or one record) is kept on the server for that answer as `ds_1`, `ds_2`, ... (500 rows at most). The model is told the dataset's id, its row count and its fields; the spec names the dataset, not the rows | The model cannot drop, invent or mistype a row. A 41-row answer costs the model a few lines, not 41 |
| Knowing the data | **The server reads the shape**, without a model call: nested records are flattened (`fields.status.name` becomes `status`), and each field gets a kind: id, title, text, enum (few distinct values, which are listed), date, url, number or bool. Numbers written as strings (AWS amounts) count as numbers | Any MCP server works, not only the ones we know. The model picks a view from facts, not from guessing |
| Building blocks | `list` (rows with badges, chips, ages and links, grouped), `table` (sortable columns), `stats` (counts, sums, averages, each with an optional filter), `chart` (bars of a number by a label), `timeline` (rows in time order), `detail` (one record's fields). Every view may carry stats and up to four action buttons | Covers tickets, pull requests, resources, costs, alarms and incidents. New blocks are added to the Go types first |
| Checking | The server parses every block against Go types (unknown keys refused), checks that the dataset and every field exist, works the stats out over all rows, keeps only the fields the view uses and at most 200 rows, and hides secrets in the values as the history does. A block that fails is shown as a short note and the answer's text stays | One place enforces the format; the console only draws what passed |
| Links | A column links to a url field, or to a template such as `https://site/browse/{key}`. Only `https`, no user part; the console checks again, shows the host, and opens a new tab with `noopener noreferrer` | A link is the one way a view can send someone elsewhere, so it is checked twice |
| Interaction | Grouping, search, sorting and hiding old rows run in the browser on the rows the server sent. An action button sends its words as the person's next chat message | No new path changes anything: a button is a message, so modes, autopilot and approvals apply as if it were typed |
| Saving | The checked views are saved with the answer (note 027) and come back when the chat is opened again. The text keeps the small spec, so the model sees what it showed without the rows | A reload shows the same view; the history sent to the model stays small |
| Backends | The lookup loop, the engine and ACP agents (their tools pass through the same call) | One place keeps datasets, so every backend gets views |

## After the first real use (2026-12-11)

A real model on the maintainer's instance answered "my Jira tickets" with a grouped list of 43 tickets and four counts, as
designed. It showed four faults, fixed in a follow-up: dates without seconds (`2026-12-03T10:13-0800`) were read as text, so
they showed raw instead of an age; keys did not link (the model wrote no link: Jira issues now get a `link` field built from
their `self` address and key, and an id column with no link is linked to the record's page field); titles did not line up
(fixed widths for id, badge and age); and **Group by** offered only what the model named (it now offers every enum column).

## Not in this slice

- **Pin to Home**: a pinned view that runs its lookup again on a schedule. It needs a saved, re-runnable call with the
  person's rights, which is a separate decision.
- **Line charts and stacked bars**; a board (columns by status) view.
- Views in the API answer (`POST /v1/assistant/chat`): it returns the spec as text.

## Checked

- `go test ./internal/server -run 'TestDataset|TestView'`: shape reading (a Jira search, Cost Explorer amounts as
  strings, one record, plain text), flattening, the row cap, the note leaving out unsafe names and values, every spec check
  (unknown key, view, dataset and field; `javascript:`, `http:` and user-part links; a field choosing the host), stats,
  secrets hidden, and a chat run end to end: the model is told about `ds_1`, the `forgeline.views` event carries the rows,
  and the conversation keeps them.
- `TestConsoleViews` runs `views.js` under Node: ages, tones, grouping, search, sorting, the chart and the link check.
- Each security check was removed once and a test failed (ten in the server, four in the console).
- In a browser, against a local server and a stand-in model that asks for the audit log: a list and a chart were drawn,
  a `javascript:` link was refused with its reason, **Group by** switched groups, an action button sent its words as the next
  message, and the views came back after a server restart. Not yet tried with a real model on the UAT instance, so how well
  real models choose views is not measured.
