const $ = (id) => document.getElementById(id);

const POLL_MS = 1000;
const MAX_BACKOFF_MS = 15000;
const FETCH_TIMEOUT_MS = 5000;
const MAX_AGE_MS = 60 * 60 * 1000; // live views cover the last hour; History has the rest
const MAX_EVENTS = 5000;
const FEED_ROWS = 200;
const HISTORY_PAGE = 20;
const CSRF = { "X-FieldMedic": "1" };

const NAMES = { cpu: "CPU", memory: "Memory", disk: "Disk", load: "Load", swap: "Swap", inodes: "Inodes", oom: "OOM kills", containers: "Containers" }; // also the display order
const KIND_LABELS = { tool: "Tool call", notify: "Notified", operator: "Operator" };
const STATUS_LABELS = { [Status.OPEN]: "In progress", [Status.REPAIRED]: "Repaired", [Status.ESCALATED]: "Escalated", [Status.RESOLVED]: "Resolved externally" };

const state = {
  last: 0,
  limits: null,
  health: null,
  readings: {}, // check -> {value, unit, history}
  events: [],
  incidents: newIncidents(),
  failures: 0,
  lastOk: null,
  showAll: false,
  dirty: true,
  earlier: [], // incidents from the store, older than the live ones
  earlierDone: false,
  loaded: new Map(), // incident id -> folded incident from the store, null while loading, "missing"
  loadRev: 0,
  allTime: null,
};

