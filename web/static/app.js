const $ = (id) => document.getElementById(id);

const POLL_MS = 1000;
const HIDDEN_POLL_MS = 10000; // a background tab still updates, just rarely
const MAX_BACKOFF_MS = 15000;
const FETCH_TIMEOUT_MS = 5000;
const MAX_AGE_MS = 60 * 60 * 1000; // live views cover the last hour; History has the rest
const MAX_EVENTS = 5000;
const FEED_ROWS = 200;
const HISTORY_PAGE = 20;
const CSRF = { "X-FieldMedic": "1" };

const NAMES = { cpu: "CPU", memory: "Memory", disk: "Disk", load: "Load", swap: "Swap", inodes: "Inodes", oom: "OOM kills", containers: "Containers" }; // also the display order
const NOTES = { containers: "healthy", oom: "last 10 min" };
// "allow" is no longer recorded but stays in history from earlier versions.
const KIND_LABELS = {
  start: "Agent started", observe: "Reading", alert: "Alert", error: "Error", inject: "Fault started", recover: "Recovered",
  detect: "Incident opened", tool: "Tool call", propose: "Decision", allow: "Approved", reject: "Blocked", execute: "Ran command",
  verify: "Fixed", escalate: "Needs a person", resolve: "Cleared", notify: "Operator paged", operator: "Operator",
};
const STATUS_LABELS = { [Status.OPEN]: "In progress", [Status.REPAIRED]: "Repaired", [Status.ESCALATED]: "Escalated", [Status.RESOLVED]: "Cleared on its own" };

const state = {
  last: 0,
  limits: null,
  health: null,
  readings: {}, // check -> {value, max, pct, data, summary, history}
  events: [],
  incidents: newIncidents(),
  failures: 0,
  lastOk: null,
  nextPoll: 0,
  showAll: false,
  dirty: true,
  earlier: [], // incidents from the store, older than the live ones
  earlierDone: false,
  loaded: new Map(), // incident id -> folded incident from the store, null while loading, or "missing"
  loadRev: 0,
  allTime: null,
};

