// Folds repair events (those carrying data.incident) into incidents, and lays an
// incident out as a repair tree. No DOM here, so it runs under node for tests.
export const STEPS = ["Detected", "Investigated", "Safety check", "Executed", "Verified"];

// Mirrors the event kinds in events/events.go.
export const Kind = Object.freeze({
  START: "start", OBSERVE: "observe", ALERT: "alert", ERROR: "error", INJECT: "inject", RECOVER: "recover",
  DETECT: "detect", TOOL: "tool", PROPOSE: "propose", REVIEW: "review", REJECT: "reject",
  EXECUTE: "execute", VERIFY: "verify", ESCALATE: "escalate", RESOLVE: "resolve",
  NOTIFY: "notify", OPERATOR: "operator", QUIET: "quiet",
} as const);
export type Kind = (typeof Kind)[keyof typeof Kind];

export const Status = Object.freeze({ OPEN: "open", REPAIRED: "repaired", ESCALATED: "escalated", RESOLVED: "resolved", CLOSED: "closed" } as const);
export type Status = (typeof Status)[keyof typeof Status];

// Outcome of an attempt that ran a command.
export const Outcome = Object.freeze({ FIXED: "fixed", PERSISTED: "persisted" } as const);
export type Outcome = (typeof Outcome)[keyof typeof Outcome];

// Verdict is how a command fared against one safety rule (safety.Verdict).
export interface Verdict { rule: string; passed: boolean; why?: string }

// EventData is what the agent records with an event (the events.Key* constants).
export interface EventData {
  incident?: number; check?: string; model?: string; version?: string;
  tool?: string; args?: string; output?: string; error?: string; failure?: string; thinking?: string; latency_ms?: number; prefetched?: boolean;
  command?: string; reason?: string; diagnosis?: string; cause?: string; confidence?: number; risk?: string; steps?: number;
  checks?: Verdict[]; next_steps?: string[]; input_tokens?: number; output_tokens?: number;
  seconds?: number; action?: string; restart?: boolean; channel?: string; total?: number;
  [key: string]: unknown;
}

export interface AgentEvent { id: number; time: string; kind: string; summary: string; data?: EventData }

export interface Step { time: string; tool?: string; args?: string; output?: string; error?: string; thinking?: string; ms?: number; prefetched: boolean }
export interface Rejected { time: string; command?: string; reason?: string; diagnosis?: string; thinking?: string; checks?: Verdict[] }
// Decision is a model's decision with its event's data: also a review's.
export interface Decision extends EventData { summary: string; time: string; tokens: number }

export interface Attempt {
  steps: Step[]; rejected: Rejected[]; reviews: Decision[]; decision: Decision | null; error: string;
  ran: boolean; ranAt: string; runError: string; outcome: Outcome | null; verify: string; verifiedAt: string;
}

export interface Incident {
  id: number; check: string; start: string; end: string; detail: string; alert: string; status: Status;
  attempts: Attempt[]; pending: Attempt; seconds: number | null; rev: number;
  escalation: { time: string; reason: string; diagnosis: string; nextSteps: string[] } | null;
  notified: { time: string; summary: string }[]; operator: { time: string; action?: string; summary: string }[]; resolved: string;
}

export interface Incidents { list: Incident[]; byId: Map<number, Incident>; rev: number }

// rev counts the events folded in, so views can tell when something changed.
export function newIncidents(): Incidents {
  return { list: [], byId: new Map(), rev: 0 };
}

function newIncident(id: number, e: AgentEvent): Incident {
  return {
    id, check: e.data?.check || "", start: e.time, end: e.time, detail: e.summary, alert: e.summary,
    status: Status.OPEN, attempts: [], pending: newAttempt(), seconds: null, rev: 0,
    escalation: null, notified: [], operator: [], resolved: "",
  };
}

// An attempt is one investigation: tool steps, turned-back and reviewed proposals,
// then a decision (or an error), then maybe a command run and its outcome.
function newAttempt(): Attempt {
  return { steps: [], rejected: [], reviews: [], decision: null, error: "", ran: false, ranAt: "", runError: "", outcome: null, verify: "", verifiedAt: "" };
}

const tokensOf = (d: EventData) => (d.input_tokens || 0) + (d.output_tokens || 0);

