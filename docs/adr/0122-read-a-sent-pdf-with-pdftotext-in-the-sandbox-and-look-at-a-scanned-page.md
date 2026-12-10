# ADR-0122: Read a sent PDF with `pdftotext` in the sandbox, and look at a scanned page through `file.look`

- **Status:** Accepted
- **Date:** 2026-12-05
- **Deciders:** Igor Artasevych
- **Spec:** [7.18](../spec.md#718-files-sent-to-the-agent) (R-FILE-1…6), [7.12](../spec.md#712-host-commands-and-plans) (R-CMD-3, R-CMD-8), [7.6](../spec.md#76-action-policies-and-risk-classes) (R-POL-6), [14](../spec.md#14-not-now); [ADR-0039](0039-command-sandbox.md), [ADR-0119](0119-fetch-a-sent-file-when-the-agent-opens-it-and-keep-it-in-a-store-with-a-ttl.md), [ADR-0120](0120-a-picture-is-read-by-a-vision-model-through-a-tool-not-put-into-the-chat-history.md), [ADR-0121](0121-a-host-command-takes-a-sent-file-by-its-id-as-a-read-only-copy.md)

## Context

Slice 3 of 7.18: the agent reads a PDF it was sent: a bill, a contract, a
manual, a scan. "Not now" notes that a planted PDF is a classic injection
path.

Constraints and facts:

- **Parsing is the hard part.** PDF is a large format with compressed
  streams, fonts and encodings; Cyrillic text depends on the font's
  `ToUnicode` map. A parser fed a hostile file can loop, allocate without
  bound or crash.
- **Go libraries.** In December 2026 there is no maintained, widely used
  pure-Go text extractor: a handful of young or forked packages and older
  ones with known gaps. `pdfcpu` validates and edits, it does not extract
  text well.
- **Poppler.** `pdftotext` and `pdftoppm` (poppler-utils) are the common
  tools on Linux, packaged for Debian and Raspberry Pi OS; the node's
  image does not carry them today.
- **The sandbox** runs a program without the node's environment, data
  directory or secrets, with a time limit and capped output (R-CMD-3,
  ADR-0039), and ADR-0121 lends it a sent file as a read-only copy.
- **Scans.** A scanned PDF has no text layer, only page images.
- **Models.** Some APIs take a PDF as a document; the OpenAI-compatible
  API the node speaks does not do so uniformly.

## Options

### A. A Go library in the node's process

Add a pure-Go PDF package; `file.read` extracts the text in process.

### B. `pdftotext` in the sandbox, from `file.read`

`file.read` sees a PDF by its signature, lends the file to the sandbox
(ADR-0121) and runs a fixed argv, `pdftotext -enc UTF-8 -layout <copy> -`,
with a time limit and an output cap; the text is paged as any text file.
A scan, whose text comes out empty, is looked at page by page: `file.look`
takes a `page`, rendered by `pdftoppm -r 100 -f N -l N -png` in the
sandbox, then read by the vision model (ADR-0120).

### C. The PDF itself to a model that reads documents

The bytes go to a provider that takes a PDF document, and the model
answers about it.

## Comparison

| Criterion | A | B | C |
|---|---|---|---|
| A hostile file runs in | the node's process | the sandbox, without secrets | the provider |
| Quality on Cyrillic and layouts | uncertain, varies by package | mature | good |
| New Go dependency | yes | no | no |
| Needs on the host | nothing | poppler-utils | nothing |
| Works with the providers the node has | yes | yes | only some APIs |
| Scans | no | through `file.look` per page | yes |
| Cost | none | none for text; a vision call per scanned page | the whole document per question |

## Decision

**B.** The hostile parser runs where it cannot reach the node's data or
secrets, the extractor is mature on Cyrillic, and scans reuse the vision
model of slice 2 rather than a third path.

With it:

- The node's image installs `poppler-utils`; on a host without
  `pdftotext` the answer is a fixed text that says so and how to install
  it, and `host.stats` or `/status` show whether it is found.
- `pdftotext` gets 30 s and an output cap of 4 MB; the extracted text is
  paged as R-FILE-3 says and is not kept on disk beside the store.
  `pdftoppm` gets 30 s and renders one page at 100 dpi.
- Encrypted PDFs that need a password are refused with a fixed text.
- Extracted text and the vision model's answer are outside content and
  taint the session (R-FILE-5).
- Order: this slice needs the lent folder of ADR-0121 and, for scans, the
  `vision` purpose of ADR-0120, so it comes after both.

## Security

- **Trust boundaries.** The PDF is outside content from the sender; the
  sandbox is the boundary between its parser and the node.
- **What an attacker controls.** Every byte of the PDF: its text,
  invisible text, fonts, streams, page count, encryption.
- **Abuse cases and what stops them:**
  - Instructions in the text, visible or hidden (white on white, tiny
    fonts): the text is wrapped as data and taints the session before the
    next model call (R-POL-6). Code, not a prompt.
  - A parser bug or a crafted stream: `pdftotext` runs in the sandbox, with
    no node environment, data directory or secrets, `no_new_privs`, its
    own process group and a time limit.
  - A bomb (huge streams, thousands of pages): the time limit, the output
    cap, one page per render.
  - A page rendered huge: the resolution is fixed and the image goes
    through `file.look`'s own dimension check.

## Consequences

- The agent reads text PDFs and, with a vision model, scans, page by page.
- The node depends on a host program for PDF; a bare host without poppler
  reads no PDFs until it is installed.
- To build: PDF detection, the sandboxed run of a fixed argv on a lent
  file, `pdftotext` paging through `file.read`, `page` in `file.look` with
  `pdftoppm`, `poppler-utils` in the image, the guide, chat lab scenarios
  with a text PDF, a Cyrillic PDF, a scan and an encrypted PDF.

## Revisit when

- A maintained pure-Go extractor appears that reads Cyrillic as well as
  poppler: it would drop the host dependency (A).
- The chat model reads PDFs natively at an acceptable price (C).
