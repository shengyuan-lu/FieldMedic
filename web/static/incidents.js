// Folds repair events (those carrying data.incident) into incidents, and lays an
// incident out as a repair tree. No DOM here, so it runs under node for tests.
const STEPS = ["Detected", "Investigated", "Safety check", "Executed", "Verified"];

// Mirrors the event kinds in events/events.go.
const Kind = Object.freeze({
  START: "start", OBSERVE: "observe", ALERT: "alert", ERROR: "error", INJECT: "inject", RECOVER: "recover",
  DETECT: "detect", TOOL: "tool", PROPOSE: "propose", REJECT: "reject",
  EXECUTE: "execute", VERIFY: "verify", ESCALATE: "escalate", RESOLVE: "resolve",
  NOTIFY: "notify", OPERATOR: "operator",
});

const Status = Object.freeze({ OPEN: "open", REPAIRED: "repaired", ESCALATED: "escalated", RESOLVED: "resolved" });

// Outcome of an attempt that ran a command.
const Outcome = Object.freeze({ FIXED: "fixed", PERSISTED: "persisted" });

// rev counts the events folded in, so views can tell when something changed.
function newIncidents() {
  return { list: [], byId: new Map(), rev: 0 };
}

function newIncident(id, e) {
  return {
    id, check: e.data.check || "", start: e.time, end: e.time, detail: e.summary, alert: e.summary,
    status: Status.OPEN, attempts: [], pending: newAttempt(), seconds: null, rev: 0,
    escalation: null, notified: null, operator: [], resolved: "",
  };
}

// An attempt is one investigation: tool steps and turned-back proposals, then a
// decision (or an error), then maybe a command run and its outcome.
function newAttempt() {
  return { steps: [], rejected: [], decision: null, error: "", ran: false, ranAt: "", runError: "", outcome: null, verify: "", verifiedAt: "" };
}

const tokensOf = (d) => (d.input_tokens || 0) + (d.output_tokens || 0);

function addEvent(state, e) {
  const d = e.data || {};
  const id = d.incident;
  if (id === undefined) return;
  let inc = state.byId.get(id);
  if (!inc) {
    inc = newIncident(id, e);
    state.byId.set(id, inc);
    state.list.push(inc);
    state.list.sort((a, b) => a.id - b.id);
  }
  inc.end = e.time;
  inc.rev++;
  state.rev++;
  const last = inc.attempts.at(-1);
  switch (e.kind) {
    case Kind.DETECT:
      inc.check = d.check || inc.check;
      inc.detail = inc.alert = e.summary;
      break;
    case Kind.TOOL:
      settle(inc);
      inc.pending.steps.push({ time: e.time, tool: d.tool, args: d.args, output: d.output, error: d.error, thinking: d.thinking, ms: d.latency_ms, prefetched: !!d.prefetched });
      break;
    case Kind.REJECT:
      settle(inc);
      inc.pending.rejected.push({ time: e.time, command: d.command, reason: d.reason, diagnosis: d.diagnosis, thinking: d.thinking, checks: d.checks });
      break;
    case Kind.PROPOSE:
      settle(inc);
      inc.pending.decision = { summary: e.summary, time: e.time, ...d, tokens: tokensOf(d) };
      inc.attempts.push(inc.pending);
      inc.pending = newAttempt();
      break;
    case Kind.ERROR:
      if (d.model) { // the investigation itself failed
        settle(inc);
        inc.pending.error = e.summary;
        inc.pending.decision = { summary: "No decision", time: e.time, ...d, tokens: tokensOf(d) };
        inc.attempts.push(inc.pending);
        inc.pending = newAttempt();
      } else if (last) {
        last.runError = e.summary;
      }
      break;
    case Kind.EXECUTE:
      if (last) { last.ran = true; last.ranAt = e.time; }
      break;
    case Kind.VERIFY:
      inc.status = Status.REPAIRED;
      inc.seconds = d.seconds;
      inc.detail = e.summary;
      if (last) { last.outcome = Outcome.FIXED; last.verify = e.summary; last.verifiedAt = e.time; }
      break;
    case Kind.ESCALATE:
      settle(inc);
      if (last?.ran && !last.outcome) last.outcome = Outcome.PERSISTED;
      inc.status = Status.ESCALATED;
      inc.escalation = { time: e.time, reason: e.summary, diagnosis: d.diagnosis || "", nextSteps: d.next_steps || [] };
      break;
    case Kind.NOTIFY:
      inc.notified = { time: e.time, ok: true };
      break;
    case Kind.OPERATOR:
      inc.operator.push({ time: e.time, action: d.action, summary: e.summary });
      if (d.action === "retry") inc.status = Status.OPEN;
      break;
    case Kind.RESOLVE:
      if (inc.status === Status.OPEN) inc.status = Status.RESOLVED;
      inc.resolved = e.summary;
      break;
  }
}

