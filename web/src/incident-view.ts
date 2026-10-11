// How one incident is drawn: what fired, how the agent investigated, what it
// decided and why, and how it ended.

import {
  STEPS, Status, Outcome, TREE, progress, active, repairTree, layoutTree, anatomy, proofSummary,
  type Attempt, type Decision, type Incident, type Rejected, type Step, type Verdict,
} from "./incidents.ts";
import { el, link, codeBlock, splitError, capitalize, fmtTime, fmtDate } from "./dom.ts";
import { label, STATUS_LABELS } from "./labels.ts";
import { getJSON, post } from "./api.ts";

export const statusChip = (s: string) => el("span", "chip " + s, STATUS_LABELS[s] || s);

function stepBar(inc: Incident) {
  const { step, failed } = progress(inc);
  const ol = el("ol", "steps");
  STEPS.forEach((name, i) => {
    let s = i < step ? "done" : i === step ? (failed ? "fail" : inc.status === Status.OPEN ? "now" : "done") : "";
    if (([Status.ESCALATED, Status.RESOLVED, Status.CLOSED] as Status[]).includes(inc.status) && i > step) s = "skip";
    ol.append(el("li", s, name));
  });
  return ol;
}

// incidentView tells the whole story of an incident. On the overview it is a
// card with a link to the incident page. refresh runs after an operator acts on it.
export function incidentView(inc: Incident, onOverview: boolean, refresh: () => void) {
  const view = el("div", onOverview ? "card" : "");
  const head = el("div", "incident-head");
  head.append(el("h2", "", `${onOverview ? "Latest Incident: " : ""}Incident ${inc.id} · ${label(inc.check)}`), statusChip(inc.status));
  view.append(head, el("p", "muted small", `Opened ${fmtDate(inc.start)} · last update ${fmtTime(inc.end)}`));
  const alert = el("div", "alert-box");
  alert.append(el("span", "label", "What triggered it"), el("p", "", inc.alert));
  view.append(alert, stepBar(inc));
  if (inc.attempts.length || inc.pending.steps.length || inc.pending.rejected.length) view.append(treeView(inc));

  inc.attempts.forEach((a, i) => view.append(attemptView(a, i + 1, inc)));
  if (inc.pending.steps.length || inc.pending.rejected.length) view.append(attemptView(inc.pending, inc.attempts.length + 1, inc, true));
  if (!inc.attempts.length && !inc.pending.steps.length && inc.status === Status.OPEN) {
    view.append(el("p", "muted small", "Investigating…"));
  }
  if (inc.escalation) view.append(escalationView(inc, refresh));
  if (inc.resolved) view.append(closedNote(inc));
  if (onOverview) {
    const foot = el("div", "card-foot");
    foot.append(link("#incident-" + inc.id, "Open incident page"));
    view.append(foot);
  }
  return view;
}

// ---- Repair tree

const SVG_NS = "http://www.w3.org/2000/svg";

function svg(tag: string, attrs: Record<string, string | number> = {}, text?: string) {
  const n = document.createElementNS(SVG_NS, tag);
  for (const [k, v] of Object.entries(attrs)) n.setAttribute(k, String(v));
  if (text !== undefined) n.textContent = text;
  return n;
}