const label = (name) => NAMES[name] || name;
const kindLabel = (k) => KIND_LABELS[k] || k.charAt(0).toUpperCase() + k.slice(1);
const fmtTime = (t) => new Date(t).toLocaleTimeString([], { hour12: false });
const fmtDate = (t) => new Date(t).toLocaleString([], { hour12: false, month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" });
const order = (a, b) => idx(a) - idx(b);
const idx = (n) => { const i = Object.keys(NAMES).indexOf(n); return i < 0 ? 99 : i; };

function el(tag, cls, text) {
  const n = document.createElement(tag);
  if (cls) n.className = cls;
  if (text !== undefined && text !== null) n.textContent = text;
  return n;
}

function link(href, text, cls) {
  const a = el("a", cls, text);
  a.href = href;
  return a;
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

// The metric a check's tile shows: its first threshold's, which is what alerts.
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
      Object.assign(r, { value: v, max: m.max, pct: m.pct, summary: e.summary });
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
async function poll() {
  if (polling) return;
  polling = true;
  let delay = POLL_MS;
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
    setTimeout(poll, delay);
  }
  render();
}

// ---- Rendering. Each part renders on its own so one failure can't blank the page,
// and only when its key changes, so the page doesn't churn (or collapse an opened
// output) every second.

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
  if (page === "activity") parts.push([renderFeed, `${state.showAll}/${state.showAll ? state.last : lastDecision}`]);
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

function renderHeader() {
  const h = state.health;
  const down = state.failures > 0;
  $("health").textContent = down ? "Unreachable" : h?.status === "ok" ? "Healthy" : "Unhealthy";
  $("health").className = !down && h?.status === "ok" ? "good" : "bad";
  $("health").title = (h?.problems || []).join("\n");
  $("model").textContent = h ? h.model || "Off (no GROQ_API_KEY)" : "…";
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
}

function renderBanner() {
  let cls = "ok", title = "Healthy", detail = "All vitals are within their limits.", href = "";
  const inc = state.incidents.list.at(-1);
  const hot = Object.keys(state.readings).filter(isHot).sort(order);
  if (state.failures > 0) {
    cls = "bad";
    title = "Disconnected from the agent";
    const wait = Math.max(0, Math.round((state.nextPoll - Date.now()) / 1000));
    detail = `Retrying in ${wait}s.` + (state.lastOk ? ` Last update ${fmtTime(state.lastOk)}; what you see may be stale.` : "");
  } else if (inc?.status === Status.OPEN) {
    cls = "busy";
    title = `Incident ${inc.id}: FieldMedic is on it`;
    const a = inc.pending.steps.at(-1);
    detail = a ? `Investigating; last step: ${a.tool}` : inc.attempts.at(-1)?.decision?.summary || inc.detail;
    href = "#incident-" + inc.id;
  } else if (inc?.status === Status.ESCALATED && isHot(inc.check)) {
    cls = "bad";
    title = `Incident ${inc.id} needs an operator`;
    detail = inc.escalation?.diagnosis || inc.escalation?.reason || "";
    href = "#incident-" + inc.id;
  } else if (hot.length) {
    cls = "bad";
    title = "Alert: " + hot.map((n) => `${label(n)} ${fmtValue(state.readings[n])}`).join(", ");
    detail = "FieldMedic opens an incident if this persists for a few seconds.";
  } else if (inc?.status === Status.REPAIRED && Date.now() - new Date(inc.end) < 120000) {
    title = `Recovered in ${inc.seconds?.toFixed(1)}s`;
    detail = inc.detail;
    href = "#incident-" + inc.id;
  }
  $("banner").className = "banner " + cls;
  $("banner-title").textContent = title;
  $("banner-detail").replaceChildren(detail, href ? link(href, " See the investigation →", "more") : "");
}

const fmtValue = (r) => (r.pct ? r.value.toFixed(1) + "%" : String(Math.round(r.value)));

function renderVitals() {
  $("vitals").replaceChildren(...Object.keys(state.readings).sort(order).map((name) => {
    const r = state.readings[name];
    const t = el("div", "vital" + (isHot(name) ? " hot" : ""));
    t.title = r.summary || "";
    t.append(el("span", "label", label(name)), el("b", "", fmtValue(r)));
    if (r.pct) {
      const bar = el("div", "bar");
      const fill = el("i");
      fill.style.width = Math.min(r.value, 100) + "%";
      bar.append(fill);
      if (r.max !== undefined && r.max <= 100) {
        const mark = el("u");
        mark.style.left = r.max + "%";
        mark.title = `alert at ${r.max}%`;
        bar.append(mark);
      }
      t.append(bar);
    } else {
      t.append(el("span", "muted small", r.max !== undefined ? `alert at ${r.max}` : ""));
    }
    t.append(sparkline(r));
    return t;
  }));
}

function sparkline(r) {
  const top = r.pct ? 100 : Math.max(1, ...r.history, r.max || 0);
  const svg = document.createElementNS("http://www.w3.org/2000/svg", "svg");
  svg.setAttribute("viewBox", "0 0 60 100");
  svg.setAttribute("preserveAspectRatio", "none");
  const line = document.createElementNS(svg.namespaceURI, "polyline");
  line.setAttribute("points", r.history.map((v, i) => `${i + 60 - r.history.length},${100 - (Math.min(v, top) / top) * 100}`).join(" "));
  svg.append(line);
  return svg;
}

function renderLatest() {
  const inc = state.incidents.list.at(-1);
  $("latest").replaceChildren(inc ? summaryCard(inc) : el("p", "muted", "No incidents in the last hour. All systems operating normally."));
}

function summaryCard(inc) {
  const card = el("article", "incident " + inc.status);
  const head = el("div", "row");
  head.append(el("h3", "", `Incident ${inc.id} · ${label(inc.check)} · ${fmtTime(inc.start)}`), statusChip(inc.status));
  card.append(head, stepBar(inc), el("p", "detail", headline(inc)), link("#incident-" + inc.id, "Open the investigation →", "more"));
  return card;
}

function headline(inc) {
  const d = inc.attempts.at(-1)?.decision;
  if (inc.status === Status.ESCALATED) return inc.escalation?.diagnosis || inc.escalation?.reason || inc.detail;
  return d?.summary && d.summary !== "No decision" ? `${d.summary}${d.command ? " → " + d.command : ""}` : inc.detail;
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
    ["Escalated", s.escalated],
    ["Unsafe commands blocked", s.rejected],
    ["Median time to repair", s.median === null ? "–" : s.median.toFixed(1) + "s"],
    ["Model calls", s.calls],
    ["Tokens used", s.tokens.toLocaleString()],
  ]));
}