export function addEvent(state: Incidents, e: AgentEvent) {
  const d: EventData = e.data || {};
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
    case Kind.REVIEW:
      settle(inc);
      inc.pending.reviews.push({ summary: e.summary, time: e.time, ...d, tokens: tokensOf(d) });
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
      } else if (last && d.command) { // the command failed; other errors, such as a notification's, aren't the attempt's
        last.runError = e.summary;
      }
      break;
    case Kind.EXECUTE:
      if (last) { last.ran = true; last.ranAt = e.time; }
      break;
    case Kind.VERIFY:
      inc.status = Status.REPAIRED;
      inc.seconds = d.seconds ?? null;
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
      inc.notified.push({ time: e.time, summary: e.summary });
      break;
    case Kind.OPERATOR:
      inc.operator.push({ time: e.time, action: d.action, summary: e.summary });
      if (d.action === "retry") inc.status = Status.OPEN;
      break;
    case Kind.RESOLVE:
      if (inc.status === Status.OPEN) inc.status = d.restart ? Status.CLOSED : Status.RESOLVED;
      inc.resolved = e.summary;
      break;
  }
}

// settle marks the previous attempt's command as not having fixed the problem once
// FieldMedic starts investigating again.
function settle(inc: Incident) {
  const last = inc.attempts.at(-1);
  if (last?.ran && !last.outcome && !started(inc.pending)) {
    last.outcome = Outcome.PERSISTED;
  }
}

const started = (a: Attempt) => a.steps.length > 0 || a.rejected.length > 0 || a.reviews.length > 0;

