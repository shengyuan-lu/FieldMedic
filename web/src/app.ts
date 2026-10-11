import {
  Kind, Status, newIncidents, addEvent, active, pruneIncidents, stats, foldIncident,
  type AgentEvent, type EventData, type Incident,
} from "./incidents.ts";
import { $, el, link, capitalize, fmtSeconds, fmtTime, fmtDate } from "./dom.ts";
import { NOTES, GROUPS, FAULT_NAMES, label, kindLabel, order } from "./labels.ts";
import { getJSON, post, renderSession } from "./api.ts";
import { statusChip, incidentView } from "./incident-view.ts";

// What the agent's API returns (web/web.go, events/incidents.go).
interface Health {
  status: string; version: string; started: string; last_tick: string; model?: string; fast?: string;
  problems?: string[]; last_event: number;
}
interface Threshold { Metric: string; Max: number; For: number }
interface Fault { name: string; description: string; active: boolean }
interface StoredIncident {
  id: number; check: string; start: string; end: string; status: string; diagnosis: string;
  seconds?: number; attempts: number; tokens: number;
}
interface AllTime {
  incidents: number; repaired: number; escalated: number; resolved: number; closed: number; open: number;
  rejected: number; decisions: number; reviews: number; tokens: number; cost?: number; median_seconds?: number;
}
interface Reading { value: number; max?: number; pct: boolean; data: EventData; summary: string; history: number[] }
type Loaded = Incident | null | "missing"; // null while loading

const POLL_MS = 1000;
const HIDDEN_POLL_MS = 10000; // a background tab still updates, just rarely
const MAX_BACKOFF_MS = 15000;
const MAX_AGE_MS = 60 * 60 * 1000; // live views cover the last hour; History has the rest
const MAX_EVENTS = 5000;
const FEED_ROWS = 200;
const HISTORY_PAGE = 20;
// sections lays out items (names, with their elements) in GROUPS order; any not listed go under Other.
function sections(items: [string, HTMLElement][]) {
  const listed = GROUPS.flatMap(([, names]) => names);
  const groups: [string, string[]][] = [...GROUPS, ["Other", items.map(([n]) => n).filter((n) => !listed.includes(n))]];
  return groups.map(([title, names]) => {
    const els = names.flatMap((n) => items.filter(([m]) => m === n).map(([, e]) => e));
    if (!els.length) return null;
    const g = el("div", "group");
    g.append(el("span", "label", title), ...els);
    return g;
  }).filter((g) => g !== null);
}
const state = {
  last: 0,
  limits: null as Record<string, Threshold[]> | null,
  health: null as Health | null,
  readings: {} as Record<string, Reading>, // by check
  events: [] as AgentEvent[],
  incidents: newIncidents(),
  failures: 0,
  lastOk: null as Date | null,
  nextPoll: 0,
  showAll: false,
  dirty: true,
  earlier: [] as StoredIncident[], // incidents from the store, older than the live ones
  earlierDone: false,
  loaded: new Map<number, Loaded>(), // incidents folded from the store
  loadRev: 0,
  allTime: null as AllTime | "off" | null,
};

// The metric a check shows: its first threshold's, which is what alerts.
function metricOf(check: string) {
  const t = state.limits?.[check]?.[0];
  return t ? { key: t.Metric, max: t.Max, pct: t.Metric === "used_pct" } : { key: "used_pct", max: undefined, pct: true };
}

const isHot = (name: string) => {
  const r = state.readings[name];
  return r !== undefined && r.max !== undefined && r.value >= r.max;
};

