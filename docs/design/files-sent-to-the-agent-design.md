# Design note: the agent reads files sent to it, first slice

Notes from a conversation with the owner on 2026-12-04, which takes up
[#234](https://github.com/igorrius/ganglion/issues/234) and the "Not now"
item "Reading files and pictures sent to the agent" (owner, 2026-11-03: its
own brainstorm after M3d). Nothing here is built. The decision is
[ADR-0119](../adr/0119-fetch-a-sent-file-when-the-agent-opens-it-and-keep-it-in-a-store-with-a-ttl.md),
proposed.

Marks: **owner** means the owner said it; **call** means the author's
default, open to the owner's correction.

## 1. Intent

Today a file sent to the agent is noticed, never opened (R-DLV-10): the
Telegram transport describes it (kind, type, size, name) beside the
caption, and the agent says it cannot open it yet. The owner wants the
agent to work with files that come through the chat.

The work is cut into slices (owner, 2026-12-04):

1. **This slice:** a sent file is fetched, kept with accounting and a
   time to live, and the agent reads a text file (plain text, Markdown,
   CSV, JSON and the like) as outside data.
2. Pictures to a model that reads them (`vision`, R-RTR-1).
3. PDF: its text, or the document itself to a model that reads it.
4. A received file handed to a host command in the sandbox (unpack,
   convert).

Slices 2–4 get their own notes. This one settles what they all stand on:
where the bytes come from, where they are kept, how long, how the agent
names a file, and how its content is treated.

## 2. Goals and non-goals

Goals:

- A text file someone sends is readable by the agent in the same turn,
  with no step by the owner.
- Its content is outside data: wrapped, and the session is tainted
  (R-POL-6), whoever sent it.
- Everything the node keeps on disk for it is accounted for and cleaned
  (R-CMD-8), and `host.stats` shows it.
- The inbox stays fast and its delivery guarantee does not change: an
  update is confirmed to Telegram once it is in the inbox (R-DLV-1),
  never after a download.
- Channel-neutral: the agent and the store know a file by the node's own
  id; only the transport knows Telegram's `file_id`.

Non-goals of this slice:

- Pictures, PDFs, audio, video: the agent says it cannot read that kind
  yet, as today.
- The agent sending a file of its own
  ([#233](https://github.com/igorrius/ganglion/issues/233)); the store is
  shaped so that it can later hold those too.
- Archives, antivirus, `file(1)` checks: slice 4, with host commands.
- Files bigger than the Bot API lets a bot download (section 5).

## 3. When the bytes are fetched

| | A. At receipt, before the inbox | B. On demand, when the agent opens it | C. At receipt, after the inbox, in the background |
|---|---|---|---|
| Inbox speed and R-DLV-1 | slower; a failed download holds the confirm or loses the file | unchanged | unchanged |
| Disk spent on files nobody reads | every file | only what is opened | every file |
| A file is there when Telegram is down | yes | no | yes, once fetched |
| Parts to build | download in the transport | download behind a channel-neutral `Fetch`, a tool | B plus a queue and retries |
| Download link validity | — | `file_id` stays valid for the bot; the link `getFile` returns lives at least an hour, fetched fresh each time | same |

**Call: B.** A file costs nothing until the agent opens it, the inbox is
untouched, and nothing is downloaded from a sender the agent never
answers. Once fetched, a file is kept (section 4), so a second read does
not go to Telegram again. C stays the upgrade if live use shows the delay
of the first open matters.

## 4. The store

- **Place.** A folder `files/` in the node's data directory, beside the
  database, as a new place of `host.Place` (`received files`) with a
  `MaxAge`; the janitor removes what is past it (R-CMD-8), `host.stats`
  reports it.
- **Name on disk.** The SHA-256 of the content, never the sender's name:
  no path from outside text reaches the file system, and the same file
  sent twice is kept once.
- **Index.** A table `files` in the node's SQLite database (a migration,
  [ADR-0016](../adr/0016-sqlite-migrations.md)): the node's id, the conversation, the message's ref, the
  principal who sent it, the channel and its own reference (Telegram's
  `file_id`), kind, the sender's name and MIME type (outside text), the
  size the channel reported, the digest and the time it was fetched (empty
  until it is). The row is written when the message is turned into a
  turn, so a file that is never opened still has a row and can be opened
  later in the conversation.
- **Time to live.** The bytes go after `files.keep`, 7 days by default
  (call). The row stays, so the agent can say a file is gone and fetch it
  again: Telegram keeps it on its side.
- **Limits.** A file over `files.max_size` (call: 20 MB, the Bot API's
  download limit) is not fetched. The store holds at most `files.max_total`
  (call: 1 GB); past it, the oldest bytes are removed first, before the
  new file is written. The three settings are in `ganglion.yaml`
  (R-CFG-1) and the guide.
- **Backups.** The bytes are not in the daily backup (R-BAK): they are a
  cache of what Telegram holds. The rows are, with the database.

## 5. Fetching from Telegram

- `getFile` with the `file_id` returns a `file_path`; the bytes are at
  `https://api.telegram.org/file/bot<token>/<file_path>`. The Bot API
  serves files up to 20 MB this way, and the link is valid for at least
  an hour, so it is asked for each fetch and never stored.
- The URL holds the bot token: it goes through the client's redaction like
  every other call, and never into an error the model sees.
- The download is streamed to a temporary file in the store's folder,
  hashed as it is written, capped at `files.max_size` (a server that sends
  more than it said is cut off), then renamed to its digest.
- The fake Bot API of the chat lab (ADR-0048) learns `getFile` and the
  file route, so a lab scenario sends a document and the agent reads it.

## 6. The agent's side

- **The note.** The line of R-DLV-10 gains the file's id and drops "you
  cannot open files yet" for kinds the agent can read:
  `[file came: document, text/csv, 12.4 KB, id f3; its name: …]`. Kinds it
  cannot read keep the old wording. The core rule changes to match.
- **The tool.** `file.read` takes the id, and a start and a length in
  runes for long files; it returns the text wrapped as outside content
  (`External: true`), with the total length so the model can page. One
  call returns at most 32,000 runes (call).
- **What counts as text.** Decided from the bytes, not the sender's MIME
  type: valid UTF-8 (a BOM is dropped) with no NUL, or, failing that, a
  legacy single-byte encoding the node can decode with `golang.org/x/text`
  (already a dependency): Windows-1251 first, since CSV exported from
  Excel in a Cyrillic locale comes in it (call). Anything else is "not a
  text file", and the agent says so.
- **Whose files.** A call reads only files of the conversation the turn
  belongs to; an id from another chat is "no such file". In a group,
  where the agent has no tools (R-DLV-17), nothing changes.
- **Who may call it.** The admin, like every tool today (call). A
  `family` member gets conversation with no tools (spec 7.8), so a file
  they send keeps the R-DLV-10 note; giving them `file.read` for their own
  chat's files would be the first tool outside the admin, and is the
  owner's to decide.
- **Taint.** The content always taints the session, whoever sent the
  file: the owner may forward a planted document without knowing it.
  The session then follows the rules of a tainted one (R-POL-6), as after
  `web.fetch`.

## 7. Security

- **Trust boundary.** A file's bytes come from whoever sent it, through
  Telegram: outside content, like a web page. Its name and MIME type are
  outside text too, as today.
- **Prompt injection in the content.** Stopped by code: the text is
  wrapped as data, the session is tainted before the next model call, and
  a tainted session cannot run what needs a clean one (R-POL-6). Nothing
  in a file can approve a parked call (R-LIVE-4).
- **Paths.** The disk name is a digest; the sender's name is never a path.
- **Disk.** A cap per file, a cap for the store, a time to live, and the
  janitor; the download is cut at the cap whatever the server claims.
- **Another chat's file.** The tool checks the conversation; ids are not
  guessable across chats because the check is on the row, not on the id.
- **The token.** It is in the download URL; the client redacts it, and a
  fetch error reaches the model as "could not fetch the file".
- **Decompression bombs and archives.** Not opened in this slice.

## 8. Requirements this adds (to go into the spec)

A new section, "Files sent to the agent", with requirements `R-FILE-*`:

1. A sent file is recorded with the message; its bytes are fetched when
   the agent opens it, never before the inbox confirms the update.
2. Fetched bytes are kept under their digest in a place of their own,
   accounted for and cleaned by age and by total size (R-CMD-8), with the
   three settings of section 4.
3. `file.read` returns a text file's content as outside content, paged,
   for files of the turn's conversation only.
4. What is text is decided from the bytes; a file that is not text, or
   is over the size limit, or is gone, gets a fixed answer the agent
   passes on.
5. A file's content always taints the session.
6. R-DLV-10 keeps holding for kinds the agent cannot read.

## 9. Bugs taken along

- [#90](https://github.com/igorrius/ganglion/issues/90): a file sent
  without text is answered in English; this slice makes files common, so
  it is fixed here (the person's language from their settings, ADR-0053).
- [#113](https://github.com/igorrius/ganglion/issues/113): the "message
  with a file" label on a tainted reply; small, same code.
- [#86](https://github.com/igorrius/ganglion/issues/86) (an album costs a
  turn per photo) waits for slice 2, where albums matter.

## 10. How it is checked

- Unit tests: text detection (UTF-8, BOM, Windows-1251, binary), paging,
  the conversation check, the caps, the janitor on the new place.
- The chat lab: a scenario sends a CSV as a document; the agent answers
  from its rows; the session is tainted; a second read does not call
  `getFile` again; after `files.keep` the file is fetched again.
- A live check on the test bot on a log file (owner, 2026-12-04): a log
  larger than one page, so the agent pages through it and finds the lines
  asked for; a log Telegram labels `application/octet-stream` is still
  read, since the check is on the bytes; a binary file gets "not a text
  file".

## 11. Open questions for the owner

1. Section 3: fetch on demand (B), or keep every file at receipt (C)?
2. Section 4: 7 days, 20 MB a file, 1 GB in all?
3. Section 6: admin only, or also a `family` member for files of their own
   chat?
4. ~~Which real files to check on~~: a log file (owner, 2026-12-04).
5. The phase: this is a milestone of its own taken into P2, beside M8–M11,
   the way remote MCP servers were taken into P1 (ADR-0097).