const label = (name) => NAMES[name] || name;
const kindLabel = (k) => KIND_LABELS[k] || k;
const capitalize = (s) => (s ? s.charAt(0).toUpperCase() + s.slice(1) : "");
const fmtTime = (t) => new Date(t).toLocaleTimeString([], { hour12: false });
const fmtDate = (t) => new Date(t).toLocaleString([], { hour12: false, month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" });
const idx = (n) => { const i = Object.keys(NAMES).indexOf(n); return i < 0 ? 99 : i; };
const order = (a, b) => idx(a) - idx(b);

function el(tag, cls, text) {
  const n = document.createElement(tag);
  if (cls) n.className = cls;
  if (text !== undefined && text !== null) n.textContent = text;
  return n;
}

function link(href, text, cls = "btn") {
  const a = el("a", cls, text);
  a.href = href;
  return a;
}

// codeBlock shows JSON pretty-printed, and anything else as is.
function codeBlock(text, cls = "") {
  let shown = text;
  try {
    const v = JSON.parse(text);
    if (v && typeof v === "object") shown = JSON.stringify(v, null, 2);
  } catch { /* not JSON */ }
  return el("pre", cls, shown);
}

// splitError separates a readable message from a JSON blob an API error may carry:
// 'model API 400 (code): message' stays text; '...: {"error":...}' moves to a code block.
function splitError(msg) {
  const at = msg.indexOf("{");
  return at < 0 ? { text: msg, json: "" } : { text: msg.slice(0, at).replace(/[:\s]+$/, ""), json: msg.slice(at) };
}

// getJSON fails on a timeout or an unexpected status, so a hung agent can't stall
// the page. accept lists extra statuses whose JSON body is still wanted.
async function getJSON(path, opts = {}, accept = []) {
  const ctl = new AbortController();
  const timer = setTimeout(() => ctl.abort(), FETCH_TIMEOUT_MS);
  try {
    const res = await fetch(path, { ...opts, signal: ctl.signal });
    if (!res.ok && !accept.includes(res.status)) throw new Error(`${path}: ${res.status} ${(await res.text()).trim()}`);
    return res.status === 204 ? null : await res.json();
  } finally {
    clearTimeout(timer);
  }
}

const post = (path) => getJSON(path, { method: "POST", headers: CSRF });

// The metric a check shows: its first threshold's, which is what alerts.
function metricOf(check) {
  const t = state.limits?.[check]?.[0];
  return t ? { key: t.Metric, max: t.Max, pct: t.Metric === "used_pct" } : { key: "used_pct", max: undefined, pct: true };
}

const isHot = (name) => {
  const r = state.readings[name];
  return r && r.max !== undefined && r.value >= r.max;
};

function ingest(e) {
  state.events.push(e);
  addEvent(state.incidents, e);
  const check = e.data?.check;
  if (e.kind === Kind.OBSERVE && check) {
    const m = metricOf(check);
    const v = e.data[m.key];
    if (typeof v === "number") {
      const r = (state.readings[check] ??= { history: [] });
      Object.assign(r, { value: v, max: m.max, pct: m.pct, data: e.data, summary: e.summary });
      r.history.push(v);
      if (r.history.length > 60) r.history.shift();
    }
  }
}

function prune() {
  const cutoff = new Date(Date.now() - MAX_AGE_MS);
  let drop = 0;
  while (drop < state.events.length && (new Date(state.events[drop].time) < cutoff || state.events.length - drop > MAX_EVENTS)) drop++;
  if (drop) state.events.splice(0, drop);
  pruneIncidents(state.incidents, cutoff);
}

// reset forgets everything after the agent restarted without its history, so
// event IDs started over.
function reset() {
  Object.assign(state, { last: 0, readings: {}, events: [], incidents: newIncidents(), dirty: true });
}

let polling = false;
let pollTimer;
// poll fetches what's new. Calling it early (after a button press) reschedules
// the next poll rather than starting a second chain.
async function poll() {
  if (polling) return;
  polling = true;
  let delay = document.hidden ? HIDDEN_POLL_MS : POLL_MS;
  try {
    const h = await getJSON("healthz", {}, [503]); // an unhealthy agent still reports why
    if (h.last_event < state.last) reset();
    state.health = h;
    state.limits ??= await getJSON("api/thresholds");
    const batch = await getJSON("api/events?since=" + state.last);
    for (const e of batch) {
      if (e.id > state.last) ingest(e);
    }
    if (batch.length) state.last = batch.at(-1).id;
    prune();
    state.failures = 0;
    state.lastOk = new Date();
  } catch (err) {
    state.failures++;
    delay = Math.min(POLL_MS * 2 ** state.failures, MAX_BACKOFF_MS);
    console.warn("poll failed:", err);
  } finally {
    polling = false;
    state.nextPoll = Date.now() + delay;
    state.dirty = true;
    clearTimeout(pollTimer);
    pollTimer = setTimeout(poll, delay);
  }
  render();
}

// ---- Rendering. Each part renders on its own, so one failure can't blank the
// page, and only when its key changes, so the page doesn't churn (or collapse an
// opened output) every second.

const rendered = {};
function render() {
  if (!state.dirty) return;
  state.dirty = false;
  const { page, id } = route();
  const inc = state.incidents;
  const lastDecision = state.events.findLast((e) => e.kind !== Kind.OBSERVE)?.id;
  const parts = [[renderHeader], [renderBanner], [renderNav, inc.rev]];
  if (page === "overview") parts.push([renderVitals, state.last], [renderLatest, inc.rev], [renderScore, inc.rev]);
  if (page === "incidents") parts.push([renderIncidentList, `${inc.rev}/${state.earlier.length}/${state.earlierDone}`]);
  if (page === "incident") parts.push([renderIncidentPage, `${id}/${inc.byId.get(id)?.rev}/${state.loadRev}`]);
  if (page === "log") parts.push([renderFeed, `${state.showAll}/${state.showAll ? state.last : lastDecision}`]);
  for (const [f, key] of parts) {
    if (key !== undefined && rendered[f.name] === `${page}:${key}`) continue;
    rendered[f.name] = `${page}:${key}`;
    try {
      Promise.resolve(f()).catch((err) => console.error(f.name, err));
    } catch (err) {
      console.error(f.name, err);
    }
  }
}

// keepOpen re-renders root without collapsing outputs the reader opened.
function keepOpen(root, build) {
  const open = new Set([...root.querySelectorAll("details[open]")].map((d) => d.dataset.key));
  build();
  for (const d of root.querySelectorAll("details")) if (open.has(d.dataset.key)) d.open = true;
}

function renderHeader() {
  const h = state.health;
  const down = state.failures > 0;
  $("health").textContent = down ? "Unreachable" : h?.status === "ok" ? "Healthy" : h ? "Unhealthy" : "…";
  $("health").className = !down && h?.status === "ok" ? "good" : "bad";
  $("health").title = (h?.problems || []).join("\n");
  $("model").textContent = h ? h.model || "Off: no GROQ_API_KEY" : "…";
  $("version").textContent = h?.version || "…";
}

function renderNav() {
  const page = route().page;
  for (const a of $("nav").querySelectorAll("a")) {
    const target = a.getAttribute("href").slice(1);
    a.classList.toggle("on", target === page || (page === "incident" && target === "incidents"));
  }
  const open = state.incidents.list.filter(active).length;
  $("open-count").hidden = open === 0;
  $("open-count").textContent = open;
  $("open-count").title = `${open} open incident${open === 1 ? "" : "s"}`;
}

function renderBanner() {
  let cls = "ok", title = "All systems healthy", detail = "Every check is within its limit.", href = "";
  const inc = state.incidents.list.at(-1);
  const hot = Object.keys(state.readings).filter(isHot).sort(order);
  if (state.failures > 0) {
    cls = "bad";
    title = "Can't reach the agent";
    const wait = Math.max(0, Math.round((state.nextPoll - Date.now()) / 1000));
    detail = `Retrying in ${wait}s.` + (state.lastOk ? ` Last update at ${fmtTime(state.lastOk)}, so this page may be out of date.` : "");
  } else if (inc?.status === Status.OPEN) {
    cls = "busy";
    title = `Incident ${inc.id}: investigating ${label(inc.check)}`;
    const step = inc.pending.steps.at(-1);
    detail = step ? `Last step: ${step.tool}.` : inc.alert;
    href = "#incident-" + inc.id;
  } else if (inc && active(inc)) {
    cls = "bad";
    title = `Incident ${inc.id} needs a person`;
    detail = inc.escalation?.diagnosis || "FieldMedic couldn't fix it on its own.";
    href = "#incident-" + inc.id;
  } else if (hot.length) {
    cls = "bad";
    title = hot.map((n) => `${label(n)} at ${fmtValue(state.readings[n])}`).join(", ") + ", over the limit";
    detail = "FieldMedic opens an incident if this lasts a few more seconds.";
  } else if (inc?.status === Status.REPAIRED && Date.now() - new Date(inc.end) < 120000) {
    title = `Incident ${inc.id} fixed in ${inc.seconds?.toFixed(1)}s`;
    detail = capitalize(inc.attempts.at(-1)?.decision?.summary || "");
    href = "#incident-" + inc.id;
  }
  $("banner").className = "banner " + cls;
  $("banner-title").textContent = title;
  $("banner-detail").replaceChildren(detail);
  if (href) $("banner-detail").append(" ", link(href, "View incident"));
}

// fmtValue shows a reading in its metric's terms: a percentage, healthy of total,
// or a count.
function fmtValue(r) {
  if (r.pct) return r.value.toFixed(1) + "%";
  if (r.data?.total !== undefined) return `${r.data.total - r.value}/${r.data.total}`;
  return String(Math.round(r.value));
}

function renderVitals() {
  const names = Object.keys(state.readings).sort(order);
  if (!names.length) return $("vitals").replaceChildren(el("p", "muted small", "Waiting for the first readings…"));
  $("vitals").replaceChildren(...names.map((name) => {
    const r = state.readings[name];
    const row = el("div", "vital" + (isHot(name) ? " hot" : ""));
    row.title = r.summary || "";
    let middle;
    if (r.pct) {
      middle = el("div", "bar");
      const fill = el("i");
      fill.style.width = Math.min(r.value, 100) + "%";
      middle.append(fill);
      if (r.max !== undefined && r.max <= 100) {
        const mark = el("u");
        mark.style.left = r.max + "%";
        mark.title = `Alerts at ${r.max}%`;
        middle.append(mark);
      }
    } else {
      middle = el("span", "note", NOTES[name] || "");
    }
    row.append(el("span", "name", label(name)), middle, el("span", "value", fmtValue(r)));
    return row;
  }));
}

function renderLatest() {
  const inc = state.incidents.list.at(-1);
  const root = $("latest");
  if (!inc) {
    const card = el("div", "card");
    card.append(el("h2", "", "Latest Incident"),
      el("div", "empty", "No incidents in the last hour. Start a failure under Simulate a Failure to watch the agent work."));
    return root.replaceChildren(card);
  }
  keepOpen(root, () => root.replaceChildren(incidentView(inc, true)));
}

const statusChip = (s) => el("span", "chip " + s, STATUS_LABELS[s] || s);

function stepBar(inc) {
  const { step, failed } = progress(inc);
  const ol = el("ol", "steps");
  STEPS.forEach((name, i) => {
    let s = i < step ? "done" : i === step ? (failed ? "fail" : inc.status === Status.OPEN ? "now" : "done") : "";
    if ((inc.status === Status.ESCALATED || inc.status === Status.RESOLVED) && i > step) s = "skip";
    ol.append(el("li", s, name));
  });
  return ol;
}

function tiles(list) {
  return list.map(([name, v]) => {
    const t = el("div", "stat");
    t.append(el("b", "", String(v)), el("span", "label", name));
    return t;
  });
}

function renderScore() {
  const s = stats(state.incidents);
  $("score").replaceChildren(...tiles([
    ["Incidents", s.incidents],
    ["Repaired", s.repaired],
    ["Needed a person", s.escalated],
    ["Unsafe commands blocked", s.rejected],
    ["Median repair time", s.median === null ? "–" : s.median.toFixed(1) + "s"],
    ["Tokens", s.tokens.toLocaleString()],
  ]));
}

// ---- Incidents: live ones, then earlier ones from the store on request.

function headline(inc) {
  if (inc.escalation?.diagnosis) return inc.escalation.diagnosis;
  const a = inc.attempts.at(-1);
  if (a?.error) return "The investigation failed";
  return capitalize(a?.decision?.summary) || inc.alert;
}

function renderIncidentList() {
  const live = [...state.incidents.list].reverse().map((i) => ({
    id: i.id, start: i.start, check: i.check, status: i.status, diagnosis: headline(i),
    attempts: i.attempts.length, seconds: i.seconds, tokens: stats({ list: [i] }).tokens,
  }));
  const liveIds = new Set(live.map((i) => i.id));
  const rows = live.concat(state.earlier.filter((i) => !liveIds.has(i.id)));
  $("incident-rows").replaceChildren(...rows.map((i) => {
    const tr = el("tr", "click");
    tr.onclick = () => (location.hash = "#incident-" + i.id);
    const status = el("td");
    status.append(statusChip(i.status));
    const diagnosis = el("td", "clip", capitalize(i.diagnosis) || "–");
    diagnosis.title = i.diagnosis || "";
    tr.append(el("td", "", i.id), el("td", "time", fmtDate(i.start)), el("td", "", label(i.check)), status, diagnosis,
      el("td", "num", i.attempts), el("td", "num", i.seconds != null ? i.seconds.toFixed(1) + "s" : "–"),
      el("td", "num", (i.tokens || 0).toLocaleString()));
    return tr;
  }));
  if (!rows.length) $("incident-rows").append(emptyRow(8, "No incidents yet."));
  $("more").hidden = state.earlierDone || state.allTime === "off";
}

function emptyRow(cols, text) {
  const tr = el("tr");
  const td = el("td", "muted text", text);
  td.colSpan = cols;
  tr.append(td);
  return tr;
}

async function loadEarlier() {
  try {
    const page = await getJSON(`api/incidents?limit=${HISTORY_PAGE}&offset=${state.earlier.length}`);
    state.earlier.push(...page);
    state.earlierDone = page.length < HISTORY_PAGE;
  } catch (err) {
    state.earlierDone = true;
    state.allTime = "off";
    console.warn("history unavailable:", err);
  }
  state.dirty = true;
  render();
}

// ---- One incident: how the agent handled it, step by step.

async function incidentFor(id) {
  const live = state.incidents.byId.get(id);
  if (live) return live;
  if (!state.loaded.has(id)) {
    state.loaded.set(id, null);
    try {
      state.loaded.set(id, foldIncident(await getJSON("api/incidents/" + id)) || "missing");
    } catch (err) {
      state.loaded.set(id, "missing");
      console.warn(err);
    }
    state.loadRev++;
    state.dirty = true;
    render();
  }
  return state.loaded.get(id);
}

async function renderIncidentPage() {
  const { id } = route();
  const root = $("incident");
  const inc = await incidentFor(id);
  const back = link("#incidents", "← All incidents", "btn back");
  if (inc === null) return root.replaceChildren(back, el("p", "muted", "Loading…"));
  if (inc === "missing") return root.replaceChildren(back, el("div", "empty", `Incident ${id} isn't in the last hour or in the history.`));
  keepOpen(root, () => root.replaceChildren(back, incidentView(inc, false)));
}

// incidentView tells an incident as a short story: the problem, what the agent
// concluded, what it did and how that ended. How it got there is one click away.
// On the overview it is a card whose title opens the incident page.
function incidentView(inc, onOverview) {
  const view = el("div", onOverview ? "card" : "");
  const head = el("div", "incident-head");
  const title = `Incident ${inc.id} · ${label(inc.check)}`;
  head.append(onOverview ? link("#incident-" + inc.id, title, "title") : el("h2", "", title), statusChip(inc.status));
  view.append(head, el("p", "muted small", subtitle(inc)));
  if (inc.status === Status.OPEN) view.append(stepBar(inc));

  const facts = el("dl", "facts");
  const fact = (name, ...value) => {
    const dd = el("dd");
    dd.append(...value);
    facts.append(el("dt", "", name), dd);
  };
  fact("Problem", inc.alert);
  const diagnosis = inc.escalation?.diagnosis || lastDecision(inc)?.summary;
  if (diagnosis) fact("Diagnosis", capitalize(diagnosis));
  const many = inc.attempts.length > 1;
  inc.attempts.forEach((a, i) => {
    if (a.error) fact(many ? `Attempt ${i + 1}` : "Investigation", el("span", "bad", "Failed: "), splitError(a.error.replace(/^Investigation failed: /, "")).text);
    else if (a.decision?.command) fact(many ? `Attempt ${i + 1}` : "Fix", el("code", "inline", a.decision.command), attemptResult(a));
  });
  // A past escalation is one more fact; a current one needs someone, so it stands out.
  if (inc.escalation && !active(inc) && !inc.attempts.at(-1)?.error) fact("Escalated", splitError(inc.escalation.reason.replace(/^The model requested operator review: /, "")).text);
  const result = resultLine(inc);
  if (result) fact("Result", result);
  view.append(facts);

  if (inc.escalation && active(inc)) view.append(escalationView(inc));
  if (inc.attempts.length || inc.pending.steps.length) view.append(howView(inc));
  return view;
}

// lastDecision is what the model last decided; a failed investigation decided nothing.
const lastDecision = (inc) => inc.attempts.findLast((a) => a.decision && !a.error)?.decision;

function subtitle(inc) {
  const opened = fmtDate(inc.start);
  if (inc.status === Status.REPAIRED && inc.seconds != null) return `${opened} · fixed in ${inc.seconds.toFixed(1)}s`;
  if (inc.status === Status.OPEN) return `${opened} · in progress`;
  return `${opened} · last update ${fmtTime(inc.end)}`;
}

// attemptResult says how one command went, when that isn't the incident's result.
function attemptResult(a) {
  if (a.runError) return el("span", "bad", " ✕ " + a.runError);
  if (a.outcome === Outcome.PERSISTED) return el("span", "bad", " ✕ didn't help");
  if (a.ran && !a.outcome) return el("span", "muted", " · checking the result…");
  return "";
}

function resultLine(inc) {
  const fixed = inc.attempts.find((a) => a.outcome === Outcome.FIXED);
  if (fixed) return el("span", "good", "✓ " + capitalize(fixed.verify.replace(/^Fixed in [\d.]+s: now /, "")));
  if (inc.status === Status.RESOLVED || inc.resolved) return capitalize(inc.resolved.replace(/^Back under the limit without a fix: now /, "cleared on its own: "));
  if (inc.status === Status.OPEN && !inc.attempts.some((a) => a.ran)) return el("span", "muted", "Investigating…");
  return null;
}

// howView is the timeline behind the story, folded away by default: each tool
// call, the decision, the command and the check that verified it.
function howView(inc) {
  const how = el("details", "how");
  how.dataset.key = `how-${inc.id}`;
  const decision = lastDecision(inc);
  const steps = inc.attempts.reduce((n, a) => n + a.steps.length, inc.pending.steps.length);
  how.append(el("summary", "", [
    "Timeline",
    `${steps} step${steps === 1 ? "" : "s"}`,
    decision?.confidence !== undefined && `${Math.round(decision.confidence * 100)}% confident`,
    decision?.risk && `${decision.risk} risk`,
    `${stats({ list: [inc] }).tokens.toLocaleString()} tokens`,
  ].filter(Boolean).join(" · ")));
  const attempts = inc.pending.steps.length || inc.pending.rejected.length ? [...inc.attempts, inc.pending] : inc.attempts;
  attempts.forEach((a, i) => {
    if (attempts.length > 1) how.append(el("h3", "", `Attempt ${i + 1}`));
    const trail = el("ol", "trail");
    const probes = [
      ...a.steps.map((s, j) => ({ time: s.time, li: stepView(s, `${inc.id}.${i}.${j}`) })),
      ...a.rejected.map((r) => ({ time: r.time, li: rejectView(r) })),
    ].sort((x, y) => x.time.localeCompare(y.time));
    trail.append(...probes.map((p) => p.li));
    if (a.error) trail.append(failedItem(a));
    else if (a.decision) trail.append(decisionItem(a.decision, a.ran));
    if (a.ran) trail.append(item("tl-ok", "Ran", a.ranAt, el("code", "inline", a.decision.command)));
    if (a.runError) trail.append(item("tl-fail", "Command failed", "", a.runError));
    if (a.outcome === Outcome.FIXED) trail.append(item("tl-ok", "Verified", a.verifiedAt, capitalize(a.verify)));
    if (a.outcome === Outcome.PERSISTED) trail.append(item("tl-fail", "Didn't help", "", "The check was still over its limit afterwards."));
    how.append(trail);
  });
  return how;
}

// argsText turns {"dir":"/","limit":10} into dir=/ limit=10.
function argsText(args) {
  try {
    return Object.entries(JSON.parse(args)).map(([k, v]) => `${k}=${typeof v === "string" ? v : JSON.stringify(v)}`).join(" ");
  } catch {
    return args;
  }
}

// item is one timeline entry: what happened, details, and when.
function item(cls, title, time, ...body) {
  const li = el("li", cls);
  const line = el("div", "step-line");
  line.append(el("b", "", title), ...body, el("span", "muted small when", time ? fmtTime(time) : ""));
  li.append(line);
  return li;
}

function stepView(s, key) {
  const li = item(s.error ? "tl-fail" : "", s.tool, s.time, el("span", "muted", s.args && s.args !== "{}" ? argsText(s.args) : ""));
  if (s.prefetched) li.querySelector(".when").prepend("automatic · ");
  if (s.thinking) li.append(el("p", "thought", s.thinking));
  const out = el("details");
  out.dataset.key = key;
  out.open = !!s.error;
  out.append(el("summary", "", s.error ? "Error" : "Result"), el("pre", "", s.output || "(nothing)"));
  li.append(out);
  return li;
}

function rejectView(r) {
  const li = item("tl-fail", "Blocked by the safety check", r.time, el("code", "inline", r.command || ""));
  li.append(el("p", "small", capitalize(r.reason) + ". The agent was told why and kept going."));
  if (r.thinking) li.append(el("p", "thought", r.thinking));
  return li;
}

// decisionItem shows the command too when it never ran; otherwise "Ran" does.
function decisionItem(d, ran) {
  const li = item("tl-decision", d.command ? "Decided to fix" : "Decided to ask a person", d.time, capitalize(d.summary));
  if (d.command && !ran) li.append(el("code", "inline", d.command));
  if (d.reason) li.append(el("p", "small", "Why: " + d.reason));
  if (d.thinking) li.append(el("p", "thought", d.thinking));
  li.append(el("p", "muted small", [
    d.confidence !== undefined && `${Math.round(d.confidence * 100)}% confident`,
    d.risk && `${d.risk} risk`,
    d.steps && `${d.steps} model call${d.steps === 1 ? "" : "s"}`,
    d.latency_ms !== undefined && `${(d.latency_ms / 1000).toFixed(1)}s`,
  ].filter(Boolean).join(" · ")));
  return li;
}

function failedItem(a) {
  const { text, json } = splitError(a.error.replace(/^Investigation failed: /, ""));
  const li = item("tl-fail", "Investigation failed", a.decision?.time, text);
  if (json) {
    const raw = el("details");
    raw.append(el("summary", "", "Raw error"), codeBlock(json));
    li.append(raw);
  }
  return li;
}

// escalationView asks for a person while an escalated incident is still open.
function escalationView(inc) {
  const e = inc.escalation;
  const box = el("div", "escalation");
  box.append(el("h3", "", "Needs a person"));
  if (!inc.attempts.at(-1)?.error) box.append(el("p", "small", splitError(e.reason.replace(/^The model requested operator review: /, "")).text));
  if (e.nextSteps.length) {
    const ol = el("ol", "small");
    e.nextSteps.forEach((s) => ol.append(el("li", "", s)));
    box.append(el("span", "label", "Suggested next steps"), ol);
  }
  const notes = [inc.notified ? `Operator paged at ${fmtTime(inc.notified.time)}.` : "No one was paged.",
    ...inc.operator.map((o) => `${fmtTime(o.time)}: ${o.summary}.`)];
  box.append(el("p", "muted small", notes.join(" ")));

  const actions = el("div", "row actions");
  const msg = el("span", "muted small");
  const button = (text, action, primary) => {
    const b = el("button", primary ? "primary" : "", text);
    b.onclick = async () => {
      b.disabled = true;
      try {
        await post(`api/incidents/${inc.id}/${action}`);
        msg.textContent = action === "retry" ? "The agent will investigate again at the next reading." : "Acknowledged.";
        poll();
      } catch (err) {
        msg.textContent = String(err.message || err);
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
  return box;
}

// ---- Event log.

function details(e) {
  const td = el("td", "text");
  const cmd = e.data?.command;
  const at = cmd ? e.summary.indexOf(cmd) : -1;
  if (at < 0) td.textContent = e.summary;
  else td.append(e.summary.slice(0, at), el("code", "inline", cmd), e.summary.slice(at + cmd.length));
  if (e.data?.incident !== undefined) td.append(" ", link("#incident-" + e.data.incident, `Incident ${e.data.incident}`, "more small"));
  return td;
}

function renderFeed() {
  const shown = [];
  for (let i = state.events.length - 1; i >= 0 && shown.length < FEED_ROWS; i--) {
    if (state.showAll || state.events[i].kind !== Kind.OBSERVE) shown.push(state.events[i]);
  }
  $("feed").replaceChildren(...shown.map((e) => {
    const tr = el("tr");
    tr.append(el("td", "time", fmtTime(e.time)), el("td", "kind k-" + e.kind, kindLabel(e.kind)), details(e));
    return tr;
  }));
  if (!shown.length) $("feed").append(emptyRow(3, "Nothing in the last hour."));
}

// ---- History: all-time numbers from the store.

async function renderHistory() {
  try {
    state.allTime = await getJSON("api/stats");
  } catch {
    state.allTime = "off";
  }
  if (state.allTime === "off") {
    $("all-time").replaceChildren(el("p", "muted", "History is off because the agent runs without a database (FIELDMEDIC_DB)."));
    return;
  }
  const s = state.allTime;
  $("all-time").replaceChildren(...tiles([
    ["Incidents", s.incidents],
    ["Repaired", s.repaired],
    ["Needed a person", s.escalated],
    ["Cleared on their own", s.resolved],
    ["Open", s.open],
    ["Unsafe commands blocked", s.rejected],
    ["Median repair time", s.median_seconds != null ? s.median_seconds.toFixed(1) + "s" : "–"],
    ["Decisions made", s.decisions],
    ["Tokens", s.tokens.toLocaleString()],
  ]));
}

// ---- Simulate a failure.

async function loadFaults() {
  let list;
  try {
    list = await getJSON("api/faults");
  } catch {
    $("faults").replaceChildren(el("span", "muted small", "Fault injector unreachable"));
    return;
  }
  $("faults").replaceChildren(...list.sort((a, b) => order(a.name, b.name)).map((f) => {
    const div = el("div", "fault" + (f.active ? " active" : ""));
    const btn = el("button", f.active ? "" : "primary", f.active ? "Stop" : "Start");
    btn.onclick = async () => {
      btn.disabled = true;
      try {
        await post(`api/faults/${f.name}/${f.active ? "stop" : "start"}`);
      } catch (err) {
        console.error(err);
      }
      await loadFaults();
      poll();
    };
    div.append(el("b", "", label(f.name) + (f.active ? " (running)" : "")), el("span", "", f.description), btn);
    return div;
  }));
}

// ---- Routing: #overview, #incidents, #incident-7, #log, #history.

function route() {
  const h = location.hash.slice(1) || "overview";
  const m = h.match(/^incident-(\d+)$/);
  if (m) return { page: "incident", id: Number(m[1]) };
  if (h === "activity") return { page: "log" }; // old links
  return { page: ["overview", "incidents", "log", "history"].includes(h) ? h : "overview" };
}

function show() {
  const { page } = route();
  for (const div of document.querySelectorAll("[data-page]")) div.hidden = div.dataset.page !== page;
  if (page === "incidents" && !state.earlier.length && !state.earlierDone) loadEarlier();
  if (page === "history") renderHistory();
  if (page === "overview") loadFaults();
  state.dirty = true;
  render();
  window.scrollTo(0, 0);
}

for (const [id, all] of [["show-key", false], ["show-all", true]]) {
  $(id).onclick = () => {
    state.showAll = all;
    $("show-key").classList.toggle("on", !all);
    $("show-all").classList.toggle("on", all);
    state.dirty = true;
    render();
  };
}
$("more").onclick = loadEarlier;
document.addEventListener("visibilitychange", () => {
  if (!document.hidden) poll(); // catch up at once when the tab comes back
});
window.addEventListener("hashchange", show);
setInterval(() => {
  if (route().page === "overview") loadFaults();
}, 3000);
setInterval(() => { // keeps the reconnect countdown moving
  if (state.failures > 0) {
    state.dirty = true;
    render();
  }
}, 1000);
show();
poll();