function ingest(e: AgentEvent) {
  state.events.push(e);
  addEvent(state.incidents, e);
  const check = e.data?.check;
  if (e.kind === Kind.OBSERVE && check) {
    const m = metricOf(check);
    const v = e.data?.[m.key];
    if (typeof v === "number") {
      const r = (state.readings[check] ??= { value: v, pct: m.pct, data: {}, summary: "", history: [] });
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
let pollTimer: ReturnType<typeof setTimeout> | undefined;
// poll fetches what's new. Calling it early (after a button press) reschedules
// the next poll rather than starting a second chain.
async function poll() {
  if (polling) return;
  polling = true;
  let delay = document.hidden ? HIDDEN_POLL_MS : POLL_MS;
  try {
    const [h, batch] = await Promise.all([
      getJSON<Health>("healthz", {}, [503]), // an unhealthy agent still reports why
      getJSON<AgentEvent[]>("api/events?since=" + state.last),
    ]);
    if (h.last_event < state.last || (state.health && h.started !== state.health.started)) {
      reset(); // the batch was asked for with the old run's IDs; the next poll starts over
      state.health = h;
      return;
    }
    state.health = h;
    state.limits ??= await getJSON<Record<string, Threshold[]>>("api/thresholds");
    for (const e of batch) {
      if (e.id > state.last) ingest(e);
    }
    if (batch.length) state.last = batch[batch.length - 1].id;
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

const rendered: Record<string, string> = {};
function render() {
  if (!state.dirty) return;
  state.dirty = false;
  const { page, id } = route();
  const inc = state.incidents;
  const lastDecision = state.events.findLast((e) => e.kind !== Kind.OBSERVE)?.id;
  const parts: [() => unknown, (string | number)?][] = [[renderHeader], [renderBanner], [renderNav, inc.rev]];
  if (page === "overview") parts.push([renderVitals, state.last], [renderLatest, inc.rev], [renderScore, inc.rev]);
  if (page === "incidents") parts.push([renderIncidentList, `${inc.rev}/${state.earlier.length}/${state.earlierDone}`]);
  if (page === "incident") parts.push([renderIncidentPage, `${id}/${inc.byId.get(id ?? 0)?.rev}/${state.loadRev}`]);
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
function keepOpen(root: HTMLElement, build: () => void) {
  const open = new Set([...root.querySelectorAll<HTMLDetailsElement>("details[open]")].map((d) => d.dataset.key));
  build();
  for (const d of root.querySelectorAll("details")) if (open.has(d.dataset.key)) d.open = true;
}

function renderHeader() {
  const h = state.health;
  const down = state.failures > 0;
  $("health").textContent = down ? "Unreachable" : h?.status === "ok" ? "Healthy" : h ? "Unhealthy" : "…";
  $("health").className = !down && h?.status === "ok" ? "good" : "bad";
  $("health").title = (h?.problems || []).join("\n");
  if (h) renderModels(h.model, h.fast);
  $("version").textContent = h?.version || "…";
}

// Rebuilds only when the list changes, so an open dropdown stays open.
function renderModels(joined?: string, fast?: string) {
  const box = $("model");
  const key = `${joined}|${fast || ""}`;
  if (box.dataset.models === key) return;
  box.dataset.models = key;
  const models = joined ? joined.split(", ") : [];
  if (models.length < 2 && !fast) {
    box.replaceChildren(el("span", "label", "Model"), " ", el("b", "", models[0] || "Off: no GROQ_API_KEY"));
    return;
  }
  const d = el("details", "models dropdown");
  const summary = el("summary");
  summary.append(el("span", "label", "Models"), el("b", "", String(models.length)), el("span", "chevron"));
  const menu = el("div", "menu");
  if (fast) menu.append(el("span", "label", "Investigates first"), modelRow(fast, "primary", "1"));
  menu.append(el("span", "label", fast ? "Second opinion, in fallback order" : "Fallback order"));
  models.forEach((m, i) => menu.append(modelRow(m, i === 0 && !fast ? "primary" : "", String(i + 1))));
  d.append(summary, menu);
  box.replaceChildren(d);
}

function modelRow(m: string, cls: string, rank: string) {
  const [provider, name] = m.includes("/") ? m.split("/", 2) : ["", m];
  const row = el("div", ("model " + cls).trim());
  row.append(el("span", "rank", rank), el("b", "", name), el("span", "muted", provider));
  return row;
}

document.addEventListener("click", (e) => {
  for (const d of document.querySelectorAll<HTMLDetailsElement>("details.dropdown[open]")) {
    if (!d.contains(e.target as Node)) d.open = false;
  }
});

function renderNav() {
  const page = route().page;
  for (const a of $("nav").querySelectorAll("a")) {
    const target = (a.getAttribute("href") || "").slice(1);
    a.classList.toggle("on", target === page || (page === "incident" && target === "incidents"));
  }
  const open = state.incidents.list.filter(active).length;
  $("open-count").hidden = open === 0;
  $("open-count").textContent = String(open);
  $("open-count").title = `${open} open incident${open === 1 ? "" : "s"}`;
}

function renderBanner() {
  let cls = "ok", title = "All systems healthy", detail = "Every check is within its limit.", href = "";
  const inc = state.incidents.list.findLast(active) || state.incidents.list.at(-1);
  const hot = Object.keys(state.readings).filter(isHot).sort(order);
  if (state.failures > 0) {
    cls = "bad";
    title = "Can't reach the agent";
    const wait = Math.max(0, Math.round((state.nextPoll - Date.now()) / 1000));
    detail = `Retrying in ${wait}s.` + (state.lastOk ? ` Last update ${fmtTime(state.lastOk)}.` : "");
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
    detail = "An incident opens if this lasts.";
  } else if (inc?.status === Status.REPAIRED && Date.now() - new Date(inc.end).getTime() < 120000) {
    title = `Incident ${inc.id} repaired in ${fmtSeconds(inc.seconds)}`;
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
function fmtValue(r: Reading) {
  if (r.pct) return r.value.toFixed(1) + "%";
  if (typeof r.data.total === "number") return `${r.data.total - r.value}/${r.data.total}`;
  return String(Math.round(r.value));
}

function renderVitals() {
  const names = Object.keys(state.readings);
  if (!names.length) {
    $("vitals").replaceChildren(el("p", "muted small", "Waiting for readings…"));
    return;
  }
  $("vitals").replaceChildren(...sections(names.map((n) => [n, vitalRow(n)])));
}

function vitalRow(name: string) {
  const r = state.readings[name];
  const row = el("div", "vital" + (isHot(name) ? " hot" : ""));
  row.title = r.summary || "";
  let middle: HTMLElement;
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
}

function renderLatest() {
  const inc = state.incidents.list.at(-1);
  const root = $("latest");
  if (!inc) {
    const card = el("div", "card");
    card.append(el("h2", "", "Latest Incident"),
      el("div", "empty", "No incidents in the last hour."));
    root.replaceChildren(card);
    return;
  }
  keepOpen(root, () => root.replaceChildren(incidentView(inc, true, poll)));
}

function tiles(list: [string, string | number][]) {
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
    ["Commands blocked", s.rejected],
    ["Median repair time", fmtSeconds(s.median)],
    ["Tokens", s.tokens.toLocaleString()],
  ]));
}

// ---- Incidents: live ones, then earlier ones from the store on request.

function headline(inc: Incident) {
  if (inc.escalation?.diagnosis) return inc.escalation.diagnosis;
  const a = inc.attempts.at(-1);
  if (a?.error) return "The investigation failed";
  return capitalize(a?.decision?.summary) || inc.alert;
}

function renderIncidentList() {
  const live = [...state.incidents.list].reverse().map((i): StoredIncident => ({
    id: i.id, start: i.start, check: i.check, status: i.status, diagnosis: headline(i),
    end: i.end, attempts: i.attempts.length, seconds: i.seconds ?? undefined, tokens: stats({ list: [i] }).tokens,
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
      el("td", "num", i.attempts), el("td", "num", fmtSeconds(i.seconds)),
      el("td", "num", (i.tokens || 0).toLocaleString()));
    return tr;
  }));
  if (!rows.length) $("incident-rows").append(emptyRow(8, "No incidents yet."));
  $("more").hidden = state.earlierDone || state.allTime === "off";
}

function emptyRow(cols: number, text: string) {
  const tr = el("tr");
  const td = el("td", "muted text", text);
  td.colSpan = cols;
  tr.append(td);
  return tr;
}

async function loadEarlier() {
  try {
    const page = await getJSON<StoredIncident[]>(`api/incidents?limit=${HISTORY_PAGE}&offset=${state.earlier.length}`);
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

async function incidentFor(id: number): Promise<Loaded> {
  const live = state.incidents.byId.get(id);
  if (live) return live;
  if (!state.loaded.has(id)) {
    state.loaded.set(id, null);
    try {
      state.loaded.set(id, foldIncident(await getJSON<AgentEvent[]>("api/incidents/" + id)) || "missing");
    } catch (err) {
      state.loaded.set(id, "missing");
      console.warn(err);
    }
    state.loadRev++;
    state.dirty = true;
    render();
  }
  return state.loaded.get(id) ?? null;
}

async function renderIncidentPage() {
  const id = route().id ?? 0;
  const root = $("incident");
  const inc = await incidentFor(id);
  const back = link("#incidents", "← All incidents", "btn back");
  if (inc === null) {
    root.replaceChildren(back, el("p", "muted", "Loading…"));
    return;
  }
  if (inc === "missing") {
    root.replaceChildren(back, el("div", "empty", `Incident ${id} not found.`));
    return;
  }
  keepOpen(root, () => root.replaceChildren(back, incidentView(inc, false, poll)));
}

// ---- Event log.

function details(e: AgentEvent) {
  const td = el("td", "text");
  const cmd = e.data?.command;
  const at = cmd ? e.summary.indexOf(cmd) : -1;
  if (!cmd || at < 0) td.textContent = e.summary;
  else td.append(e.summary.slice(0, at), el("code", "inline", cmd), e.summary.slice(at + cmd.length));
  if (e.data?.incident !== undefined) td.append(" ", link("#incident-" + e.data.incident, `Incident ${e.data.incident}`, "more small"));
  return td;
}

function renderFeed() {
  const shown: AgentEvent[] = [];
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
    state.allTime = await getJSON<AllTime>("api/stats");
  } catch {
    state.allTime = "off";
  }
  if (state.allTime === "off") {
    $("all-time").replaceChildren(el("p", "muted", "History is off: no FIELDMEDIC_DB."));
    return;
  }
  const s = state.allTime!;
  const decided = s.repaired + s.escalated;
  $("all-time").replaceChildren(...tiles([
    ["Incidents", s.incidents],
    ["Repaired", s.repaired],
    ["Recovery rate", decided ? Math.round((100 * s.repaired) / decided) + "%" : "–"],
    ["Needed a person", s.escalated],
    ["Cleared on their own", s.resolved],
    ["Closed by a restart", s.closed],
    ["Open", s.open],
    ["Commands blocked", s.rejected],
    ["Median repair time", fmtSeconds(s.median_seconds)],
    ["Decisions made", s.decisions],
    ["Second opinions", s.reviews],
    ["Tokens", s.tokens.toLocaleString()],
    ["Cost at paid prices", s.cost != null ? "$" + s.cost.toFixed(2) : "–"],
  ]));
}

// ---- Simulate a failure.

async function loadFaults() {
  let list: Fault[];
  try {
    list = await getJSON<Fault[]>("api/faults");
  } catch {
    $("faults").replaceChildren(el("span", "muted small", "Fault injector unreachable"));
    return;
  }
  $("faults").replaceChildren(...sections(list.map((f) => [f.name, faultRow(f)])));
}

function faultRow(f: Fault) {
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
  div.append(el("b", "", (FAULT_NAMES[f.name] || label(f.name)) + (f.active ? " (running)" : "")), el("span", "", f.description), btn);
  return div;
}

// ---- Routing: #overview, #incidents, #incident-7, #log, #history.

function route(): { page: string; id?: number } {
  const h = location.hash.slice(1) || "overview";
  const m = h.match(/^incident-(\d+)$/);
  if (m) return { page: "incident", id: Number(m[1]) };
  if (h === "activity") return { page: "log" }; // old links
  return { page: ["overview", "incidents", "log", "history"].includes(h) ? h : "overview" };
}

function show() {
  const { page } = route();
  for (const div of document.querySelectorAll<HTMLElement>("[data-page]")) div.hidden = div.dataset.page !== page;
  if (page === "incidents" && !state.earlier.length && !state.earlierDone) loadEarlier();
  if (page === "history") renderHistory();
  if (page === "overview") loadFaults();
  state.dirty = true;
  render();
  window.scrollTo(0, 0);
}

for (const [id, all] of [["show-key", false], ["show-all", true]] as const) {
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
  if (!document.hidden && route().page === "overview") loadFaults();
}, 3000);
setInterval(() => { // keeps the reconnect countdown moving
  if (state.failures > 0) {
    state.dirty = true;
    render();
  }
}, 1000);
show();
poll();
renderSession();
