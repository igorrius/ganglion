# ADR-0121: A host command takes a sent file by its id, as a read-only copy that lives as long as the command

- **Status:** Proposed
- **Date:** 2026-12-05
- **Deciders:** Igor Artasevych
- **Spec:** [7.18](../spec.md#718-files-sent-to-the-agent) (R-FILE-1…6), [7.12](../spec.md#712-host-commands-and-plans) (R-CMD-1…8), [7.6](../spec.md#76-action-policies-and-risk-classes) (R-POL-6), [14](../spec.md#14-not-now); [ADR-0038](0038-host-commands-as-argv-with-classes-in-code.md), [ADR-0039](0039-command-sandbox.md), [ADR-0119](0119-fetch-a-sent-file-when-the-agent-opens-it-and-keep-it-in-a-store-with-a-ttl.md)

## Context

Slice 4 of 7.18: the agent hands a file it was sent to a program on the
host: `file` to say what it is, `unzip -l` or `tar -tf` to list an archive,
`unzip` into a folder, `ffprobe`, `clamscan`, a converter.

Constraints and facts:

- **The store is out of reach.** Fetched bytes live in `files/` in the data
  directory, named by digest (ADR-0119). A host command cannot read the
  data directory (R-CMD-3), and must not: it holds the database and the
  secrets.
- **Classes.** `host.exec` takes an argv with no shell; a table in code
  puts it in a class, and anything that is not `read` needs the owner's
  press, which shows the command (R-CMD-2, ADR-0038).
- **Names.** The sender chooses the file's name; programs such as `file`,
  `unzip` or a converter often go by the extension.
- **Disk.** Everything the node writes is accounted for and cleaned
  (R-CMD-8).

## Options

### A. A tool copies the file into a folder the agent names

`file.save(id, dir)` writes the bytes into the workspace or any folder the
node may write; later commands use that path like any other file.

### B. The command names the file by its id; the node lends a copy for the call

`host.exec` accepts `file:<id>` as a whole argument. Before the run the
node fetches the file (slice 1), copies it into a fresh folder of its own
under a cleaned name with the original extension, makes the copy
read-only, grants the sandbox read on that folder only, and puts the
copy's path in the argv. The folder is removed when the command, or its
background job (R-CMD-4), ends.

### C. The sandbox reads the store directly

The sandbox gets a read grant on the one digest file in `files/` and the
argv holds its path.

## Comparison

| Criterion | A | B | C |
|---|---|---|---|
| Data directory stays closed to commands | yes | yes | no: a hole in it, per call |
| The extension programs go by | kept | kept | lost: the name is a digest |
| Bytes left on disk after the work | until someone deletes them | none | none |
| What the press shows | the path, not which file it is | the file's id and its name | a digest path |
| A planted name reaching a path | the agent picks the folder, the name needs cleaning | cleaned, in a folder of the node's | none |
| Parts to build | a tool, a write grant, accounting of copies | an argv token, a lent folder, its cleanup | a grant on one file |

## Decision

**B.** The data directory stays closed, nothing is left behind, and the
press names the file the person sent rather than a path. A keeps for later
the case where the agent must keep a file in its workspace (unpacking a
project to build it), as a tool of its own.

With it:

- `file:<id>` is recognised only as a whole argument, after the class is
  decided from the argv as written: the token does not change the class,
  so `file file:<id>` is `read` like `file x`, and `unzip file:<id>` needs a
  press like `unzip x`.
- The lent folder lives in a place of the node's own (`lend/` in the data
  directory, outside the store), accounted for by R-CMD-8 and emptied at
  start. The cleaned name keeps letters, digits, `.`, `-` and `_`, at most
  100 bytes, and never starts with `-` or `.`; a name that cleans to
  nothing becomes `file` with the extension from the detected type.
- A plan or a task's grant that lists a command with `file:<id>` approves
  that file only; the press and the plan show `file:<id> (<name>)`.
- The same lent folder serves the node's own sandboxed runs on a file,
  such as `pdftotext` in slice 3 (ADR-0122), without `host.exec` and its
  press: the node chooses the argv there, not the model.

## Security

- **Trust boundaries.** The file and its name come from the sender; the
  command's output is outside content as before (R-CMD-1).
- **What an attacker controls.** The bytes, the name, the claimed type,
  and through them what a program does with the file (an archive's paths,
  a parser's bugs).
- **Abuse cases and what stops them:**
  - A name that is an option or a path (`-rf`, `../../x`): the cleaned
    name cannot start with `-` and holds no `/`; it lives in a folder the
    node made.
  - An archive that writes outside its folder or fills the disk when
    unpacked: the program runs in the sandbox (R-CMD-3) with its write
    grants, time limit and output cap; unpacking is a `change` command and
    waits for the press.
  - A parser exploited by the file: the program runs sandboxed, without the
    node's environment, data directory or secrets.
  - Changing the lent bytes to fool a later read: the copy is read-only and
    thrown away; the store keeps the original under its digest.
  - Another conversation's file: the id is checked against the turn's
    conversation, as in `file.read`.

## Consequences

- The agent can answer "what is in this archive?", "what is this file?",
  "check it with the antivirus" with programs the host already has.
- A program the host lacks is not installed by this slice; the agent says
  it is missing.
- To build: the `file:<id>` token in `host.exec`, the lent folder and its
  accounting, the press and plan text with the file's name, the guide's
  host commands page, a chat lab scenario.

## Revisit when

- The agent needs a sent file to stay in the workspace (A).
- A second node runs commands for a conversation (an edge): the file must
  travel to it, which this slice does not do.
