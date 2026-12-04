# ADR-0119: Fetch a sent file when the agent opens it, keep it in a store with a time to live, and read text first

- **Status:** Accepted
- **Date:** 2026-12-04
- **Deciders:** Igor Artasevych
- **Spec:** [7.18](../spec.md#718-files-sent-to-the-agent) (R-FILE-1…6), [7.1](../spec.md#71-guaranteed-delivery) (R-DLV-1, R-DLV-10), [7.6](../spec.md#76-action-policies-and-risk-classes) (R-POL-6), [7.12](../spec.md#712-host-commands-and-plans) (R-CMD-8), [10](../spec.md#10-plan-phases-and-gates), [14](../spec.md#14-not-now); [design note](../design/files-sent-to-the-agent-design.md); [ADR-0016](0016-sqlite-migrations.md), [ADR-0045](0045-metrics-in-the-chat-and-attachments-in-the-outbox.md), [ADR-0048](0048-chatlab-over-the-fake-bot-api.md), [ADR-0105](0105-start-p2-with-the-bus-ports-edges-and-http-modules.md)

## Context

A file sent to the agent is noticed and never opened (R-DLV-10). Reading
files waited in "Not now" for its own brainstorm after M3d (owner,
2026-11-03); M3d is done, and on 2026-12-04 the owner asked to start, with
a first slice: receive and keep files, and read text files
([#234](https://github.com/igorrius/ganglion/issues/234)). Pictures, PDFs
and files handed to host commands come later and stand on the same base.

Constraints and facts:

- **Delivery.** An update is confirmed to Telegram once it is in the
  inbox (R-DLV-1), in both polling and webhook mode. Anything slow before
  that confirm holds the bot up.
- **Telegram.** A bot downloads a file by `getFile` with its `file_id`,
  then from a URL that holds the bot token; files up to 20 MB, the link
  valid for at least an hour. The `file_id` stays valid for the bot.
- **Disk.** Everything the node writes is accounted for and cleaned
  (R-CMD-8); the janitor cleans a place by age.
- **Injection.** A planted document is a classic prompt-injection path;
  the node already treats outside content by wrapping it and tainting the
  session (R-POL-6).
- **Phase.** P2 runs M8–M11 (ADR-0105); this work is outside them.

## Options

### A. Fetch at receipt, before the inbox

The transport downloads every file and the message enters the inbox with
the bytes on disk. Simple for the agent, but the confirm waits for the
download, a failed download either holds the update or loses the file, and
every file costs disk whether or not anyone reads it.

### B. Fetch on demand, keep what was fetched

The message enters the inbox with the file's description and the
channel's reference, as today plus a row in a `files` table. A tool the
agent calls fetches the bytes through a channel-neutral fetcher, keeps
them under their digest in a place of their own with a time to live, and
reads them from there next time.

### C. Fetch in the background after the inbox

As B, but a queue fetches every file right after the message is in the
inbox, with retries; the tool reads only what is already on disk.

## Comparison

| Criterion | A | B | C |
|---|---|---|---|
| R-DLV-1 and inbox speed | worse | unchanged | unchanged |
| Disk spent on files nobody reads | all | none | all |
| File there when Telegram is down later | yes | only if opened before | yes |
| Parts to build | download in the transport | fetcher, store, tool | B plus a queue and retries |
| Bytes from senders the agent never answers | downloaded | not downloaded | downloaded |

## Decision

**B.** The inbox and its guarantee do not change, and the node downloads
only what the agent decided to open. C stays the upgrade if live use shows
the first open is too slow or a file is often gone.

With it:

- The store is a folder `files/` in the data directory, a new place for
  the janitor and `host.stats`; a file is named by its SHA-256, never by
  the sender's name.
- A row per file in SQLite (a migration, ADR-0016) holds the
  conversation, the sender, the channel's reference, the description and
  the digest once fetched. The bytes leave after `files.keep`; the row
  stays, and a later read fetches again.
- Limits in `ganglion.yaml`: `files.keep` (7 days), `files.max_size`
  (20 MB), `files.max_total` (1 GB, the oldest bytes go first).
- `file.read` returns a text file, paged, wrapped as outside content; what
  is text is decided from the bytes (UTF-8, then Windows-1251 through
  `golang.org/x/text`, already a dependency). Other kinds keep the
  R-DLV-10 note.
- The work is a milestone of its own taken into P2 beside M8–M11, as
  remote MCP servers were taken into P1 (ADR-0097).

## Security

- **Trust boundaries.** The file's bytes, name and type come from the
  sender through Telegram: outside content. The download URL carries the
  bot token.
- **What an attacker controls.** Whoever may message the bot, and anyone
  whose document the owner forwards: the bytes, the name, the claimed type
  and size.
- **Abuse cases and what stops them:**
  - Instructions in the content: the text is wrapped as data and the
    session is tainted before the next model call, whoever sent it; a
    tainted session cannot do what needs a clean one (R-POL-6). Code, not
    a prompt.
  - A path in the name: the disk name is a digest.
  - Filling the disk: a cap per file checked on the stream, a cap for the
    store, a time to live, the janitor.
  - Reading another chat's file: the tool checks the row's conversation
    against the turn's.
  - The token leaking: the client redacts it; a fetch error reaches the
    model as a fixed text.
  - Archives and decompression bombs: not opened in this slice.

## Consequences

- The agent reads text files sent to it; pictures, PDFs and host commands
  build on the same store and rows.
- The first open of a file waits for a download; a file not opened before
  Telegram drops it, or before the bot loses access, cannot be read.
- To build: the `files` table and store, a fetcher in the Telegram
  transport behind a channel-neutral interface, `file.read`, the new note
  and core rule, three settings with their schema and guide page, the fake
  Bot API's `getFile` and file route, metrics for fetches and reads.

## Revisit when

- Live use shows the first open is slow or files are often gone: move to C.
- A second channel needs files: the fetcher's interface is checked against it.
- Slice 2 (pictures) needs bytes in the model's message rather than in a
  tool's result.