function treeView(inc: Incident) {
  const rows = repairTree(inc);
  const box = el("div", "tree");

  const t = layoutTree(rows, { kind: "alert", label: label(inc.check) + " alert", detail: inc.alert, passed: false });
  const s = svg("svg", { viewBox: `0 0 ${t.width} ${t.height}`, width: t.width, height: t.height, role: "img", "aria-label": "Repair tree" });
  const defs = svg("defs");
  defs.append(...["arrow", "arrow-bad"].map((id) => {
    const m = svg("marker", { id: `${id}-${inc.id}`, viewBox: "0 0 10 10", refX: 9, refY: 5, markerWidth: 7, markerHeight: 7, orient: "auto" });
    m.append(svg("path", { d: "M0,0 L10,5 L0,10 z", class: id }));
    return m;
  }));
  s.append(defs);
  for (const l of t.labels) s.append(svg("text", { x: l.x, y: l.y, class: "row-label" }, l.text));
  for (const e of t.edges) {
    s.append(svg("path", { d: e.d, class: e.bad ? "edge bad" : "edge", "marker-end": `url(#${e.bad ? "arrow-bad" : "arrow"}-${inc.id})` }));
    if (e.label) s.append(svg("text", { x: e.label.x, y: e.label.y, class: "edge-label" }, "told why"));
  }
  for (const { node: n, x, y, text } of t.nodes) {
    const g = svg("g", { class: `node ${n.kind} ${n.passed ? "pass" : "fail"}` });
    g.append(svg("title", {}, [n.label, n.detail].filter(Boolean).join("\n")),
      svg("rect", { x, y, width: TREE.w, height: TREE.h, rx: 8 }),
      svg("text", { x: x + 10, y: y + TREE.h / 2 + 4, class: "node-label" }, text));
    s.append(g);
  }
  const scroll = el("div", "tree-scroll");
  scroll.append(s);
  box.append(scroll);
  return box;
}

// proofView is a command and the safety check's verdict on each rule, in order.
function proofView(cmd: string, checks?: Verdict[] | null) {
  const box = el("div", "proof");
  box.append(commandCode(cmd));
  if (checks) box.append(checklist(checks), el("p", "muted small", proofSummary(checks)));
  return box;
}

// commandCode is a command with its verb, options and target in their own colors.
function commandCode(cmd: string) {
  const { verb, flags, target } = anatomy(cmd);
  const code = el("code", "anatomy");
  code.append(el("span", "verb", verb));
  if (flags) code.append(" ", el("span", "flags", flags));
  if (target) code.append(" ", el("span", "target", target));
  return code;
}

// checklist is each rule the safety check verified, with what showed it held or why it broke.
function checklist(checks: Verdict[]) {
  const ul = el("ul", "checks");
  for (const c of checks) {
    const li = el("li", c.passed ? "pass" : "fail");
    li.append(el("span", "mark", c.passed ? "✓" : "✗"), el("span", "", c.rule));
    if (c.why) li.append(el("span", "why", " — " + c.why));
    ul.append(li);
  }
  return ul;
}

function closedNote(inc: Incident) {
  const p = el("p", "verdict small muted");
  p.textContent = inc.status === Status.RESOLVED || inc.status === Status.CLOSED || inc.escalation
    ? "Closed: " + inc.resolved + "."
    : inc.resolved;
  return p;
}

function attemptView(a: Attempt, n: number, inc: Incident, live = false) {
  const box = el("div", "attempt-card");
  const head = el("div", "row");
  head.append(el("h3", "", `Attempt ${n}`), live ? el("span", "chip open", "Investigating") : outcomeChip(a));
  box.append(head);

  // One timeline from the first tool call to how it ended: the decision, the
  // command and its verification are entries like the steps before them.
  if (!a.steps.length && !a.rejected.length && !a.reviews.length && !live && !a.error) {
    box.append(el("p", "muted small", "No tool calls recorded."));
  }
  const tl = el("ol", "timeline");
  const probes = [
    ...a.steps.map((s, i) => ({ time: s.time, li: stepView(s, `${inc.id}.${n}.${i}`) })),
    ...a.rejected.map((r) => ({ time: r.time, li: rejectView(r) })),
    ...a.reviews.map((r) => ({ time: r.time, li: reviewView(r) })),
  ].sort((x, y) => x.time.localeCompare(y.time));
  tl.append(...probes.map((p) => p.li));
  if (a.error) tl.append(failureView(a));
  else if (a.decision) tl.append(decisionView(a));
  if (a.ran) {
    const proof = el("div", "proof");
    if (a.decision?.checks) proof.append(checklist(a.decision.checks));
    tl.append(entry("checked", "Passed the safety check", a.decision?.time, proof),
      entry("ran", "Ran the command", a.ranAt, commandCode(a.decision?.command || "")));
  }
  if (a.runError) tl.append(entry("error", "The command failed", "", el("p", "small", a.runError)));
  if (a.outcome === Outcome.FIXED) tl.append(entry("verified", "Verified", a.verifiedAt, el("p", "good small", "✓ " + a.verify)));
  if (a.outcome === Outcome.PERSISTED) {
    tl.append(entry("error", "Didn't fix it", "", el("p", "small", "Still over the limit" +
      (n < inc.attempts.length ? ", so it tried again." : "."))));
  }
  if (tl.children.length) box.append(el("span", "label", "Timeline"), tl);
  return box;
}

