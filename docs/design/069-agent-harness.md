# 069: The agent harness: what our own loop does, and what it still lacks

Status: **built 2026-12-22** (the "Built now" list; the rest is not). The maintainer asked whether Forgeline uses an agent
harness, whether it is a "Ralph loop" or a proper loop, how it compares with Claude, and to improve it.

## Two harnesses

| Where | Loop |
| --- | --- |
| Assistant with Claude Code, Copilot or an ACP agent (notes 053, 066) | that program's own loop, with Forgeline's tools, permissions and sandbox |
| Assistant on the API, a provider or a Claude Code token; **every agent, team and workflow** | ours (`lookupLoop`) |

Ours is an agent loop: the model calls a tool, sees the result, decides the next step, until it answers or a budget ends.
It is not a "Ralph loop" (the same prompt sent again to a fresh context until a check passes). A Ralph loop suits work with
a machine-checkable finish and throwaway context; our tasks act on live systems, so repeating one blindly is the wrong
default. A goal with a check is what missions are for.

## Built now

| Gap found in the code | Fix |
| --- | --- |
| A reply cut off at the length limit ran as a call with empty arguments, or was shown as a whole answer | stop reasons are read; a cut-off call never runs and is asked again; a cut-off answer says so |
| The API-key path allowed 2,000 output tokens, which thinking also uses | 16,000 |
| No prompt caching: every step paid for the instructions and history again | `cache_control` on Anthropic requests, priced as cached reads and writes |
| Only 429 was retried, and not on the API-key path | 429, 500, 502, 503, 504, 529 on both |
| One call per reply; further real tool calls were dropped without telling the model | calls that only look run together (at most 8); anything else goes alone and the model is told |
| Nothing stopped a call failing the same way again and again | warned at the second failure, not run after the third |
| Nothing checked the finish | an answer with open plan steps is questioned once |
| The prompt said "use at most a few lookups" | "as many as the task needs" |

A list of tools known to only look decides what may run together; a tool nobody listed goes on its own.

## Still behind Claude Code (not built)

1. History is flattened to text: no real tool_use/tool_result turns and no thinking kept between steps. This is the largest
   difference in quality, and it needs the loop's history type to change for every provider.
2. No compaction: old results are cleared, but a very long conversation is not summarised.
3. No streaming of our own loop's answer, and no parallel execution (calls run one after another).
4. No subagents with their own context beyond `ask_agent`.
5. No automatic check that a change worked, beyond the rules in the prompt.
6. No caching on Amazon Bedrock (`cachePoint`).

The next step worth taking is 1. Until then, Claude Code as the assistant is the stronger choice where it can be used.

## Not verified

The changes are tested against stand-in model servers. No paid call to a real model was made.