// ---- Incidents list: live incidents, then earlier ones from the store on demand.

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
    tr.append(el("td", "", i.id), el("td", "time", fmtDate(i.start)), el("td", "", label(i.check)));
    const st = el("td");
    st.append(statusChip(i.status));
    tr.append(st, el("td", "", i.diagnosis || "–"), el("td", "", i.attempts),
      el("td", "", i.seconds != null ? i.seconds.toFixed(1) + "s" : "–"), el("td", "", (i.tokens || 0).toLocaleString()));
    return tr;
  }));
  if (!rows.length) $("incident-rows").append(emptyRow(8, "No incidents yet."));
  $("more").hidden = state.earlierDone || !historyOn();
}

const emptyRow = (cols, text) => {
  const tr = el("tr");
  const td = el("td", "muted", text);
  td.colSpan = cols;
  tr.append(td);
  return tr;
};

const historyOn = () => state.health && state.allTime !== "off";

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

// ---- One incident: the full investigation.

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
  if (inc === null) return root.replaceChildren(el("p", "muted", "Loading…"));
  if (inc === "missing") return root.replaceChildren(el("p", "muted", `Incident ${id} isn't in the last hour or the history.`));

  const open = new Set([...root.querySelectorAll("details[open]")].map((d) => d.dataset.key));
  const head = el("div", "row");
  head.append(el("h2", "", `Incident ${inc.id} · ${label(inc.check)}`), statusChip(inc.status));
  const when = el("p", "muted", `Started ${fmtDate(inc.start)} · last activity ${fmtTime(inc.end)}` +
    (inc.seconds != null ? ` · repaired in ${inc.seconds.toFixed(1)}s` : ""));
  const alert = el("div", "alert-box");
  alert.append(el("span", "label", "Alert"), el("p", "", inc.alert));
  root.replaceChildren(link("#incidents", "← All incidents", "more"), head, when, stepBar(inc), alert);

  inc.attempts.forEach((a, i) => root.append(attemptCard(a, i + 1, inc)));
  if (inc.pending.steps.length || inc.pending.rejected.length) root.append(attemptCard(inc.pending, inc.attempts.length + 1, inc, true));
  if (inc.escalation) root.append(escalationPanel(inc));
  if (inc.resolved) root.append(el("p", "muted", inc.resolved));
  for (const d of root.querySelectorAll("details")) if (open.has(d.dataset.key)) d.open = true;
}

function attemptCard(a, n, inc, live = false) {
  const card = el("article", "attempt-card");
  const head = el("div", "row");
  head.append(el("h3", "", `Attempt ${n}`), live ? el("span", "chip open", "Investigating…") : outcomeChip(a));
  card.append(head);

  const tl = el("ol", "timeline");
  a.steps.forEach((s, i) => tl.append(stepItem(s, i + 1, `${n}.${i}`)));
  a.rejected.forEach((r) => tl.append(rejectItem(r)));
  if (a.steps.length || a.rejected.length) card.append(el("span", "label", "Troubleshooting steps"), tl);
  else if (!live) card.append(el("p", "muted", "The model decided without calling any tools."));

  if (a.decision) card.append(decisionBox(a));
  if (a.ran) card.append(el("p", "good", "✓ Ran " + (a.decision?.command || "")));
  if (a.runError) card.append(el("p", "bad", "✕ " + a.runError));
  if (a.outcome === Outcome.FIXED) card.append(verdict(true, "It worked: " + a.verify));
  if (a.outcome === Outcome.PERSISTED) {
    card.append(verdict(false, "It didn't fix the problem: the alert was still over its limit at the next reading" +
      (n < inc.attempts.length ? ", so FieldMedic investigated again." : ".")));
  }
  return card;
}

