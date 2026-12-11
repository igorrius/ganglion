# ADR-0123: Pictures go to the chat model when it sees them, the claude CLI worker included

- **Status:** Accepted
- **Date:** 2026-12-11
- **Deciders:** Igor Artasevych
- **Spec:** [7.3](../spec.md#73-model-router) (R-RTR-6), [7.18](../spec.md#718-files-sent-to-the-agent) (R-FILE-7, R-FILE-10); supersedes in part [ADR-0120](0120-a-picture-is-read-by-a-vision-model-through-a-tool-not-put-into-the-chat-history.md)

## Context

ADR-0120 gave pictures a purpose of their own, `vision`, with no default,
and kept the claude CLI worker out of it: its prompt went to `claude -p` as
text on stdin, so it could not carry a picture. A node then looks at
pictures only when its owner adds a second model, on an OpenAI-compatible
provider with a key of its own.

The owner's node runs its chat model through the claude CLI on a
subscription. That model reads pictures; the owner does not want a second
model or key for them (2026-12-11: "the main model is multimodal, it
should work with pictures").

Facts:

- `claude -p --input-format stream-json` takes user messages in the
  Messages API's shape, image blocks included, and needs
  `--output-format stream-json` with it. Checked on 2026-12-11 with
  Claude Code 2.1: a PNG with a number drawn on it, sent as a base64 image
  block, was read back correctly.
- `file.look`'s call is a single one: a fixed system prompt, one user
  message with the question and the picture, no tools, no history
  (ADR-0120). The CLI's tool loop and MCP bridge are not needed for it.

## Options

### A. Keep ADR-0120: a separate vision model only

The owner adds an OpenAI-compatible model and lists it under `vision`.

### B. `vision` falls back to chat's models that see; the claude CLI sends a picture

Without its own list, `vision` takes the models of `chat`'s list that are
marked `vision: true`, in chat's order. The claude CLI worker sends a call
with a picture as one stream-json user message: the transcript as a text
block, each picture as a base64 image block. A call with a picture and
tools is refused.

### C. Put pictures into the chat history

ADR-0120's option A: content parts in the history of both providers.

## Comparison

| Criterion | A | B | C |
|---|---|---|---|
| A second model and key for pictures | yes | no | no |
| Change to the history format | none | none | large |
| Change to the claude CLI worker | none | one input mode for one kind of call | the whole worker |
| Pictures off unless the owner opts in | yes | yes: a model must be marked `vision: true` | no |

## Decision

**B.** It gives the owner pictures through the model he already runs,
keeps ADR-0120's single call with no tools and no history, and changes
nothing for a node that sets `vision` itself.

With it:

- `vision` is no longer without a default: absent from the file, it is
  `chat`'s list filtered to the models marked `vision: true`. With none,
  the purpose has no list, `file.look` is not offered and the note says
  the agent cannot look at pictures, as before.
- A model listed under `vision` must be marked `vision: true`, on either
  provider type; the start no longer refuses a claude CLI model there.
- The claude CLI worker sends a request with pictures through
  `--input-format stream-json --output-format stream-json --verbose` and
  reads the stream's `result` line; every other request is sent as before.
  A request with pictures and tools is refused as a bad request.

## Security

- **Trust boundaries.** Unchanged from ADR-0120: the picture is outside
  content; the answer is wrapped and taints the session.
- **What an attacker controls.** The picture's bytes; nothing of the
  argv, which stays fixed, nor of the stdin's structure, which the node
  marshals.
- **Abuse cases and what stops them:**
  - Text in the picture that tells the model to act: the call has no tools
    (`--tools ""`, no MCP bridge; refused when tools are set) and the
    answer is data.
  - The picture's bytes on argv: never; they go on stdin, as the prompt
    always did.
  - A local-only session: the router's privacy filter applies to the
    fallback list as to any other; a claude CLI model is not local.

## Consequences

- An owner whose chat model sees pictures turns them on with
  `vision: true` on that model.
- Each look is a run of the claude CLI, with its start-up time and the
  subscription's limits.
- ADR-0120's "no default" and "the claude CLI worker passes text" no
  longer hold; the rest of it stands.

## Revisit when

- The CLI drops or changes its stream-json input.
- Looks crowd out turns on the subscription's limits: a cheap separate
  model under `vision` is still the way.