// How far an incident got: index into STEPS of the last step reached, and whether it failed there.
export function progress(inc: Incident): { step: number; failed: boolean } {
  const a = inc.attempts.at(-1);
  const investigating = started(inc.pending);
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
export const active = (inc: Incident) => inc.status === Status.OPEN || (inc.status === Status.ESCALATED && !inc.resolved);

// Drops finished incidents that ended before cutoff (a Date). Active ones stay.
export function pruneIncidents(state: Incidents, cutoff: Date) {
  const kept = state.list.filter((i) => active(i) || new Date(i.end) >= cutoff);
  if (kept.length === state.list.length) return; // so views keyed on rev stay put
  state.list = kept;
  state.byId = new Map(kept.map((i) => [i.id, i]));
  state.rev++;
}

export function stats(state: { list: Incident[] }) {
  const all = state.list;
  const times = all.flatMap((i) => (i.status === Status.REPAIRED && i.seconds != null ? [i.seconds] : [])).sort((a, b) => a - b);
  const attempts = all.flatMap((i) => i.attempts);
  return {
    incidents: all.length,
    repaired: all.filter((i) => i.status === Status.REPAIRED).length,
    escalated: all.filter((i) => i.status === Status.ESCALATED).length,
    rejected: attempts.reduce((n, a) => n + a.rejected.length, 0) + all.reduce((n, i) => n + i.pending.rejected.length, 0),
    median: times.length ? times[Math.floor(times.length / 2)] : null,
    calls: attempts.reduce((n, a) => n + (a.decision?.steps || 1), 0),
    tokens: attempts.reduce((n, a) => n + (a.decision?.tokens || 0) + a.reviews.reduce((m, r) => m + r.tokens, 0), 0),
  };
}

// Events from before checklists were recorded count as passing.
const passedChecks = (checks?: Verdict[]) => !checks || checks.every((c) => c.passed);

export interface TreeNode { time?: string; kind: string; label: string; detail?: string; checks?: Verdict[]; passed: boolean }
export interface TreeRow { attempt: number; live: boolean; nodes: TreeNode[] }

// repairTree is one row per attempt: probes and generated commands in order, then
// the run and the check that followed.
export function repairTree(inc: Incident): TreeRow[] {
  const attempts = [...inc.attempts];
  if (started(inc.pending)) attempts.push(inc.pending);
  return attempts.map((a, i) => {
    const nodes: TreeNode[] = [
      ...a.steps.map((s) => ({ time: s.time, kind: "probe", label: s.tool || "", detail: s.args, passed: !s.error })),
      ...a.rejected.map((r) => ({ time: r.time, kind: "candidate", label: r.command || "", detail: r.reason, checks: r.checks, passed: false })),
      ...a.reviews.map((r) => ({ time: r.time, kind: "review", label: "Second opinion", detail: r.summary, passed: true })),
    ].sort((x, y) => x.time.localeCompare(y.time));
    const d = a.decision;
    if (a.error) nodes.push({ kind: "failed", label: "No decision", detail: a.error, passed: false });
    else if (d?.command) nodes.push({ kind: "candidate", label: d.command, detail: d.summary, checks: d.checks, passed: passedChecks(d.checks) });
    else if (d) nodes.push({ kind: "escalate", label: "Ask a person", detail: d.reason || d.summary, passed: true });
    if (a.runError) nodes.push({ kind: "run", label: "Run", detail: a.runError, passed: false });
    else if (a.ran) nodes.push({ kind: "run", label: "Run", passed: true });
    if (a.outcome === Outcome.FIXED) nodes.push({ kind: "check", label: "Repaired", detail: a.verify, passed: true });
    if (a.outcome === Outcome.PERSISTED) nodes.push({ kind: "check", label: "Still over", passed: false });
    return { attempt: i + 1, live: a === inc.pending, nodes };
  });
}

// ---- Repair tree layout, in SVG units

export const TREE = { w: 150, h: 34, gap: 52, rowH: 72, left: 92, top: 18, perLine: 5 };
const NODE_CHARS = 21; // that fit in a node

const clip = (s: string, n: number) => (s.length > n ? s.slice(0, n - 1) + "…" : s);

// layoutTree places repairTree's rows, the alert leading the first. Each attempt
// starts a line and wraps after TREE.perLine steps. An edge leaving a rejected
// command is bad: the model was told why and carried on.
export interface Layout {
  width: number; height: number;
  labels: { x: number; y: number; text: string }[];
  nodes: { node: TreeNode; x: number; y: number; text: string }[];
  edges: { bad: boolean; d: string; label: { x: number; y: number } | null }[];
}

export function layoutTree(rows: TreeRow[], alert: TreeNode): Layout {
  let lines = 0;
  const laid = rows.map((r) => {
    const steps = r.attempt === 1 ? [alert, ...r.nodes] : r.nodes;
    const first = lines;
    lines += Math.max(1, Math.ceil(steps.length / TREE.perLine));
    return { r, steps, first };
  });
  const at = (first: number, i: number) => ({
    x: TREE.left + (i % TREE.perLine) * (TREE.w + TREE.gap),
    y: TREE.top + (first + Math.floor(i / TREE.perLine)) * TREE.rowH,
  });
  const cols = Math.min(TREE.perLine, Math.max(1, ...laid.map((l) => l.steps.length)));
  const out: Layout = {
    width: TREE.left + cols * (TREE.w + TREE.gap) - TREE.gap + 4,
    height: TREE.top * 2 + Math.max(1, lines) * TREE.rowH - (TREE.rowH - TREE.h),
    labels: [], nodes: [], edges: [],
  };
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
          bad,
          d: wrapped ? `M${p.x + TREE.w / 2},${p.y + TREE.h} V${mid} H${x + TREE.w / 2} V${y - 2}` : `M${p.x + TREE.w},${y + TREE.h / 2} H${x - 2}`,
          label: bad ? (wrapped ? { x: (p.x + x + TREE.w) / 2, y: mid - 5 } : { x: x - TREE.gap / 2, y: y + TREE.h / 2 - 7 }) : null,
        });
      }
      out.nodes.push({ node: n, x, y, text: clip(n.label, NODE_CHARS) });
    });
  }
  return out;
}

export function anatomy(cmd: string) {
  const f = cmd.trim().split(/\s+/);
  const verbs = f[0] === "docker" ? 2 : 1;
  return { verb: f.slice(0, verbs).join(" "), flags: f.slice(verbs, -1).join(" "), target: f.length > verbs ? f[f.length - 1] : "" };
}

export function proofSummary(checks: Verdict[]) {
  return checks.every((c) => c.passed)
    ? "Every rule held, so the command was allowed to run."
    : "The check stopped at the first broken rule; the command never ran.";
}

// Folds a whole incident's events, e.g. one loaded from history.
export function foldIncident(evs: AgentEvent[]): Incident | null {
  const state = newIncidents();
  evs.forEach((e) => addEvent(state, e));
  return state.list[0] || null;
}
