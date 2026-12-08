# 064: Memory that finds what it knows, and a graph of what it has learned

Status: **Decided 2026-12-08; slice 1 (recall, graph, duplicates, use signals, the correction lesson in the instructions) built; reflection and model embeddings not built.**
Builds on notes 027 (notes and history), 052 (memory files) and 005 (threat model).

## Question

The assistant's memory is safe and private, but it finds things poorly. Notes are ranked by word overlap, so "deploying"
does not find "deploy" and a typo finds nothing. The prompt carries only the file index, so the model must decide to open
a file. Nothing connects "Dev01", the cluster it names and the runbook that mentions both. And the memory only grows when
someone remembers to write; it does not notice what it has learned twice. How do we make it find, connect and tidy what it
knows, without a new dependency, a hosted service or a way for untrusted text to become standing memory?

## What exists today

- Files (`/memories/...`) are searched with BM25 on whole words. Notes are ranked by word overlap plus recency and use.
- The prompt has the best notes (1.5 KB) and the file index (2 KB, one gist line per file).
- Pending items, expired files and other people's items never reach a prompt. That does not change.

## Decisions

| Decision | Choice | Why |
| --- | --- | --- |
| Retrieval | **Hybrid, local, no model call.** BM25 on lightly stemmed terms, plus the share of the question's three-letter groups an item holds (half of them make a match), fused by reciprocal rank (k = 60). Notes and files are ranked together | Stemming and trigrams find "deploying" from "deploy", "clustr" from "cluster", "ap-south" from "ap-south-1". Rank fusion needs no tuning of two incomparable scores. Local first (principle 4) |
| What it does not do | It does not understand synonyms ("car" and "automobile"). A real embedding model can sit behind the same `hybridRank` function later | Said plainly so nobody expects more |
| Pre-fetch | The prompt gains **"Likely relevant files"**: the top two files that match the question, as short excerpts (about 1.2 KB in all), plus the paths of up to three files **connected** to them | The model no longer has to guess to open a file. Excerpts are data inside the same `<memory>` block, with the same preamble |
| The graph | **Derived, never stored.** Entities are the names in the text: `[[links]]`, identifiers with a digit or a dash or an underscore (`Dev01`, `ap-south-1`), CamelCase, ALL-CAPS words of three letters or more, and capitalised words that do not start a sentence. An item (note or file) is connected to the entities it mentions; two items are connected when they share one | Nothing is written, so nothing can be poisoned: it is a view of items that already passed every memory rule. It follows the same visibility rules as the items |
| Using the graph | After ranking, items that share an entity with a top result are added with a lower score (0.4 of it). The `memory` tool gets `related` (a path or a query) | Finds "the runbook that mentions the cluster Dev01 means" without the question naming it |
| Seeing it | `GET /v1/assistant/memory/graph` (developer and above) returns the person's visible items, the entities and the links, and pairs that look alike. The Memory page shows **What it has learned**: the names it knows, with the items that mention each | Visibility is the safeguard that makes learning acceptable (note 027) |
| Duplicates | A new note whose terms overlap 0.85 or more (Jaccard) with one of the person's notes, or with a system note, is refused with the note it repeats. Files are not refused: the graph lists pairs that overlap 0.7 or more so a person or the assistant can merge them | A refusal saves a prompt slot. Numbers count as terms, so "Run 1" and "Run 2" are not duplicates |
| Learning signal | Files count their uses and last use like notes do, and a file that is pre-fetched is counted once per question. Use raises a file's rank a little, and a file nobody has opened in 180 days is **not** deleted (a file may be the only record), it only stops being pre-fetched | Better with use, and visible. Deleting a file is a person's choice |
| Learning from corrections | The assistant's instructions say: when the person corrects you or a tool call fails and you find what works, save the lesson in `/memories/me/lessons.md`, and read it before related work. It already did this for failures; corrections are added | The only mechanism that needs the model, and it goes through the existing rules: a note after untrusted data is pending, a file after it is pending, and org memory only comes from a clean administrator turn |

## Not in this slice

- **Reflection**: a model call after a conversation that proposes notes. It costs a call per turn and is the most exposed to poisoning. When built, it reads only the messages the person typed (never tool results or attached context), and every result is *pending* until the person confirms. It is off until an administrator turns it on.
- **Embeddings from a model provider**. They would send memory to a provider that may not be the one the person chose for that content; an administrator decides that first.
- **Agents using the graph**. Agents still read only the organisation's notes, and only the notes (note 052).

## Checked

Go tests through the real server and as pure functions (`memrecall_test.go`). Fifteen rules were removed in turn and each removal failed a test: stemming, the letter-group match, the common-name cut-off, the graph lift, the use boost, pending and expired files kept out of the prompt, another person's files kept out, duplicate refusal, the graph's own visibility (files, pending notes, pending files, memory off), `related` read-only in plan mode, and file use counting. Three survived the first time and led to better tests.

Not checked: a real model using the pre-fetched excerpts or saving lessons after a correction (the rules bound the harm, not the judgement; a regression case is added to `scripts/uat/assistant-cases.json` and has not been run), and recall quality on a large memory (the test fixtures are small and written for this change).
