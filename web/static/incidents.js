// Folds repair events (those carrying data.incident) into incidents. No DOM here.
const STEPS = ["Detected", "Diagnosed", "Safety check", "Executed", "Verified"];

function newIncidents() {
  return { list: [], rejected: 0 };
}

// The agent handles one incident at a time, so every event belongs to the latest one.
function addEvent(state, e) {
  const id = e.data?.incident;
  if (id === undefined) return;
  let inc = state.list[state.list.length - 1];
  if (e.kind === "detect" || !inc || inc.id !== id) {
    inc = { id, start: e.time, attempts: [], status: "open", seconds: null, reason: "", detail: e.summary, tokens: 0 };
    state.list.push(inc);
  }
  const d = e.data;
  const attempt = inc.attempts[inc.attempts.length - 1];
  switch (e.kind) {
    case "propose":
      inc.attempts.push({ diagnosis: e.summary, ...d, safety: null, ran: false });
      inc.tokens += (d.input_tokens || 0) + (d.output_tokens || 0);
      break;
    case "allow":
      if (attempt) attempt.safety = { ok: true };
      break;
    case "reject":
      if (attempt) attempt.safety = { ok: false, reason: d.reason };
      state.rejected++;
      break;
    case "execute":
      if (attempt) attempt.ran = true;
      break;
    case "error":
      if (d.model) {
        // The model call itself failed: that's an attempt with no proposal.
        inc.attempts.push({ diagnosis: "No proposal", ...d, safety: null, ran: false, error: e.summary });
        inc.tokens += (d.input_tokens || 0) + (d.output_tokens || 0);
      } else if (attempt) {
        attempt.error = e.summary;
      }
      break;
    case "verify":
      inc.status = "repaired";
      inc.seconds = d.seconds;
      inc.detail = e.summary;
      break;
    case "escalate":
      inc.status = "escalated";
      inc.reason = e.summary;
      break;
    case "resolve":
      if (inc.status === "open") inc.status = "resolved";
      inc.resolved = e.summary;
      break;
  }
}

// How far an incident got: index into STEPS of the last step reached, and whether it failed there.
function progress(inc) {
  const a = inc.attempts[inc.attempts.length - 1];
  if (inc.status === "repaired") return { step: 4, failed: false };
  let step = 0;
  if (a) step = 1;
  if (a?.safety) step = 2;
  if (a?.ran) step = 3;
  const failed = inc.status === "escalated" || a?.safety?.ok === false || !!a?.error;
  return { step, failed };
}

function stats(state) {
  const all = state.list;
  const times = all.filter((i) => i.status === "repaired").map((i) => i.seconds).sort((a, b) => a - b);
  return {
    incidents: all.length,
    repaired: times.length,
    escalated: all.filter((i) => i.status === "escalated").length,
    rejected: state.rejected,
    median: times.length ? times[Math.floor(times.length / 2)] : null,
    calls: all.reduce((n, i) => n + i.attempts.length, 0),
    tokens: all.reduce((n, i) => n + i.tokens, 0),
  };
}
