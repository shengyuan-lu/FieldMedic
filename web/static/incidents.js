// Folds repair events (those carrying data.incident) into incidents. No DOM here.
const STEPS = ["Detected", "Diagnosed", "Safety check", "Executed", "Verified"];

// Mirrors the event kinds in events/events.go.
const Kind = Object.freeze({
  START: "start", OBSERVE: "observe", ALERT: "alert", ERROR: "error", INJECT: "inject", RECOVER: "recover",
  DETECT: "detect", PROPOSE: "propose", ALLOW: "allow", REJECT: "reject",
  EXECUTE: "execute", VERIFY: "verify", ESCALATE: "escalate", RESOLVE: "resolve",
});

const Status = Object.freeze({ OPEN: "open", REPAIRED: "repaired", ESCALATED: "escalated", RESOLVED: "resolved" });

function newIncidents() {
  return { list: [] };
}

// The agent handles one incident at a time, so every event belongs to the latest one.
function addEvent(state, e) {
  const id = e.data?.incident;
  if (id === undefined) return;
  let inc = state.list[state.list.length - 1];
  if (e.kind === Kind.DETECT || !inc || inc.id !== id) {
    inc = { id, check: e.data.check, start: e.time, attempts: [], status: Status.OPEN, seconds: null, reason: "", detail: e.summary, tokens: 0, rejected: 0 };
    state.list.push(inc);
  }
  const d = e.data;
  const attempt = inc.attempts[inc.attempts.length - 1];
  switch (e.kind) {
    case Kind.PROPOSE:
      inc.attempts.push({ diagnosis: e.summary, ...d, safety: null, ran: false });
      inc.tokens += (d.input_tokens || 0) + (d.output_tokens || 0);
      break;
    case Kind.ALLOW:
      if (attempt) attempt.safety = { ok: true };
      break;
    case Kind.REJECT:
      if (attempt) attempt.safety = { ok: false, reason: d.reason };
      inc.rejected++;
      break;
    case Kind.EXECUTE:
      if (attempt) attempt.ran = true;
      break;
    case Kind.ERROR:
      if (d.model) {
        // The model call itself failed: that's an attempt with no proposal.
        inc.attempts.push({ diagnosis: "No proposal", ...d, safety: null, ran: false, error: e.summary });
        inc.tokens += (d.input_tokens || 0) + (d.output_tokens || 0);
      } else if (attempt) {
        attempt.error = e.summary;
      }
      break;
    case Kind.VERIFY:
      inc.status = Status.REPAIRED;
      inc.seconds = d.seconds;
      inc.detail = e.summary;
      break;
    case Kind.ESCALATE:
      inc.status = Status.ESCALATED;
      inc.reason = e.summary;
      break;
    case Kind.RESOLVE:
      if (inc.status === Status.OPEN) inc.status = Status.RESOLVED;
      inc.resolved = e.summary;
      break;
  }
}

// How far an incident got: index into STEPS of the last step reached, and whether it failed there.
function progress(inc) {
  const a = inc.attempts[inc.attempts.length - 1];
  if (inc.status === Status.REPAIRED) return { step: 4, failed: false };
  if (inc.status === Status.ESCALATED && a?.ran) return { step: 4, failed: true }; // ran, but didn't help
  let step = 0;
  if (a) step = 1;
  if (a?.safety) step = 2;
  if (a?.ran) step = 3;
  const failed = inc.status === Status.ESCALATED || a?.safety?.ok === false || !!a?.error;
  return { step, failed };
}

// Drops finished incidents that started before cutoff (a Date). Open ones stay.
function pruneIncidents(state, cutoff) {
  state.list = state.list.filter((i) => i.status === Status.OPEN || new Date(i.start) >= cutoff);
}

function stats(state) {
  const all = state.list;
  const times = all.filter((i) => i.status === Status.REPAIRED).map((i) => i.seconds).sort((a, b) => a - b);
  return {
    incidents: all.length,
    repaired: times.length,
    escalated: all.filter((i) => i.status === Status.ESCALATED).length,
    rejected: all.reduce((n, i) => n + i.rejected, 0),
    median: times.length ? times[Math.floor(times.length / 2)] : null,
    calls: all.reduce((n, i) => n + i.attempts.length, 0),
    tokens: all.reduce((n, i) => n + i.tokens, 0),
  };
}
