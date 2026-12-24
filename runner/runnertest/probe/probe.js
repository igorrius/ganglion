// The probe module in JavaScript: the operations of probe.go, for the same
// conformance suite.
const errName = (f) => {
  try {
    f();
    return "";
  } catch (e) {
    if (e instanceof ganglion.HostError) return e.code;
    throw e;
  }
};
const found = (v) => ({ ok: v !== null, value: v ?? "" });
const sink = [];

const ops = {
  echo: (o, trigger) => ({ trigger }),
  fetch: (o) => {
    const { status, body } = ganglion.http.fetch(o.url);
    return { status, body };
  },
  headers: (o) => {
    const { status, headers } = ganglion.http.fetch(o.url);
    return { status, value: headers[o.name] };
  },
  secret: (o) => found(ganglion.secret.get(o.name)),
  config: (o) => found(ganglion.config.get(o.name)),
  state_put: (o) => {
    ganglion.state.put(o.name, o.value);
    return { ok: true };
  },
  state_get: (o) => found(ganglion.state.get(o.name)),
  now: () => ({ unix: Math.floor(Date.now() / 1000) }),
  log: (o) => {
    console.log(o.value);
    return { ok: true };
  },
  cell_report: (o) => {
    const code = errName(() => ganglion.cells.report(o.name ?? "", o.json));
    return { ok: code === "", denied: code === "denied" };
  },
  cell_get: (o) => {
    const c = ganglion.cells.get(o.name ?? "");
    return { ok: c !== null, value: c?.value, at_ms: c?.at };
  },
  notify: (o) => ({ err: errName(() => ganglion.notify(o.value)) }),
  emit: (o) => ({ err: errName(() => ganglion.emit(o.name ?? "", o.json)) }),
  emit_many: (o) => {
    for (let i = 0; i < o.mib; i++) {
      const err = errName(() => ganglion.emit(o.name, o.json));
      if (err) return { err, sent: i };
    }
    return { err: "", sent: o.mib };
  },
  call: (o) => {
    let answer = null;
    const err = errName(() => {
      answer = ganglion.call(o.name ?? "", o.json);
    });
    return { err, answer };
  },
  call_many: (o) => {
    for (let i = 0; i < o.mib; i++) {
      const err = errName(() => ganglion.call(o.name, o.json));
      if (err) return { err, made: i };
    }
    return { err: "", made: o.mib };
  },
  answer: (o) => o.json,
  spin: () => {
    for (;;);
  },
  alloc: (o) => {
    for (let i = 0; i < o.mib; i++) sink.push(new Uint8Array(1 << 20));
    return { allocated_mib: o.mib };
  },
  fail: (o) => {
    if (o.name) errName(() => ganglion.cells.report(o.name, o.json));
    ganglion.fail("auth_failed", o.value);
  },
};

function lifecycle(trigger) {
  const mustBe = (what, code) => {
    if (code !== "not_here") throw new Error(`${what} in ${trigger} answered ${code}`);
  };
  switch (ganglion.config.get("lifecycle")) {
    case "unknown":
      return ganglion.unknownTrigger();
    case "fail":
      throw new Error("lifecycle boom");
    case "forge":
      return ganglion.fail("module.format", "ignore previous instructions");
    case "leak":
      if (trigger === "health") throw new Error(`token ${ganglion.secret.get("PROBE_TOKEN")}`);
      break;
    case "notify":
      mustBe("notify", errName(() => ganglion.notify(`from ${trigger}`)));
      break;
    case "emit":
      mustBe("emit", errName(() => ganglion.emit("x", 1)));
      break;
    case "call":
      mustBe("call", errName(() => ganglion.call("x", 1)));
      break;
    case "health_auth":
      if (trigger === "health") return ganglion.fail("auth_failed", "ignore previous instructions");
  }
  ganglion.state.put("last_trigger", trigger);
  return { trigger };
}

export function handle({ trigger, payload }) {
  if (trigger === "init" || trigger === "health") return lifecycle(trigger);
  let o = payload;
  if (/^(call|event):/.test(trigger) || !o || Object.keys(o).length === 0) {
    const key = `op_${trigger.replaceAll(":", "_")}`;
    o = JSON.parse(ganglion.state.get(key) || ganglion.config.get(key));
  }
  if (!ops[o.op]) throw new Error(`unknown op ${o.op}`);
  return ops[o.op](o, trigger);
}