// settle marks the previous attempt's command as not having fixed the problem once
// FieldMedic starts investigating again.
function settle(inc) {
  const last = inc.attempts.at(-1);
  if (last?.ran && !last.outcome && inc.pending.steps.length === 0 && inc.pending.rejected.length === 0) {
    last.outcome = Outcome.PERSISTED;
  }
}

// How far an incident got: index into STEPS of the last step reached, and whether it failed there.
function progress(inc) {
  const a = inc.attempts.at(-1);
  const investigating = inc.pending.steps.length > 0 || inc.pending.rejected.length > 0;
  if (inc.status === Status.REPAIRED) return { step: 4, failed: false };
  if (inc.status === Status.OPEN && investigating) return { step: 1, failed: false };
  if (inc.status === Status.ESCALATED && a?.ran) return { step: 4, failed: true }; // ran, but didn't help
  let step = 0;
  if (a) step = 1;
  if (a?.decision?.command) step = 2;
  if (a?.ran) step = 3;
  const failed = inc.status === Status.ESCALATED || !!a?.error || !!a?.runError;
  return { step, failed };
}

// Whether the incident still needs FieldMedic or a person: open, or escalated and
// not yet cleared.
const active = (inc) => inc.status === Status.OPEN || (inc.status === Status.ESCALATED && !inc.resolved);

// Drops finished incidents that ended before cutoff (a Date). Open ones stay.
function pruneIncidents(state, cutoff) {
  state.list = state.list.filter((i) => i.status === Status.OPEN || new Date(i.end) >= cutoff);
  state.byId = new Map(state.list.map((i) => [i.id, i]));
  state.rev++;
}

function stats(state) {
  const all = state.list;
  const times = all.filter((i) => i.status === Status.REPAIRED && i.seconds != null).map((i) => i.seconds).sort((a, b) => a - b);
  const attempts = all.flatMap((i) => i.attempts);
  return {
    incidents: all.length,
    repaired: all.filter((i) => i.status === Status.REPAIRED).length,
    escalated: all.filter((i) => i.status === Status.ESCALATED).length,
    rejected: attempts.reduce((n, a) => n + a.rejected.length, 0) + all.reduce((n, i) => n + i.pending.rejected.length, 0),
    median: times.length ? times[Math.floor(times.length / 2)] : null,
    calls: attempts.reduce((n, a) => n + (a.decision?.steps || 1), 0),
    tokens: attempts.reduce((n, a) => n + (a.decision?.tokens || 0), 0),
  };
}

// passedChecks says whether a command passed every rule it was checked against;
// events from before checklists were recorded count as passing.
const passedChecks = (checks) => !checks || checks.every((c) => c.passed);

// repairTree lays an incident out as the generate-and-verify loop it ran: for each
// attempt, a row of the probes the model ran and each command it generated with the
// verifier's verdict, in order, then the run and the check that followed.
function repairTree(inc) {
  const attempts = [...inc.attempts];
  if (inc.pending.steps.length || inc.pending.rejected.length) attempts.push(inc.pending);
  return attempts.map((a, i) => {
    const nodes = [
      ...a.steps.map((s) => ({ time: s.time, kind: "probe", label: s.tool, detail: s.args, passed: !s.error })),
      ...a.rejected.map((r) => ({ time: r.time, kind: "candidate", label: r.command, detail: r.reason, checks: r.checks, passed: false })),
    ].sort((x, y) => x.time.localeCompare(y.time));
    const d = a.decision;
    if (a.error) nodes.push({ kind: "failed", label: "No decision", detail: a.error, passed: false });
    else if (d?.command) nodes.push({ kind: "candidate", label: d.command, detail: d.summary, checks: d.checks, passed: passedChecks(d.checks) });
    else if (d) nodes.push({ kind: "escalate", label: "Ask a person", detail: d.reason || d.summary, passed: true });
    if (a.runError) nodes.push({ kind: "run", label: "Run", detail: a.runError, passed: false });
    else if (a.ran) nodes.push({ kind: "run", label: "Run", passed: true });
    if (a.outcome === Outcome.FIXED) nodes.push({ kind: "check", label: "Fixed", detail: a.verify, passed: true });
    if (a.outcome === Outcome.PERSISTED) nodes.push({ kind: "check", label: "Still over", passed: false });
    return { attempt: i + 1, live: a === inc.pending, nodes };
  });
}

// ---- Repair tree layout, in SVG units; app.js draws it.

const TREE = { w: 150, h: 46, gap: 52, rowH: 84, left: 92, top: 18, perLine: 5 };
const NODE_ICONS = { alert: "⚠", probe: "🔍", candidate: "✎", failed: "✗", escalate: "👤", run: "▶", check: "◎" };
const NODE_CHARS = 19; // of a label that fits in a node

