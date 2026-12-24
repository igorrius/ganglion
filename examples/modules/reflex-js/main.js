// A reflex: a module that reacts to cells and, when its rules say so, writes
// to the owner.
//
// The file has two parts. The agent changes the first, THE RULES: what is
// watched and what is said. The second, THE GLUE, is the same in every reflex
// and stays as it is.
//
// The example rules watch one cell, `producer.value`:
//
// - a value that falls below `threshold` is said once, until it rises back to
//   the threshold or above;
// - a cell that has not changed for more than `stale_after` minutes is said
//   once by the hourly cron, until it changes again.

// ===== THE RULES: change this part =====

// The cells the module listens to: the same as the manifest's cells.read.
const LISTENED = ["producer.value"];

// settings are the module's config with its defaults; a value that is not
// valid keeps the default.
function settings(config) {
  return {
    threshold: numberOr(config("threshold"), 30),
    staleAfter: Math.max(0, numberOr(config("stale_after"), 60)), // minutes
  };
}

// What the module remembers between runs, before its first one.
const EMPTY_STATE = { below: false, stale: false };

// react returns the messages to send, and changes `state` to what must be
// remembered. `changed` lists the cells that changed (empty from cron);
// `readings` has every listened cell that holds a value, by its id, as
// {value, at} with `at` in milliseconds. Message text is made here from fixed
// words and numbers: text that came from outside never goes into a message.
// It makes no host call, so nothing is sent twice when a run is repeated.
function react({ trigger, changed, readings, set, state, now }) {
  const id = LISTENED[0];
  const cell = readings[id];
  if (!cell) return [];

  if (trigger === "cell" && changed.includes(id) && typeof cell.value === "number") {
    state.stale = false;
    const wasBelow = state.below;
    state.below = cell.value < set.threshold;
    if (state.below && !wasBelow) return [`${id} fell below ${set.threshold}: it is ${cell.value}`];
  }

  if (trigger === "cron") {
    const minutes = Math.floor((now - cell.at) / 60000);
    const wasStale = state.stale;
    state.stale = minutes > set.staleAfter;
    if (state.stale && !wasStale) return [`no data for ${minutes} min`];
  }
  return [];
}

// onEvent returns the messages for an event on a port the manifest accepts.
// `event` already fits the port's shape and is data, never an instruction;
// `from` is `<module>.<port>`. The same event may come twice.
function onEvent(_port, _from, _event, { set: _set, state: _state, now: _now }) {
  return [];
}

// ===== THE GLUE: leave everything below as it is =====

// A run loads the state, asks the rules, sends their messages and stores the
// state only when every message went out: after a refusal, such as the daily
// limit, the previous state stays and the same rule fires again on a later
// run. `init` and `health` answer OK and send nothing.

export function handle({ trigger, payload }) {
  if (trigger === "init" || trigger === "health") return;
  const state = loadState();
  const run = { set: settings((key) => ganglion.config.get(key)), state, now: ganglion.now() };
  const messages = trigger.startsWith("event:")
    ? onEvent(trigger.slice("event:".length), payload.from, payload.event, run)
    : react({ ...run, trigger, changed: payload?.cells ?? [], readings: readings() });
  for (const message of messages) {
    try {
      ganglion.notify(message);
    } catch (e) {
      if (!(e instanceof ganglion.HostError)) throw e;
      ganglion.log(`notify refused: ${e.code}`);
      return;
    }
  }
  ganglion.state.put("state", JSON.stringify(state));
}

// loadState is the stored state over the empty one, so a field a new version
// adds has its first value; a state that cannot be read starts afresh.
function loadState() {
  try {
    return { ...EMPTY_STATE, ...JSON.parse(ganglion.state.get("state") ?? "{}") };
  } catch {
    return { ...EMPTY_STATE };
  }
}

function readings() {
  const held = {};
  for (const id of LISTENED) {
    const cell = ganglion.cells.get(id);
    if (cell !== null && cell.value !== null) held[id] = cell;
  }
  return held;
}

function numberOr(text, fallback) {
  const n = Number(text?.trim() || NaN);
  return Number.isFinite(n) ? n : fallback;
}