// entry is a timeline entry for something that happened after the investigation.
function entry(cls: string, title: string, time: string | undefined, ...body: Node[]) {
  const li = el("li", "step " + cls);
  const head = el("div", "step-head");
  head.append(el("b", "", title), el("span", "muted small", time ? fmtTime(time) : ""));
  li.append(head, ...body);
  return li;
}

function outcomeChip(a: Attempt) {
  if (a.error) return el("span", "chip escalated", "Failed");
  if (a.outcome === Outcome.FIXED) return el("span", "chip repaired", "Repaired");
  if (a.outcome === Outcome.PERSISTED) return el("span", "chip escalated", "Didn't fix it");
  if (a.decision && !a.decision.command) return el("span", "chip", "Asked for a person");
  if (a.ran) return el("span", "chip open", "Checking the result");
  return el("span", "chip", "Decided");
}

function stepView(s: Step, key: string) {
  const li = el("li", s.error ? "step error" : "step");
  const head = el("div", "step-head");
  const name = el("b");
  name.append(el("span", "chip tool", "Tool"), " ", s.tool || "");
  head.append(name, el("span", "muted small", (s.ms !== undefined ? `${s.ms} ms · ` : "") + fmtTime(s.time)));
  li.append(head);
  if (s.prefetched) li.append(el("p", "auto", "Collected before the model's first turn."));
  if (s.thinking) li.append(thought(s.thinking));
  if (s.args && s.args !== "{}") li.append(el("span", "label", "Arguments"), codeBlock(s.args, "args"));
  const out = el("details");
  out.dataset.key = key;
  out.open = !!s.error;
  out.append(el("summary", "", s.error ? "Error" : "Result"), el("pre", "", s.output || "(nothing)"));
  li.append(out);
  return li;
}

function rejectView(r: Rejected) {
  const li = el("li", "step rejected");
  li.append(el("b", "bad", "Blocked by the safety check"));
  li.append(proofView(r.command || "", r.checks));
  li.append(el("p", "small", capitalize(r.reason) + ". The agent was told why."));
  if (r.thinking) li.append(thought(r.thinking));
  return li;
}

// reviewView is the fast model's decision, which a stronger model makes instead.
function reviewView(r: Decision) {
  const li = el("li", "step review");
  li.append(el("b", "", "Sent for a second opinion"), el("p", "small", capitalize(r.summary) + "."),
    thought(capitalize(r.diagnosis), `${r.command ? "Proposed " + r.command : "Would escalate"}: ${r.reason}`, r.thinking),
    decisionChips(r));
  return li;
}

// thought is the model's reasoning; empty parts are left out.
function thought(...parts: (string | undefined)[]) {
  const q = el("blockquote", "thinking");
  q.append(el("span", "label", "Reasoning"), ...parts.filter((t) => t).map((t) => el("p", "", t)));
  return q;
}

// failureView is a failed investigation: the model never decided.
function failureView(a: Attempt) {
  const { text, json } = splitError(a.error);
  const box = entry("error", "Investigation failed", a.decision?.time, el("p", "small", text));
  if (json) {
    const d = el("details");
    d.append(el("summary", "", "Raw error"), codeBlock(json));
    box.append(d);
  }
  return box;
}

function decisionView(a: Attempt) {
  const d = a.decision!;
  // The model's turn: what it concluded and why, then what it chose to do.
  const box = entry("decision", "Agent Decision", d.time);
  const why = thought(d.reason, d.thinking);
  why.querySelector(".label")!.after(el("p", "diagnosis", capitalize(d.summary)));
  const action = el("div", "action");
  // Once the command ran, its checklist is the "Passed the safety check" step.
  action.append(el("span", "label", "Action"),
    d.command ? proofView(d.command, a.ran ? null : d.checks) : el("p", "", "Escalate to a person"));
  box.append(why, action, decisionChips(d));
  return box;
}

