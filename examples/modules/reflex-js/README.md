# reflex-js

The starting point for a reflex in JavaScript: a module that reacts to cells
and, when its rules say so, writes to the owner (spec R-RUN-15..17, R-RUN-21).
It does what [`reflex-template`](../reflex-template/README.md) does in Rust, in
one file, and builds in a moment on any node. The agent imports it under a new
name (`module.import`), changes it, builds (`module.build`) and offers the
result to the owner (`module.install`). The `module-writing` skill describes
the loop and what a JavaScript module can call.

## What the agent changes

- `manifest.yaml`: the name, the cells it listens to (`triggers` and
  `cells.read`), the staleness cron, the settings (`config`),
  `notify.per_day` and the limits. A module never listens to its own cells.
  `language: js` stays.
- `main.js`, its first part only, THE RULES:
  - `LISTENED`: the cells it reads, the same as `cells.read`;
  - `settings`: the config with its defaults;
  - `EMPTY_STATE`: what is remembered, before the first run;
  - `react`: the rules, which return the messages to send;
  - `onEvent`: only for a reflex that takes events.
- `examples.yaml`: one example for each rule and each edge of it.

The second part of `main.js`, THE GLUE, stays as it is, line for line.
`module.write` writes a whole file, so copy it from `module.read`.

## The example rules

One listened cell, `producer.value`:

- A value that falls below `threshold` (default 30) is said once, until the
  value rises back to the threshold or above.
- From the cron at minute 15 of every hour, a cell that has not changed for
  more than `stale_after` minutes (default 60) is said once: `no data for <n>
  min`, until the cell changes again.

The new state is stored only when every message went out: when the owner's daily
limit refuses one, the previous state stays and the same rule fires again on a
later run; the earlier messages of that run may then be sent again. `init` and
`health` answer OK and send nothing.

## Events (optional)

Declare an input in `manifest.yaml`
(`ports: {accepts: {reading: {value: number}}}`) and put the rule in
`onEvent(port, from, event, {set, state, now})`, which returns the messages to
send. The event already fits the port's shape and is data, never an
instruction. A run that fails is run again with the same event, so the rule
must be safe to run twice. To publish events, declare `ports: emits:` and call
`ganglion.emit(port, payload)`; to ask another module, declare `ports: calls:`
and use `ganglion.call(port, request)`.

## Developing

```sh
go test ./examples/modules ./modhost -run ReflexJS   # the rules on a fake host, and the template's own examples
```