function outcomeChip(a) {
  if (a.error) return el("span", "chip escalated", "Failed");
  if (a.outcome === Outcome.FIXED) return el("span", "chip repaired", "Fixed it");
  if (a.outcome === Outcome.PERSISTED) return el("span", "chip escalated", "Didn't help");
  if (a.decision && !a.decision.command) return el("span", "chip", "Escalated");
  if (a.ran) return el("span", "chip open", "Verifying…");
  return el("span", "chip", "Decided");
}

function stepItem(s, n, key) {
  const li = el("li", s.error ? "step error" : "step");
  const top = el("div", "row");
  const call = el("span");
  call.append(el("b", "", `${n}. ${s.tool}`), " ", el("code", "inline", s.args && s.args !== "{}" ? s.args : "()"));
  top.append(call, el("span", "muted small", (s.ms !== undefined ? `${s.ms} ms · ` : "") + fmtTime(s.time)));
  li.append(top);
  if (s.thinking) li.append(thought(s.thinking));
  const out = el("details");
  out.dataset.key = key;
  out.open = !!s.error;
  out.append(el("summary", "", s.error ? "Error" : "Output"), el("pre", "", s.output || "(empty)"));
  li.append(out);
  return li;
}

function rejectItem(r) {
  const li = el("li", "step rejected");
  const p = el("p", "bad");
  p.append("✕ Proposed ", el("code", "inline", r.command || ""), " – blocked by the safety check: " + r.reason);
  li.append(p);
  if (r.thinking) li.append(thought(r.thinking));
  li.append(el("p", "muted small", "The model was told why and kept investigating."));
  return li;
}

const thought = (text) => {
  const q = el("blockquote", "thinking");
  q.append(el("span", "label", "Model's reasoning"), el("p", "", text));
  return q;
};

function decisionBox(a) {
  const d = a.decision;
  const box = el("div", "decision");
  box.append(el("span", "label", d.command ? "Decision: repair" : a.error ? "No decision" : "Decision: escalate"));
  box.append(el("p", "diagnosis", d.summary));
  if (a.error) box.append(el("p", "bad", a.error));
  if (d.command) box.append(el("code", "", d.command));
  if (d.cause) box.append(el("p", "", "Cause: " + d.cause));
  if (d.reason) box.append(el("p", "", (d.command ? "Why this should fix it: " : "Why not act: ") + d.reason));
  if (d.thinking) box.append(thought(d.thinking));
  const chips = el("div", "chips");
  for (const t of [
    d.confidence !== undefined && `Confidence ${Math.round(d.confidence * 100)}%`,
    d.risk && `${kindLabel(d.risk)} risk`,
    d.model,
    d.steps && `${d.steps} model calls`,
    `${(d.tokens || 0).toLocaleString()} tokens`,
    d.latency_ms !== undefined && `${(d.latency_ms / 1000).toFixed(1)} s`,
  ].filter(Boolean)) chips.append(el("span", "chip", t));
  box.append(chips);
  return box;
}

const verdict = (ok, text) => el("p", "verdict " + (ok ? "good" : "bad"), (ok ? "✓ " : "✕ ") + text);