function decisionChips(d: Decision) {
  const chips = el("div", "chips");
  for (const t of [
    d.confidence !== undefined && `${Math.round(d.confidence * 100)}% confident`,
    d.risk && `${capitalize(d.risk)} risk`,
    d.model,
    d.steps && `${d.steps} model call${d.steps === 1 ? "" : "s"}`,
    `${(d.tokens || 0).toLocaleString()} tokens`,
    d.latency_ms !== undefined && `${(d.latency_ms / 1000).toFixed(1)}s`,
  ]) if (t) chips.append(el("span", "chip", t));
  return chips;
}

// emailView is the escalation email as sent, loaded when opened.
function emailView(inc: Incident) {
  const d = el("details", "email");
  d.dataset.key = `email-${inc.id}`;
  d.append(el("summary", "", "Escalation email"));
  d.ontoggle = async () => {
    if (!d.open || d.querySelector("iframe, .muted")) return;
    try {
      const m = await getJSON<{ subject: string; html: string }>(`api/incidents/${inc.id}/email`);
      const frame = el("iframe");
      frame.setAttribute("sandbox", ""); // the email's own markup, with no scripts and no access to the page
      frame.title = "Escalation email";
      frame.srcdoc = m.html;
      d.append(el("p", "small", "Subject: " + m.subject), frame);
    } catch {
      d.append(el("p", "muted small", "Email unavailable."));
    }
  };
  return d;
}

function escalationView(inc: Incident, refresh: () => void) {
  const e = inc.escalation!;
  const box = el("div", "escalation");
  box.append(el("h3", "", active(inc) ? "Needs a person" : "Escalated to a person"),
    el("p", "small", active(inc) ? "FieldMedic stopped. Press Try again to let it retry." : "The problem later cleared."));
  const failed = inc.attempts.at(-1)?.error;
  const { text, json } = splitError(e.reason);
  box.append(el("p", "small", failed ? `Why: the investigation failed (see Attempt ${inc.attempts.length}).` : "Why: " + text));
  if (json && !failed) {
    const d = el("details");
    d.append(el("summary", "", "Raw error"), codeBlock(json));
    box.append(d);
  }
  if (e.diagnosis) box.append(el("p", "small", "Diagnosis: " + e.diagnosis));
  if (e.nextSteps.length) {
    box.append(el("span", "label", "Suggested next steps"));
    const ol = el("ol", "small");
    e.nextSteps.forEach((s) => ol.append(el("li", "", s)));
    box.append(ol);
  }
  if (!inc.notified.length) box.append(el("p", "muted small", "No one notified: no email or webhook set."));
  inc.notified.forEach((n) => box.append(el("p", "muted small", `${n.summary} at ${fmtTime(n.time)}.`)));
  inc.operator.forEach((o) => box.append(el("p", "muted small", `${fmtTime(o.time)}: ${o.summary}.`)));
  box.append(emailView(inc));

  if (active(inc)) {
    const actions = el("div", "row actions");
    const msg = el("span", "muted small");
    const button = (text: string, action: string, primary: boolean) => {
      const b = el("button", primary ? "primary" : "", text);
      b.onclick = async () => {
        b.disabled = true;
        try {
          await post(`api/incidents/${inc.id}/${action}`);
          msg.textContent = action === "retry" ? "Retrying." : "Acknowledged.";
          refresh();
        } catch (err) {
          msg.textContent = err instanceof Error ? err.message : String(err);
          msg.className = "bad small";
        } finally {
          b.disabled = false;
        }
      };
      return b;
    };
    if (!inc.operator.some((o) => o.action === "ack")) actions.append(button("Acknowledge", "ack", false));
    actions.append(button("Try again", "retry", true), msg);
    box.append(actions);
  }
  return box;
}
