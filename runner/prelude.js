// The prelude of a JavaScript module (R-RUN-21, ADR-0130). It runs before the
// module, takes the host bridge out of the global object, builds `ganglion`
// over it and evaluates to the function that runs one call.
(() => {
  const bridge = globalThis.__ganglion_host;
  delete globalThis.__ganglion_host;
  const { parse, stringify } = JSON;

  // host calls a host function with strings and returns {code, value}: a code
  // below zero is a refusal, as a WebAssembly module gets it.
  const host = (name, a = "", b = "") => parse(bridge(stringify([name, String(a), String(b)])));
  const json = (v) => stringify(v) ?? "null";

  class HostError extends Error {
    constructor(what, code) {
      super(`${what}: ${code}`);
      this.name = "HostError";
      this.code = code;
    }
  }
  class Failure extends Error {
    constructor(kind, text) {
      super(text);
      this.kind = kind;
    }
  }

  // refused throws the refusal of a call by its name; names are by code, from -1 down.
  const refused = (what, code, names) => {
    throw new HostError(what, names[-code - 1] ?? "failed");
  };
  const lookup = (name, key) => {
    const r = host(name, key);
    return r.code < 0 ? null : r.value;
  };
  const text = (what, v) => {
    if (typeof v !== "string") throw new TypeError(`${what} is a string; use JSON.stringify for anything else`);
    return v;
  };

  const now = () => Number(host("now").value);

  const ganglion = {
    HostError,
    now,
    log: (...parts) => {
      host("log", parts.map((p) => (typeof p === "string" ? p : p instanceof Error ? String(p) : json(p))).join(" "));
    },
    config: { get: (key) => lookup("config_get", key) },
    secret: { get: (name) => lookup("secret_get", name) },
    state: {
      get: (key) => lookup("state_get", key),
      put: (key, value) => {
        host("state_put", key, text("a state value", value));
      },
    },
    http: {
      fetch: (url, { method = "GET", headers = {}, body = "" } = {}) => {
        const sent = {};
        for (const [k, v] of Object.entries(headers)) sent[k] = String(v);
        const r = host("http_fetch", json({ method, url: String(url), headers: sent, body: text("a request body", body) }));
        const { error, status, headers: got, body: answer } = r.code < 0 ? { error: "bad request" } : parse(r.value);
        if (error) throw new HostError("http.fetch", error);
        return { status, headers: got ?? {}, body: answer, json: () => parse(answer) };
      },
    },
    cells: {
      get: (id) => {
        const v = lookup("cell_get", id);
        if (v === null) return null;
        const { value, at_ms: at } = parse(v);
        return { value, at };
      },
      report: (name, value) => {
        const { code } = host("cell_report", name, json(value));
        if (code < 0) refused(`cells.report ${name}`, code, ["denied", "format"]);
      },
    },
    notify: (message) => {
      const { code } = host("notify", message);
      if (code < 0) refused("notify", code, ["denied", "limit", "not_here"]);
    },
    emit: (port, payload) => {
      const { code } = host("emit", port, json(payload));
      if (code < 0) refused(`emit ${port}`, code, ["denied", "format", "not_here", "failed"]);
    },
    call: (port, request) => {
      const { code, value } = host("call", port, json(request));
      if (code < 0) refused(`call ${port}`, code, ["denied", "format", "not_here", "failed", "unavailable"]);
      return parse(value);
    },
    fail: (kind, message) => {
      throw new Failure(String(kind), String(message));
    },
    unknownTrigger: () => {
      throw new Failure("module.exception", "unknown trigger");
    },
  };
  for (const part of Object.values(ganglion)) Object.freeze(part);
  Object.defineProperty(globalThis, "ganglion", { value: Object.freeze(ganglion) });

  // The clock is the node's: a trial runs under a virtual one.
  const RealDate = Date;
  const NodeDate = new Proxy(RealDate, {
    construct: (target, args, newTarget) => Reflect.construct(target, args.length ? args : [now()], newTarget),
    apply: () => new NodeDate().toString(),
    get: (target, key) => (key === "now" ? now : Reflect.get(target, key)),
  });
  RealDate.prototype.constructor = NodeDate;
  globalThis.Date = NodeDate;

  // What the engine brings for a command line. Its files and processes are not
  // there anyway: the instance mounts nothing.
  for (const name of ["std", "os", "bjson", "scriptArgs", "print", "performance"]) delete globalThis[name];
  const { log } = ganglion;
  globalThis.console = Object.freeze({ log, info: log, warn: log, error: log, debug: log });

  // describe is an exception as the log shows it.
  const describe = (e) => {
    if (e instanceof Failure) return e.message;
    return e instanceof Error ? `${e.name}: ${e.message}\n${e.stack ?? ""}`.trim() : `thrown: ${String(e)}`;
  };

  // An InternalError (the memory limit, a string too long) is not caught here
  // or by the module: QuickJS ends the call with it.
  return async (input) => {
    const main = globalThis.__ganglion_main;
    delete globalThis.__ganglion_main;
    try {
      if (typeof main.handle !== "function") throw new Error("main.js does not export handle");
      const result = await main.handle(parse(input));
      return stringify({ ok: true, result });
    } catch (e) {
      return stringify({ ok: false, kind: e instanceof Failure ? e.kind : "module.exception", error: describe(e) });
    }
  };
})();
