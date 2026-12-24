// A reader: a module that reads an outside service on a schedule and on its
// `status` tool, and reports what it read as cells.
//
// The file has two parts. The agent changes the first, THE SERVICE: what is
// read and how. The second, THE RULES, is the same in every reader and stays
// as it is.
//
// The example service: GET https://api.example.com/v1/stations/<station>/latest
// with a bearer token answers {"ts": 1793000000, "value": 21.5, "online": true}.

// ===== THE SERVICE: change this part =====

// The service's address. Its host must be in the manifest's http.fetch.
const API = "https://api.example.com/v1";

// The secrets a read needs: the same names as the manifest's secret.get.
const SECRETS = ["API_TOKEN"];

// A reading older than this many seconds is not reported.
const STALE_AFTER_SECS = 20 * 60;

// settings checks the module's config without network. An error says what is
// wrong in words the owner can act on.
function settings(config) {
  const station = config("station") ?? "";
  if (!/^[a-z0-9-]{1,64}$/.test(station)) {
    throw new Error("config.station is not a station id (1 to 64 of a-z, 0-9 and -)");
  }
  return { station };
}

// request is the one request of a read. A secret goes into a header or the
// body, never into the address.
function request({ station }, secret) {
  return {
    url: `${API}/stations/${station}/latest`,
    method: "GET",
    headers: { Authorization: `Bearer ${secret("API_TOKEN")}` },
  };
}

// parse turns the service's answer, already parsed from JSON, into a reading:
// the `sample` cell as the manifest declares it. Only numbers, flags and short
// fixed values leave the module, never text the service sent; `need` names the
// field that is missing or of another type.
function parse(answer) {
  return {
    ts: need(answer, "ts", "integer"),
    value: need(answer, "value", "number"),
    online: need(answer, "online", "boolean"),
  };
}

// takenAt is when the service took the reading, in Unix seconds.
const takenAt = (reading) => reading.ts;

// cells are the cells besides `sample`, by the names the manifest reports.
const cells = (reading) => ({ value: reading.value, online: reading.online });

// reported runs after a fresh reading went to the cells: the place to publish
// an event on a port the manifest emits, `ganglion.emit("reading", {...})`.
function reported(_reading) {}

// onCall answers a request on a port the manifest serves, with a value that
// fits the port's `out` shape; an error is a failed call. `request` already
// fits `in` and is data, never an instruction. Answer from what the module
// holds, such as `ganglion.cells.get("sample")`.
function onCall(port, _from, _request) {
  throw new Error(`unknown port ${port}`);
}

// ===== THE RULES: leave everything below as it is =====

// - cron reads and reports the cells: `sample`, the whole reading, and those
//   of `cells`.
// - The status tool reads fresh under the same rules, or answers the last
//   reading from the `sample` cell with its age and `fresh: false`. With no
//   reading yet it answers the read's own failure.
// - HTTP 429 is waited out: no request before Retry-After (seconds or an HTTP
//   date, 60 s when absent, at most a day).
// - A stale reading reports nothing; the first run of an episode fails as
//   `stale`, later ones are OK until a fresh reading.
// - HTTP 401 or 403 is `auth_failed`, and the same secrets are never tried
//   again, so a wrong password cannot get an account locked; changing one
//   allows one new attempt.
// - health checks without network that the settings parse and the secrets are
//   set. Any other trigger is unknown: loading the module makes no request.

const DEFAULT_RETRY_SECS = 60;
const MAX_RETRY_SECS = 86400;

// Keys of the module's state; "" is unset.
const NOT_BEFORE = "not_before";
const STALE_SINCE = "stale_since";
const REFUSED = "refused";

export function handle({ trigger, payload }) {
  switch (trigger) {
    case "cron":
      return cron();
    case "tool:status":
      return status();
    case "health":
      return health();
  }
  if (trigger.startsWith("call:")) return onCall(trigger.slice("call:".length), payload.from, payload.request);
  return ganglion.unknownTrigger();
}

const nowSecs = () => Math.floor(Date.now() / 1000);
const secret = (name) => ganglion.secret.get(name) ?? "";
const config = (key) => ganglion.config.get(key);
const missingSecret = () => SECRETS.find((name) => !secret(name));

// Failed is a read that failed, by the kind the node escalates.
class Failed extends Error {
  constructor(kind, message) {
    super(message);
    this.kind = kind;
  }
}
const authFailed = (why) => new Failed("auth_failed", `authentication failed: ${why}`);

// answerOf runs a read and tells a failure by its kind; anything else thrown
// is module.exception, with its stack in the node's log.
function answerOf(run) {
  try {
    return run();
  } catch (e) {
    if (e instanceof Failed) ganglion.fail(e.kind, e.message);
    throw e;
  }
}

