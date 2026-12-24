# ADR-0130: Write simple modules in JavaScript on QuickJS, and keep Rust for the rest

- **Status:** Proposed
- **Date:** 2026-12-24
- **Deciders:** Igor Artasevych
- **Spec:** [7.5](../spec.md#75-runner-and-wasm-modules) (R-RUN-1, R-RUN-2, R-RUN-5, R-RUN-9, R-RUN-19), [9.4](../spec.md#94-skill-compilation-p3); [design](../design/js-modules-design.md); would supersede the default language of [ADR-0063](0063-module-language.md); [ADR-0005](0005-wasm-on-wazero-for-modules.md), [ADR-0011](0011-module-abi.md), [ADR-0061](0061-local-modules-built-from-source.md), [ADR-0068](0068-vouch-for-module-source-per-file-and-vetted-crates.md)

## Context

The agent writes modules in Rust (ADR-0063). A build takes a minute or more and about 1 GB of memory,
and a node without a Rust toolchain builds nothing. Most modules are small: one HTTP request, some
JSON, a few rules. For them the compile step is most of the write, try and fix loop.

The owner suggested (2026-12-24) letting the agent also write simple modules in JavaScript, as another
project of theirs does with [igorrius/qjs](https://github.com/igorrius/qjs): QuickJS-NG compiled to
WebAssembly and run by wazero, without cgo. The owner then chose the scope: JavaScript for simple
modules, Rust stays, and existing modules are not rewritten.

Measured on 2026-12-24 with qjs v0.1.2 (QuickJS-NG 0.18.0, wazero 1.12) on a shared amd64 cloud VM:

| Check | Result |
|---|---|
| Engine compiled, once per process | 0.5 s |
| Fresh instance, module loaded, one call with one host call and 60 JSON records | 20 ms on average over 300 runs |
| Process memory | 4 MB before, 66 MB right after the compile, 27 MB after the 300 runs |
| WebAssembly memory of an idle instance | 384 KiB |
| Allocation loop with a 2, 8, 16 or 32 MiB limit | `out of memory` in the script; the instance grew less than 0.5 MiB past the limit |
| Endless loop with a 300 ms context deadline | Stopped after 315 ms |
| Endless recursion with a 512 KiB stack | The instance broke with an out-of-bounds trap, and closing it panicked in Go |
| Files | With no `CWD` option the process's working directory is mounted, and `std.loadFile` read a file from it |

## Options

### A. The qjs library as a second engine in the runner

The runner starts a QuickJS instance for a JavaScript module and gives it the same host functions,
through the same checks.

### B. QuickJS as one more guest on ganglion's own ABI

A prebuilt `.wasm` holds QuickJS and glue in C that imports the `ganglion` host functions. The runner
sees an ordinary module and hands it the source as data.

### C. An interpreter written in Go (goja)

JavaScript runs in the node's process with no WebAssembly between them.

### D. Rust only

Nothing changes.

## Comparison

| Criterion | A. qjs library | B. Guest on our ABI | C. goja | D. Rust only |
|---|---|---|---|---|
| Time from an edit to a trial | Under a second | Under a second | Under a second | A minute or more |
| Toolchain on the node | None | None | None | Rust, about 1 GB of memory for a build |
| Sandbox | WebAssembly memory, and an empty file system that we must ask for | WebAssembly memory | Only the interpreter's own discipline | WebAssembly memory |
| Memory limit | QuickJS's own | wazero's | None built in for the heap | wazero's |
| Host functions | A second, thin bridge to the same Go methods | The bridge we have | A second bridge | The bridge we have |
| New code to keep | A bridge and a prelude | C glue and its own build, plus a prelude | A bridge and a prelude | None |
| Already used by the owner | Yes, in another project | No | No | Yes |

## Decision

**A**, with Rust kept. It gives the short loop with the least new code, on a library the owner
maintains and already runs. B has the cleaner boundary, and stays the way out if the library gets in
the way: a module's source and its JavaScript API would not change.

- **The language rule** replaces the default of ADR-0063. JavaScript is for a module that makes a few
  requests, handles JSON and applies rules. Rust is for heavy computation, large data, a library that
  exists as a crate, pages (`web-template`), and nodes where wazero interprets (32-bit ARM, RISC-V).
  An existing Rust module is changed in Rust. TinyGo and Go keep their places in ADR-0063.
- **The source is the artifact.** A JavaScript module is one file, `main.js`, beside `manifest.yaml`
  and `examples.yaml`. A build checks and copies it; nothing is bundled and nothing is downloaded.
- **The manifest says `language: js`.** The build's digest covers the manifest, so the engine cannot
  change after the install window. Without the field a module is WebAssembly, as today.
- **Everything around the module stays:** the rights in the manifest, the trial, the one install window,
  the journal, rollback and delivery to edges.

## Security

- **Trust boundaries:** a module's JavaScript → the node's process, through QuickJS, wazero and the
  host bridge. The library and its `qjs.wasm` are a new dependency inside the node.
- **What an attacker controls:** the module's source, which a model may have written after reading
  outside text; the data the module fetches.
- **Abuse cases:**
  - *The module calls something its manifest does not grant.* The bridge calls the same Go methods as
    a WebAssembly module's imports, and they check the manifest (R-RUN-1).
  - *The module reads or writes the node's files.* Every instance mounts a path that does not exist.
    A test tries to open, list and write files, and must fail to. The runner never leaves `CWD` empty.
  - *The module runs forever or fills memory.* Each instance has a memory and a stack limit and a
    context deadline, and is thrown away after the call.
  - *The module breaks the engine so that the library panics.* Each call and each close recovers the
    panic, and the call ends as a trap. The deep recursion above is a test case.
  - *The module runs fetched text with `eval`.* The text gets the module's rights and no more. The
    window shows those rights.
  - *A swapped `qjs.wasm`.* `go.sum` pins the library with the embedded file, and the library's CI
    rebuilds the file from its sources and compares.

## Consequences

- The agent tries a fix in under a second, and nodes without a Rust toolchain can build simple modules.
- The owner can read the exact code that runs.
- The runner has two engines to keep, and each host function has to be reachable from both. One
  conformance suite runs on both.
- The image keeps its Rust toolchain and its size.
- A JavaScript module computes more slowly than a Rust one.
- An edge has to run a core version that knows `language: js`. An older one refuses the manifest,
  because an unknown field is an error, and reports the refusal.
- The spec changes when this is accepted: R-RUN-4, R-RUN-5, R-RUN-9, R-RUN-19, section 9.4 and the
  "Language of model-written modules" row of section 11.

## Revisit when

- The library stalls, or its limits fail in use: take option B.
- New modules have stopped needing Rust: drop the toolchain from the image.
- JavaScript modules need to share code or to use packages.