const clip = (s, n) => (s.length > n ? s.slice(0, n - 1) + "…" : s);

function nodeCaption(n) {
  if (n.kind === "candidate") return n.passed ? "verified ✓" : "rejected ✗";
  if (n.kind === "probe") return n.passed ? "read-only probe" : "probe failed";
  if (n.kind === "run") return n.passed ? "ran" : "failed";
  return "";
}

// layoutTree places repairTree's rows, with the alert leading the first attempt.
// Each attempt starts a line and wraps after TREE.perLine steps. Each node gets an
// edge from the one before it: along the line, or down to the next line where it
// wraps. An edge leaving a rejected command is bad: the verifier told the model why,
// and it carried on. order is when a node or edge appears in a replay.
function layoutTree(rows, alert) {
  let lines = 0;
  const laid = rows.map((r) => {
    const steps = r.attempt === 1 ? [alert, ...r.nodes] : r.nodes;
    const first = lines;
    lines += Math.max(1, Math.ceil(steps.length / TREE.perLine));
    return { r, steps, first };
  });
  const at = (first, i) => ({
    x: TREE.left + (i % TREE.perLine) * (TREE.w + TREE.gap),
    y: TREE.top + (first + Math.floor(i / TREE.perLine)) * TREE.rowH,
  });
  const cols = Math.min(TREE.perLine, Math.max(1, ...laid.map((l) => l.steps.length)));
  const out = {
    width: TREE.left + cols * (TREE.w + TREE.gap) - TREE.gap + 4,
    height: TREE.top * 2 + Math.max(1, lines) * TREE.rowH - (TREE.rowH - TREE.h),
    labels: [], nodes: [], edges: [],
  };
  let order = 0;
  for (const { r, steps, first } of laid) {
    out.labels.push({ x: 8, y: at(first, 0).y + TREE.h / 2 + 4, text: `Attempt ${r.attempt}${r.live ? " …" : ""}` });
    steps.forEach((n, i) => {
      const { x, y } = at(first, i);
      if (i > 0) {
        const p = at(first, i - 1);
        const bad = steps[i - 1].kind === "candidate" && !steps[i - 1].passed;
        const wrapped = p.y !== y;
        const mid = (p.y + TREE.h + y) / 2;
        out.edges.push({
          order, bad,
          d: wrapped ? `M${p.x + TREE.w / 2},${p.y + TREE.h} V${mid} H${x + TREE.w / 2} V${y - 2}` : `M${p.x + TREE.w},${y + TREE.h / 2} H${x - 2}`,
          label: bad ? (wrapped ? { x: (p.x + x + TREE.w) / 2, y: mid - 5 } : { x: x - TREE.gap / 2, y: y + TREE.h / 2 - 7 }) : null,
        });
      }
      out.nodes.push({ node: n, x, y, order: order++, text: `${NODE_ICONS[n.kind]} ${clip(n.label, NODE_CHARS)}`, caption: nodeCaption(n) });
    });
  }
  return out;
}

// proofFor is the command whose proof shows under the tree: the one picked if it
// is still there, else the last one generated. many says there are others to pick.
function proofFor(rows, picked) {
  const candidates = rows.flatMap((r) => r.nodes).filter((n) => n.kind === "candidate");
  return { shown: candidates.includes(picked) ? picked : candidates.at(-1), many: candidates.length > 1 };
}

// ---- A command's proof: what it is, and what the safety check found.

// anatomy splits a command into what it does, its options, and what it acts on.
function anatomy(cmd) {
  const f = cmd.trim().split(/\s+/);
  const verbs = f[0] === "docker" ? 2 : 1;
  return { verb: f.slice(0, verbs).join(" "), flags: f.slice(verbs, -1).join(" "), target: f.length > verbs ? f.at(-1) : "" };
}

// proofSummary says what the safety check's verdicts on a command add up to.
function proofSummary(checks) {
  if (!checks) return "No checklist was recorded for this command (from before checklists were kept).";
  return checks.every((c) => c.passed)
    ? "Every rule held, so the command was allowed to run."
    : "The check stopped at the first broken rule; the command never ran.";
}

// Folds a whole incident's events, e.g. one loaded from history.
function foldIncident(evs) {
  const state = newIncidents();
  evs.forEach((e) => addEvent(state, e));
  return state.list[0] || null;
}

if (typeof module !== "undefined") {
  module.exports = {
    STEPS, Kind, Status, Outcome, TREE, newIncidents, addEvent, progress, active, pruneIncidents, stats, foldIncident,
    repairTree, layoutTree, proofFor, anatomy, proofSummary,
  };
}
