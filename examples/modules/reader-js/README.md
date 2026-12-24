# reader-js

The starting point for a reader in JavaScript: a module that reads an outside
service on a schedule and reports what it read as cells (spec R-RDR-1..4,
R-RUN-21). It does what [`reader-template`](../reader-template/README.md) does
in Rust, in one file, and builds in a moment on any node. The agent imports it
under a new name (`module.import`), changes it, builds (`module.build`) and
offers the result to the owner (`module.install`). The `module-writing` skill
describes the loop and says when to take the Rust one.

## What the agent changes

- `manifest.yaml`: the name, the schedule, the hosts it may call
  (`http.fetch`), the secrets it may read (`secret.get`), the settings
  (`config`), the cells it reports and the `sample` type of the status tool.
  `language: js` stays.
- `main.js`, its first part only, THE SERVICE:
  - `SECRETS`: the same names as the manifest's `secret.get`;
  - `STALE_AFTER_SECS`: how old a reading may be and still be reported;
  - `settings`: the config, checked without network;
  - `request`: the one request of a read;
  - `parse`: the answer as a reading, with `need` for each field;
  - `takenAt`: when the service took the reading;
  - `cells`: the cells besides `sample`;
  - `reported` and `onCall`: only for a reader with ports.
- `examples.yaml`: the answers the service gives and what the module does.

The second part of `main.js`, THE RULES, stays as it is, line for line.
`module.write` writes a whole file, so copy it from `module.read`.

## The rules every reader keeps

| Trigger | What happens |
|---|---|
| cron | Reads the service and reports the cells; no model is involved. |
| tool `status` (the agent sees `<module>.status`) | Reads fresh under the same rules; when the service cannot answer, it returns the last reading from the `sample` cell with `fresh: false` and its age. With no reading yet it answers the read's own failure. |
| `health` (at install and on the module's card) | Checks without network that the settings parse and every secret is set. |
| `init`, anything else | "unknown trigger": loading the module makes no request. |

- **HTTP 429.** No request before `Retry-After` (60 s when absent, at most a
  day): cron answers OK, the tool answers the cell.
- **Stale data.** A reading older than `STALE_AFTER_SECS` reports nothing. The
  first run of such an episode answers `stale`; later runs answer OK until a
  fresh reading ends it.
- **Refused secrets.** HTTP 401 or 403 answers `auth_failed`, and the same
  secrets are never tried again; changing one allows one new attempt.
- **One request per read.** A service that needs a login before the read does
  not fit `request` as it is: say so to the owner before changing the rules.

## What the module can call

A module is one file with no imports and no packages. It has the language
itself (`JSON`, `Date`, `Math`, `RegExp`) and one object, `ganglion`; there is
no `fetch`, `require`, file or timer. Every right comes from the manifest.

| Call | Answer |
|---|---|
| `ganglion.http.fetch(url, {method, headers, body})` | `{status, headers, body, json()}`; header names are lower-case, bodies are text; throws when the host is not allowed or the request fails |
| `ganglion.cells.get(name)` | `{value, at}` (`at` in milliseconds), or `null` |
| `ganglion.cells.report(name, value)` | throws when the cell is not declared or the value does not fit |
| `ganglion.state.get(key)`, `.put(key, text)` | the module's own memory between runs, text only; `null` when unset |
| `ganglion.secret.get(name)`, `ganglion.config.get(key)` | text, or `null` |
| `ganglion.notify(text)` | throws `HostError` with `code` `denied`, `limit` or `not_here` |
| `ganglion.emit(port, payload)`, `ganglion.call(port, request)` | throw `HostError` with a `code`; `call` returns the answer |
| `ganglion.log(...)`, `console.log(...)` | the node's log |
| `ganglion.fail(kind, message)` | ends the run as failed with this kind |

Each run starts from nothing: a variable does not live to the next one, so
what must be remembered goes into `state`. `Date` is the node's clock, in UTC.

## Events (optional)

The reader publishes nothing by default. To let other modules be linked to it,
declare an output in `manifest.yaml`
(`ports: {emits: {reading: {value: number, online: boolean}}}`) and call
`ganglion.emit("reading", {value: reading.value, online: reading.online})` in
`reported`. The payload must fit the port's shape, or the run fails as
`module.format`. Delivery is at least once.

## Calls (optional)

To let another module ask for the reading, declare a served port
(`ports: {serves: {last: {in: {}, out: {value: number, online: boolean}}}}`)
and return the answer from `onCall`; it must fit `out`. Answer from
`ganglion.cells.get("sample")`, so a call makes no request to the service. To
ask another module, declare `ports: calls:` and use `ganglion.call`.

## Developing

```sh
go test ./examples/modules ./modhost -run ReaderJS   # the rules on a fake service, and the template's own examples
```
