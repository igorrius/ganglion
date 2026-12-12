# ADR-0125: The search key may come from the node's store and is read at each search

- **Status:** Accepted
- **Date:** 2026-12-12
- **Deciders:** Igor Artasevych
- **Spec:** [7.11](../spec.md#711-reading-the-web) (R-WEB-3), [7.17](../spec.md#717-handing-values-over-from-the-chat) (R-INT-2); amends the search part of [ADR-0035](0035-web-reading.md)

## Context

ADR-0035 chose Brave when `BRAVE_API_KEY` is set and DuckDuckGo's HTML
results otherwise. DuckDuckGo answers some requests with a bot check
instead of results; the node reports it as a fixed error whose remedy was
"set BRAVE_API_KEY". A node without a key found that it could not search
at all ([#405](https://github.com/igorrius/ganglion/issues/405)).

The owner could not fix that from the chat:

- `agent.search.brave_key` names a secret, so it is not on
  `config.propose`'s allowlist (ADR-0093), and should not be.
- `secret.request` without a module stores a node secret, but the default
  `brave_key` is `env:BRAVE_API_KEY`: a stored `BRAVE_API_KEY` was never
  read. Switching the file to `store:BRAVE_API_KEY` is a host edit.
- Even with `store:`, the key was read once, at start.

## Options

### A. Only a better error and documentation

Keep the code; say in the error and the guide how to set the key on the
host. The owner still needs a shell.

### B. Fall back to the store at start

When the reference resolves to nothing at start, read the store's secret
of the same name at start. The owner sets it with `secret.request` and
then sends `/restart`.

### C. Look the key up in the store at each search

When no key is read at start, `web.search` reads the store's secret of the
name the reference holds at each search: Brave while it is there,
DuckDuckGo otherwise. A key read at start (from the environment or a
`store:` reference) keeps today's path.

## Comparison

| Criterion | A | B | C |
|---|---|---|---|
| Owner fixes it from the chat | no | yes, with a restart | yes, from the next search |
| Changes the file's meaning | no | `env:` also reads the store | `env:` also reads the store |
| Start can fail on the store | no | yes, the store is opened at start for every node | no, the running node's store is used |
| Cost per search | none | none | one row read from SQLite |
| Code | text only | `cmd`'s bootstrap | a small `web.Auto` and one provider |

## Decision

**C.** A search key the owner stores from the chat works from the next
search, which is what the owner was missing, and it reads the store the
running node has open anyway, so a node with a locked or missing store
starts as before. A row read per search costs nothing next to the HTTP
call. A key that cannot be read (a locked store) counts as none: the
key-free search answers, and its errors name the remedy.

The bot-check error and `secret.request`'s description name the remedy:
`secret.request` with the name `brave_key` refers to (`BRAVE_API_KEY` by
default). The guide says the key-free search is unreliable.

## Security

- **Trust boundaries.** No new one. `secret.request` already stores node
  secrets; only an admin's typing on the intake page sets a value
  (ADR-0098). The key goes only to Brave, in a header, and no error
  carries it.
- **What an attacker controls.** Text in a session can steer the model
  into asking for the key; the card is the node's own and names the
  secret, and the owner decides whether to type a value.
- **Abuse cases.**
  - *A stored value read by a module or a script:* the store's node scope
    is not a module's scope, and no tool reads a value back.
  - *A key set after start missing from the redaction list:* the
    redaction list holds the values read at start; this key is read
    later. It is sent only as Brave's header, which the node never logs
    and the search's errors never repeat (tested), so there is no text
    for it to be redacted from.

## Consequences

- A node without a key can be given one from the chat, with no restart.
- `brave_key: env:NAME` that is unset now also means "the store's `NAME`,
  if the owner stores one"; the guide says so.
- The store's node scope is read once per search on such a node.

## Revisit when

A second keyed backend is added, or a key-free backend that does not
show bot checks is found.
