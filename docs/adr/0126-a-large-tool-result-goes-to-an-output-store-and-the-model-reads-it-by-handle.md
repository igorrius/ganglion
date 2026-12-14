# ADR-0126: A large tool result goes to an output store, and the model reads it by handle

- **Status:** Proposed
- **Date:** 2026-12-14
- **Deciders:** Igor Artasevych
- **Spec:** [7.2](../spec.md#72-conversations-history-and-the-agent-loop) (R-AGT-2, R-AGT-3, R-AGT-7, R-LIVE-3), [7.6](../spec.md#76-action-policies-and-risk-classes) (R-POL-6), [7.11](../spec.md#711-reading-the-web) (R-WEB-1), [7.12](../spec.md#712-host-commands-and-plans) (R-CMD-1, R-CMD-8), [7.16](../spec.md#716-remote-mcp-servers) (R-MCP-8), [14](../spec.md#14-not-now); [ADR-0020](0020-neutral-history-as-conversation-state.md), [ADR-0036](0036-mcp-bridge-over-a-per-run-unix-socket.md), [ADR-0048](0048-chatlab-over-the-fake-bot-api.md), [ADR-0100](0100-on-demand-bookkeeping-spends-no-turn-budget-and-the-budget-is-20.md), [ADR-0119](0119-fetch-a-sent-file-when-the-agent-opens-it-and-keep-it-in-a-store-with-a-ttl.md); research: [context-mode](https://github.com/mksglu/context-mode) (an MCP server for coding agents that keeps tool output out of the context)

## Context

Every tool result becomes a `tool` message of the neutral history
(ADR-0020) and stays there, verbatim, until compaction folds it. The
claude CLI worker has no session: it sends the whole history on stdin on
every model call (ADR-0021, ADR-0036), and a CLI run ended for an addition
starts again with the whole history (R-LIVE-3). So a result is paid for
not once but on every later call of the turn and of the turns after it,
until it leaves the kept window.

What a result may weigh today (code, 2026-12-14):

| Source | Limit | What the model sees past it |
|---|---|---|
| `mcp.use` (R-MCP-8) | 1 MB taken whole (`mcpclient.MaxResult`) | a note that the rest was cut |
| skill scripts | 64 KiB of stdout (`skills.RunConfig.MaxOut`) | a truncation flag |
| `web.fetch` (R-WEB-1) | 20 000 characters (`web.FetchConfig.MaxChars`) | nothing: the page ends |
| `host.exec` (R-CMD-1) | 6 KiB head + 6 KiB tail (`host.Limits`) | nothing: the middle is gone |
| `file.read` (ADR-0119) | the store's size limit | refused |

And what the history can hold:

- Compaction runs when the history's estimate (runes / 4) passes
  `HistoryTokens`, 6000 by default, and keeps the last `KeepRecent`
  (12) messages verbatim. One `web.fetch` page is about 5000 tokens, so a
  turn that reads one page compacts on its next turn, every time: one more
  model call, and a summary that loses the page's detail.
- One `mcp.use` result near its limit is about 250 000 tokens: more than a
  model's window. It stays among the 12 kept messages, so it is resent on
  every call until it is folded.
- The other way round, the caps lose data the person asked about: the
  error in the middle of a long log, the section of a page past 20 000
  characters. The model cannot get it back except by running the command
  again with a filter it has to guess.

Other facts:

- Every result passes one function, `Agent.applyTool` (agent/tools.go),
  on both routes: the API loop (`runTool`) and the CLI's tool loop over
  the bridge (`exec` → `useTool` → `logExec`). It already wraps outside
  content and taints the session there (R-POL-6).
- The step limit is 20 per turn (R-AGT-3, ADR-0100). A call that reads
  more of a result spends a step.
- SQLite is already the node's store (`sqlitedb`, `modernc.org/sqlite`).
  `memory.Recall` searches by substring; nothing uses full-text search
  yet.
- Prompt caching works on an identical prefix of what is sent. A history
  whose old messages change from call to call loses the cache.
- context-mode solves the same problem for coding agents (Claude Code and
  others) with three parts: tools that run code and keep only stdout, a
  SQLite FTS5 index of large output searched with BM25, and an event log
  for continuity after compaction. Its authors report about 98 % less
  context; that figure is their own, on coding work. Ganglion already has
  the third part (summary, memory, the review), and its built-in tools
  are the first. The second part is what is missing.

## Options

### A. Keep the caps, tune them lower

Lower `MaxChars`, `MaxResult` and the script cap, and compact sooner.
No new code beyond constants.

### B. An output store: a large result is kept whole, the model gets a handle

In `applyTool`, a result over a threshold (4 KiB by default) is written
to a new store, with a full-text index, and the model gets a short form
instead: a header with a handle, the tool, the size and the line count,
then the head and the tail of the result. Two new read tools get the
rest: `output.search` (ranked snippets with line ranges, BM25) and
`output.read` (a range of lines of one result). The history holds the
short form only, so it is the short form that is resent.

### C. A cheap model digests every large result

A result over the threshold goes to a model of a new purpose with the
person's last message; its digest replaces the result in the history.
The raw result is dropped.

### D. Run context-mode inside the claude CLI worker

Install the project as the CLI's MCP server and hooks.

## Comparison

| Criterion | A | B | C | D |
|---|---|---|---|---|
| Tokens resent per later call | lower | lowest: header + head + tail | low | lower, CLI route only |
| Data the person asked about stays reachable | no, less than today | yes, whole, searchable | no: one digest for any later question | yes |
| Extra model calls | none | none; the model may spend steps reading | one per large result | none |
| Works on both routes (API and claude CLI) | yes | yes | yes | no: the CLI's own tools are off (ADR-0036) and API providers are not covered |
| Fits the history, the taint and the journal | yes | yes, one function | yes | no: a second tool path past the policies |
| New code | constants | a package, two tools, a migration, a setting | a purpose, a prompt, a call | none in Go; Node on the node |
| Prompt cache | unchanged | stable: the short form is written once | stable | n/a |
| License and dependencies | none | none new, if `modernc.org/sqlite` has FTS5 | none | ELv2 and Node 22.5+ on the node |

## Decision

**B**, gated by a setting so it can be measured against today (A as it
is) on the same scenarios before it becomes the default. It is the only
option that both shrinks what is resent and keeps the whole result
reachable, and it lands in one function that both routes share. C can
come later as an `output.ask` tool over a stored result, when reading
by range proves too many steps; D does not fit a core that owns its tools.

With it:

- **Store.** A package `outputs` with its own SQLite file in the node's
  data folder and a migration: `outputs` (id, conv, session, call id,
  tool, created, bytes, lines, tainted, text) and an FTS5 table over
  chunks of about 40 lines, so a hit names a line range. The id is a short
  random handle (`o_3f9a1c`), unique per node. The tokenizer is
  `unicode61 remove_diacritics 2` (Ukrainian and English words); `trigram`
  is measured beside it for logs and identifiers.
- **Where.** `applyTool`, after the tool returns and before
  `WrapExternal`: if `len(text)` passes `agent.output.inline_bytes`, store
  it and replace `text` with the short form; the rest of `applyTool`
  (taint, wrap, pending, jobs) runs unchanged on the short form. The
  `output.*` tools, plan and question tools are never stored. A failed
  store keeps today's behaviour and logs a warning: the store is an
  optimisation, never a reason for a turn to fail.
- **Short form.**
  `[output o_3f9a1c · host.exec · 41 237 bytes · 812 lines · output.read / output.search]`,
  then about 1.5 KiB of the head and 1 KiB of the tail, cut at line
  boundaries. The core's rules in front of the persona (R-AGT-7) gain one
  line on what the header means.
- **Tools.** `output.search {query, id?, limit≤10}` and
  `output.read {id, from, count}` (at most 200 lines or 8 KiB). Class
  `read`, no confirmation; they see only the conversation's own outputs,
  as `memory.Recall` sees only the caller's chats. A stored result that
  came from outside comes back as outside content and taints the session,
  exactly like the original (R-POL-6).
- **Steps.** These calls spend the turn's step like any other call
  (R-AGT-3). The benchmarks below decide whether they should be
  bookkeeping instead (ADR-0100).
- **Lifetime.** Seven days by default (`agent.output.ttl`) and a size
  cap per node (`agent.output.max_mb`, 256 by default), oldest out
  first, swept by the janitor and accounted for in `/status` (R-CMD-8).
  A handle that expired reads as "expired", never as an error that ends a
  turn. A session brought back by `/resume` keeps working; its old handles
  just say so.
- **Off.** `agent.output.inline_bytes: 0` turns the store off and leaves
  the node as it is today.
- **Not in this step.** `host.exec` keeps its head-and-tail capture:
  storing the whole output of a command means streaming redaction over all
  of it, which is a security change of its own (a follow-up issue, with
  its own ADR if the capture's design changes). Raising `web.fetch`'s
  `MaxChars` once the store exists is a follow-up too, decided by the
  numbers below.

## Security

- **Trust boundaries.** None new: the store keeps text that already
  crossed into the core through a tool, on the node's own disk, beside the
  sessions.
- **What an attacker controls.** The content of a stored result (a page,
  an MCP server's answer, a command's output), and through it the words
  a search may match.
- **Abuse cases and what stops them:**
  - Instructions in a stored result reach the model again through
    `output.read`: the row keeps `tainted`, and the tool returns it as
    outside content, which wraps it and taints the session before the next
    model call (R-POL-6). Code, not a prompt.
  - One person reads another's output by guessing a handle: every query is
    filtered by the conversation in SQL; a handle of another conversation
    reads as "not found", the same as a handle that never existed.
  - A secret kept on disk: the text stored is the text the tool already
    redacted for the model (R-CMD-1, R-MCP-8), and the store runs the
    node's `redact` over it once more before the insert.
  - The disk fills: the size cap and the TTL, swept by the janitor, and
    the store is counted with the node's other files (R-CMD-8).
  - A query built to be slow (FTS5 syntax): the query is passed as a
    phrase of quoted terms, never as raw FTS5 syntax, with a time limit.

## Consequences

- What is resent per call drops to a short form per large result, and
  compactions caused by one large result go away.
- The middle of a long result becomes reachable without running the tool
  again.
- The model has to learn to read by handle. If it answers from the head
  and tail instead, answers get worse while tokens drop: the benchmarks
  must judge answers, not only count tokens.
- Reading costs steps; a turn that reads a lot may hit the step limit
  sooner.
- To build: the package and its migration, the hook in `applyTool`, two
  tools, three settings in the schema and the guide, the line in the
  core's rules, metrics, the janitor entry, chat lab scenarios, a bench
  tool, the code map.

## Revisit when

- The benchmarks show the model rarely reads by handle and answers worse:
  try C (`output.ask`), as a new ADR.
- Reading costs more steps than the tokens it saves: make the `output.*`
  calls bookkeeping (ADR-0100).
- Embedding memory lands (P2): one index for memory and outputs.
