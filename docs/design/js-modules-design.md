# Simple modules in JavaScript: design

Status: approved by the owner on 2026-12-24. The choice of the engine and
its comparison are in [ADR-0130](../adr/0130-simple-modules-in-javascript-on-quickjs-beside-rust.md).

Marks: **(owner)** the owner decided it; **(call)** the author's call, open to correction.

## 1. Why

The owner asked to let the agent write simple modules in JavaScript, as another project of theirs does
**(owner)**. The reason is taken to be the short loop: the agent writes, tries and fixes a module in
seconds, without a compiler **(call)**.

Goals:

1. The agent turns a plain request into a JavaScript module and one install window.
2. A JavaScript module has the rights, limits, trial and journal a Rust one has.
3. Rust modules keep working and are not rewritten **(owner)**.

Not goals: npm packages, TypeScript, several source files, pages in JavaScript, a smaller image.

It would be a failure if a JavaScript module could do anything its manifest does not say, or if the
owner had to know which language a module is in.

## 2. What a module looks like

`workspace/modules/<name>/` holds `manifest.yaml`, `examples.yaml` and `main.js`. The manifest gains
one line, `language: js`.

```js
// Every 30 minutes: read the station and report its value.
export function handle({ trigger }) {
  if (trigger !== "cron") return ganglion.unknownTrigger();

  const station = ganglion.config.get("station");
  const res = ganglion.http.fetch(`https://api.example.com/v1/stations/${station}/latest`, {
    headers: { Authorization: `Bearer ${ganglion.secret.get("API_TOKEN")}` },
  });
  if (res.status === 401) ganglion.fail("auth_failed", "the token was refused");
  if (res.status !== 200) throw new Error(`status ${res.status}`);

  const { value, online } = res.json();
  ganglion.cells.report("value", value);
  ganglion.cells.report("online", online);
}
```

- `handle` gets `{trigger, payload}`, the input a Rust module gets. What it returns is the result. It
  may be `async`.
- An exception ends the run as `module.exception`. `ganglion.fail(kind, text)` ends it with a kind of
  the module's own, such as `auth_failed`.
- Host calls are synchronous and use plain values.

| JavaScript | Host function | When it is refused |
|---|---|---|
| `ganglion.log(text)` | `log` | — |
| `ganglion.now()`, `Date` | `now_ms` | — |
| `ganglion.config.get(key)` | `config_get` | `null` |
| `ganglion.secret.get(name)` | `secret_get` | `null` |
| `ganglion.state.get(key)`, `.put(key, value)` | `state_get`, `state_put` | `null`; a write is dropped and logged |
| `ganglion.http.fetch(url, options)` | `http_fetch` | throws `HostError` |
| `ganglion.cells.get(id)` | `cell_get` | `null` |
| `ganglion.cells.report(name, value)` | `cell_report` | throws `HostError` |
| `ganglion.notify(text)` | `notify` | throws `HostError` with `code` (`denied`, `limit`, `not_here`) |
| `ganglion.emit(port, payload)` | `emit` | throws `HostError` with `code` |
| `ganglion.call(port, request)` | `call` | throws `HostError` with `code` |

## 3. What changes in the node

```mermaid
flowchart LR
  A[main.js + manifest.yaml] --> B[builder: check the syntax]
  B --> T[trial on examples.yaml]
  T --> W[install window, one press]
  W --> S[(module store)]
  S --> R[runner]
  S --> E[edge]
  R --> Q[QuickJS engine]
  R --> Z[WebAssembly engine]
  Q --> H[host functions, checked by the manifest]
  Z --> H
```

- **`runner`.** `Load` picks the engine by the manifest's `language`. The host functions already have a
  Go part that takes plain values (`emit`, `call`, `cellGet`, `cellReport`, `notify`, `fetch`); the state,
  secret and config ones get the same split. The JavaScript bridge is one Go function that takes a name
  and JSON and calls those methods. A prelude in JavaScript builds the `ganglion` object over it.
- **Each call gets a fresh instance**, as now (R-RUN-2). The engine is compiled on the first JavaScript
  module, so a node without one pays nothing.
- **Limits.** `limits.memory` is QuickJS's heap limit and `limits.timeout` the context's deadline. The
  stack limit is 40 KiB, about 120 nested calls **(call)**: the engine is built with a WebAssembly
  stack of 64 KiB, and measured limits of 64 KiB and more let an endless recursion break the instance
  instead of throwing a `RangeError`.
- **Time.** The prelude makes `Date` read the node's clock, so a trial's virtual time works. The library
  has no option for the clock.
- **`builder`.** A folder is JavaScript when its manifest says so. The build compiles `main.js` without
  running it, refuses a file over 256 KiB **(call)** or any `import`, and answers with the syntax error's
  line. It needs no sandboxed process and no toolchain, so `Can` always lists JavaScript.
- **Provenance** (ADR-0068). The record per file stays. There are no dependencies, so a build of files
  the node's tools wrote from a clean session answers clean.
- **`modstore`.** `Wasm` becomes `Code` in the build types, and a JavaScript version is stored as
  `<digest>.js`. The digest is made the same way. The check for the WebAssembly header applies to
  WebAssembly builds only.
- **`edge`.** It receives the same two files. An edge too old for `language: js` refuses the manifest and
  reports it, and the core's card shows the refusal.
- **`modtrial`, the window, the journal.** The logic does not change. The window says "JavaScript" or
  "Rust" beside the size **(call)**.

## 4. What the agent knows

- **Templates.** `reader-js` and `reflex-js` stand beside the Rust ones. `reader-js` keeps the rules every
  reader shares (wait out HTTP 429, report stale data once, never repeat a refused login, answer from
  cells) in a marked part of `main.js` that the agent leaves alone.
- **The `module-writing` skill** gains the language rule of ADR-0130 and the table above. The agent picks
  the language itself and does not ask the owner.

## 5. Tests

- The runner's conformance suite (`runner/runnertest`) runs on a JavaScript module too: every host
  function, each refusal, the timeout and the memory limit.
- Hostile modules: read, list and write files; recurse without end; allocate without end; loop without
  end; return something that is not JSON. After each one the node still runs the next module.
- The trial of each template passes, with virtual time.
- A chatlab scenario: a plain request ends with one window and a running JavaScript module.
- A live check: the same on a test node, then on an edge.

## 6. Order of work

1. The engine in `runner`, with the conformance and the hostile tests.
2. `builder` and `modstore`, then edge delivery.
3. `reader-js` and the skill, up to a module installed from the chat.
4. `reflex-js`, the user guide, the live check.

Step 3 is the first point where the owner can try it. Each step is its own pull request. The issues are
sub-issues of one parent.

## 7. The library

The runner always passes a `CWD` that does not exist, so it does not depend on the library's default.
The default itself is unsafe: with no `CWD` the library mounts the process's working directory. A fix in
the library is proposed to the owner separately.
