# ADR-0120: A sent picture is read by a vision model through a tool, not put into the chat history

- **Status:** Accepted; superseded in part by [ADR-0123](0123-pictures-go-to-the-chat-model-when-it-sees-them-the-claude-cli-included.md) (vision falls back to chat's models that see; the claude CLI worker sends a picture)
- **Date:** 2026-12-05
- **Deciders:** Igor Artasevych
- **Spec:** [7.18](../spec.md#718-files-sent-to-the-agent) (R-FILE-1…6), [7.3](../spec.md#73-model-router) (R-RTR-1, R-RTR-4, R-RTR-6), [7.6](../spec.md#76-action-policies-and-risk-classes) (R-POL-6), [14](../spec.md#14-not-now); [ADR-0020](0020-neutral-history-as-conversation-state.md), [ADR-0060](0060-models-by-purpose.md), [ADR-0119](0119-fetch-a-sent-file-when-the-agent-opens-it-and-keep-it-in-a-store-with-a-ttl.md); [#86](https://github.com/igorrius/ganglion/issues/86)

## Context

Slice 1 of 7.18 (ADR-0119) fetches a sent file on demand, keeps it in the
store under its digest and lets the agent read text. A photo is already
recorded with its message (the Telegram transport takes the largest size,
`image/jpeg`); the agent sees its id and says it cannot look at it. Slice 2
is the first kind the model must *see* rather than read.

Constraints and facts:

- **History.** The neutral history (ADR-0020) holds a message's content as
  one string. Conversations are stored, compacted and replayed with it.
- **Providers.** The OpenAI-compatible client takes image parts in a
  `user` message; a `tool` message of Chat Completions carries text only,
  so a tool's result cannot hand the model a picture on that API. The
  claude CLI worker passes text.
- **Models.** The router already knows a `vision` capability tag and drops
  models without it when a task asks (R-RTR-1); there is no purpose for
  looking at pictures (ADR-0060 left vision for later). The owner's chat
  model may not see pictures; a cheap model that does can sit beside it.
- **Size.** A Telegram photo is at most about 1280 px on its long side; a
  picture sent as a document keeps its original size, up to the 20 MB
  limit of slice 1.
- **Albums.** An album arrives as one message per photo and costs one turn
  each ([#86](https://github.com/igorrius/ganglion/issues/86)).

## Options

### A. The picture goes into the chat model's history

The history gains content parts; a turn whose message holds a picture is
routed with `vision` and the picture travels in every later call of the
session until compaction drops it.

### B. A tool asks a vision model about the picture

`file.look(id, question)` fetches the picture through the store of slice 1,
checks it is an image, and makes one call, without tools or history, to a
model of a new purpose `vision`: the picture and the question in one
`user` message. The answer comes back to the chat model as the tool's text,
wrapped as outside content.

### C. Every picture is described when it arrives

After the inbox, a vision model writes a description of each picture, and
the description stands in the message beside the caption.

## Comparison

| Criterion | A | B | C |
|---|---|---|---|
| Change to the history format and its storage | large: parts, sizes, compaction, both providers | none | none |
| Chat model must see pictures | yes | no | no |
| Cost per picture | the picture is resent on every call of the session | one call, only when opened | one call for every picture, read or not |
| The question shapes what is looked at | yes | yes | no: one description for any later question |
| Fetches only what the agent opens (ADR-0119) | no | yes | no |
| Works with the claude CLI worker as the chat model | needs image input there | yes | yes |

## Decision

**B.** It needs no change to the history or to the chat model, spends a
model call only on a picture the agent opens, and lets the agent ask the
question the person asked ("what is the reading on the meter?"). A can come
later, if live use shows answers lost between the two models.

With it:

- A purpose `vision` joins the fixed list (R-RTR-6): an ordered list of
  models with the `vision` tag, with no default. Without it `file.look` is
  not offered and the note of R-DLV-10 keeps saying the agent cannot look
  at pictures.
- What is a picture is decided from the bytes: JPEG, PNG, WebP or GIF by
  their signature; the dimensions are read from the header without
  decoding, and a picture over 40 megapixels is refused. A picture within
  the limit is sent as it is; one over the provider's own size limit is
  scaled down in process with `golang.org/x/image/draw` (the module is
  already in `go.mod` as an indirect dependency; it becomes a direct one).
- The vision call has no tools, no history and the session's privacy:
  in a `local-only` session only local vision models are candidates.
- An album is one turn ([#86](https://github.com/igorrius/ganglion/issues/86)):
  the messages of one `media_group_id` that arrive within a short window
  are answered once, so "what is on these photos?" asks once. The
  transport marks each message with its album and puts it in the inbox
  as before; the turn of the first one waits out the window and takes the
  rest from the inbox, as it takes messages behind it (R-LIVE-1). So an
  update is still confirmed only once it is stored (R-DLV-2). (Settled on
  acceptance, 2026-12-10: joining inside the transport would hold updates
  unconfirmed.)

## Security

- **Trust boundaries.** The picture is outside content from the sender, as
  any file of slice 1; the vision model's answer is derived from it.
- **What an attacker controls.** The pixels, including text drawn into
  them, the file's name and claimed type, and its dimensions.
- **Abuse cases and what stops them:**
  - Instructions drawn into the picture: the answer is wrapped as data and
    taints the session before the next model call (R-POL-6); the vision
    call itself has no tools, so nothing it is told can act. Code, not a
    prompt.
  - A decompression bomb (a small file with huge dimensions): dimensions
    are checked from the header before any decode; the decode for scaling
    runs only within the cap.
  - A non-image sent as `.jpg`: the signature decides, not the name or the
    claimed type.
  - Private pictures leaving the node: the router's privacy filter applies
    to the vision call as to any other.

## Consequences

- The agent answers questions about photos and screenshots with any chat
  model, given one vision model in the config.
- Two models see the conversation's picture differently: the chat model
  knows only what the vision model said, and asks again for another detail.
- To build: the `vision` purpose and its config check, `file.look`, image
  detection and the size cap, the image part in the OpenAI-compatible
  client for a single call, albums as one turn, the note of R-DLV-10 per
  kind, the guide page, chat lab scenarios on the fake Bot API.

## Revisit when

- Answers suffer from the hand-over between the models: put pictures into
  the history (A), as a new ADR.
- A chat model the owner uses sees pictures well and cheaply, and the
  second model is only cost.