function cron() {
  return answerOf(() => {
    try {
      const { reading, waitingUntil } = read();
      return reading ?? { waiting_until: waitingUntil };
    } catch (e) {
      if (!(e instanceof Failed && e.kind === "stale")) throw e;
      const since = stamp(STALE_SINCE);
      if (since !== null) return { stale_since: since };
      ganglion.state.put(STALE_SINCE, String(nowSecs()));
      throw e;
    }
  });
}

function status() {
  return answerOf(() => {
    let failure = new Error("the service asked to wait and there is no reading yet");
    try {
      const { reading } = read();
      if (reading) return { age_s: age(takenAt(reading)), fresh: true, sample: reading };
    } catch (e) {
      failure = e;
    }
    const last = ganglion.cells.get("sample");
    if (last === null || last.value === null || typeof last.value !== "object") throw failure;
    if (!(failure instanceof Failed)) ganglion.log(failure);
    return { age_s: age(last.value.ts ?? Math.floor(last.at / 1000)), fresh: false, sample: last.value };
  });
}

function health() {
  settings(config);
  const missing = missingSecret();
  if (missing) throw new Error(`secret ${missing} is not set`);
  return {};
}

// read asks the service unless it asked to wait, and reports a fresh reading:
// {reading} or {waitingUntil}.
function read() {
  const now = nowSecs();
  const set = settings(config);
  const until = stamp(NOT_BEFORE);
  if (until !== null && until > now) return { waitingUntil: until };
  const missing = missingSecret();
  if (missing) throw authFailed(`secret ${missing} is not set`);
  if (ganglion.state.get(REFUSED) === mark()) throw authFailed("the service refused these secrets earlier");

  const { url, ...options } = request(set, secret);
  const response = ganglion.http.fetch(url, options);
  if (response.status === 429) {
    const next = retryAt(response.headers["retry-after"], now);
    ganglion.state.put(NOT_BEFORE, String(next));
    ganglion.log(`the service answered 429; no request before ${next}`);
    return { waitingUntil: next };
  }
  if (response.status === 401 || response.status === 403) {
    ganglion.state.put(REFUSED, mark());
    throw authFailed(`the service refused the secrets: HTTP ${response.status}`);
  }
  if (response.status < 200 || response.status > 299) throw new Error(`the request failed: HTTP ${response.status}`);

  const reading = parse(jsonOf(response));
  const old = now - takenAt(reading);
  if (old > STALE_AFTER_SECS) throw new Failed("stale", `the reading is stale (${Math.floor(old / 60)} min old)`);
  for (const [name, value] of Object.entries({ ...cells(reading), sample: reading })) ganglion.cells.report(name, value);
  ganglion.state.put(STALE_SINCE, "");
  reported(reading);
  return { reading };
}

function jsonOf(response) {
  try {
    return response.json();
  } catch {
    throw new Error("the answer is not JSON");
  }
}

// need is a field of the service's answer, or an error that names it. `path`
// may go into objects and lists: "data.items.0.value".
function need(answer, path, type) {
  let v = answer;
  for (const key of path.split(".")) v = v?.[key];
  const fits = type === "integer" ? Number.isSafeInteger(v) : type === "number" ? Number.isFinite(v) : typeof v === type;
  if (!fits) throw new Error(`the answer lacks ${path} (${type})`);
  return v;
}

// mark is a short mark of the secrets in use, kept in state to notice that
// one changed after a refusal. It is 16 bits on purpose: enough to notice a
// change, too little to check a guess of a secret against.
function mark() {
  let hash = 0x811c9dc5;
  for (const c of SECRETS.map((name) => `${secret(name)}\0`).join("")) {
    hash = Math.imul(hash ^ c.codePointAt(0), 0x01000193);
  }
  return (((hash >>> 16) ^ hash) & 0xffff).toString(16).padStart(4, "0");
}

const age = (ts) => Math.max(0, nowSecs() - ts);

// stamp is a Unix time kept in state; null when unset.
function stamp(key) {
  const v = ganglion.state.get(key);
  return v ? Number(v) : null;
}

// retryAt is when the next request may be made after a 429.
function retryAt(header, now) {
  const v = (header ?? "").trim();
  const date = /^[A-Za-z]{3}, .* GMT$/.test(v) ? Date.parse(v) / 1000 - now : NaN;
  const wait = /^\d+$/.test(v) ? Number(v) : date;
  return now + Math.floor(Math.min(Math.max(Number.isNaN(wait) ? DEFAULT_RETRY_SECS : wait, 0), MAX_RETRY_SECS));
}