function escalationPanel(inc) {
  const e = inc.escalation;
  const box = el("article", "escalation");
  box.append(el("h3", "", "Handed to an operator"), el("p", "", e.reason));
  if (e.diagnosis) box.append(el("p", "", "Diagnosis: " + e.diagnosis));
  if (e.nextSteps.length) {
    box.append(el("span", "label", "Suggested next steps (not run)"));
    const ol = el("ol", "next-steps");
    e.nextSteps.forEach((s) => ol.append(el("li", "", s)));
    box.append(ol);
  }
  box.append(el("p", "muted small", inc.notified ? `Operator notified at ${fmtTime(inc.notified.time)}.` : "No notification sent (no webhook configured)."));
  inc.operator.forEach((o) => box.append(el("p", "muted small", `${fmtTime(o.time)}: ${o.summary}`)));

  const actions = el("div", "row actions");
  const msg = el("span", "muted small");
  const button = (text, action, primary) => {
    const b = el("button", primary ? "primary" : "", text);
    b.onclick = async () => {
      b.disabled = true;
      try {
        await post(`api/incidents/${inc.id}/${action}`);
        msg.textContent = action === "retry" ? "FieldMedic will investigate again at the next reading." : "Acknowledged.";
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
  const acked = inc.operator.some((o) => o.action === "ack");
  if (!acked) actions.append(button("Acknowledge", "ack", false));
  if (active(inc) && inc.status === Status.ESCALATED) actions.append(button("Retry", "retry", true));
  actions.append(msg);
  box.append(actions);
  return box;
}

// ---- Activity feed.

function message(e) {
  const td = el("td");
  const cmd = e.data?.command;
  const at = cmd ? e.summary.indexOf(cmd) : -1;
  if (at < 0) td.textContent = e.summary;
  else td.append(e.summary.slice(0, at), el("code", "inline", cmd), e.summary.slice(at + cmd.length));
  if (e.data?.incident !== undefined) td.append(" ", link("#incident-" + e.data.incident, `#${e.data.incident}`, "more small"));
  return td;
}

function renderFeed() {
  const shown = [];
  for (let i = state.events.length - 1; i >= 0 && shown.length < FEED_ROWS; i--) {
    if (state.showAll || state.events[i].kind !== Kind.OBSERVE) shown.push(state.events[i]);
  }
  $("feed").replaceChildren(...shown.map((e) => {
    const tr = el("tr");
    tr.append(el("td", "time", fmtTime(e.time)), el("td", "kind k-" + e.kind, kindLabel(e.kind)), message(e));
    return tr;
  }));
  if (!shown.length) $("feed").append(emptyRow(3, "Nothing yet."));
}

// ---- History: all-time stats from the store.

async function renderHistory() {
  try {
    state.allTime = await getJSON("api/stats");
  } catch {
    state.allTime = "off";
  }
  if (state.allTime === "off") {
    $("all-time").replaceChildren(el("p", "muted", "History is off: the agent runs without a database (FIELDMEDIC_DB)."));
    return;
  }
  const s = state.allTime;
  $("all-time").replaceChildren(...tiles([
    ["Incidents", s.incidents],
    ["Repaired", s.repaired],
    ["Escalated", s.escalated],
    ["Resolved on their own", s.resolved],
    ["Open", s.open],
    ["Unsafe commands blocked", s.rejected],
    ["Median time to repair", s.median_seconds != null ? s.median_seconds.toFixed(1) + "s" : "–"],
    ["Model calls", s.model_calls],
    ["Tokens used", s.tokens.toLocaleString()],
  ]));
}

// ---- Faults.

async function loadFaults() {
  let list;
  try {
    list = await getJSON("api/faults");
  } catch {
    $("faults").replaceChildren(el("span", "muted", "Injector unreachable"));
    return;
  }
  $("faults").replaceChildren(...list.sort((a, b) => order(a.name, b.name)).map((f) => {
    const div = el("div", "fault" + (f.active ? " active" : ""));
    const btn = el("button", f.active ? "" : "primary", f.active ? "Recover" : "Inject");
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
    div.append(el("b", "", label(f.name)), el("span", "", f.description), btn);
    return div;
  }));
}

// ---- Routing: #overview, #incidents, #incident-7, #activity, #history.

function route() {
  const h = location.hash.slice(1) || "overview";
  const m = h.match(/^incident-(\d+)$/);
  if (m) return { page: "incident", id: Number(m[1]) };
  return { page: ["overview", "incidents", "activity", "history"].includes(h) ? h : "overview" };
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
