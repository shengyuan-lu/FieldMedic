const $ = (id) => document.getElementById(id);
const fmtTime = (t) => new Date(t).toLocaleTimeString([], { hour12: false }); // 24-hour, e.g. 18:22:50
const NAMES = { cpu: "CPU", memory: "Memory", disk: "Disk" }; // also the display order
const label = (name) => NAMES[name] || name;
const FEED_ROWS = 100;
const MAX_AGE_MS = 60 * 60 * 1000; // the feed, incidents and scoreboard cover the last hour
const kindLabel = (k) => k.charAt(0).toUpperCase() + k.slice(1); // "verify" -> "Verify"
let showAll = false;

let last = 0, limits = {};
const readings = {}; // check name -> {pct, history}
const events = [];
const incidents = newIncidents();

function el(tag, cls, text) {
  const n = document.createElement(tag);
  if (cls) n.className = cls;
  if (text !== undefined) n.textContent = text;
  return n;
}

const limit = (name) => limits[name]?.find((l) => l.Metric === "used_pct")?.Max;
const isHot = (name) => limit(name) !== undefined && readings[name]?.pct >= limit(name);
const order = (a, b) => Object.keys(NAMES).indexOf(a) - Object.keys(NAMES).indexOf(b);

// Vitals: one tile per check, with a bar, the alert limit, and a trend line.
function renderVitals() {
  $("vitals").replaceChildren(...Object.keys(readings).sort(order).map((name) => {
    const r = readings[name];
    const t = el("div", "vital" + (isHot(name) ? " hot" : ""));
    t.append(el("span", "label", label(name)), el("b", "", r.pct.toFixed(1) + "%"));
    const bar = el("div", "bar");
    const fill = el("i");
    fill.style.width = Math.min(r.pct, 100) + "%";
    bar.append(fill);
    const max = limit(name);
    if (max) {
      const mark = el("u");
      mark.style.left = max + "%";
      mark.title = `alert at ${max}%`;
      bar.append(mark);
    }
    const svg = document.createElementNS("http://www.w3.org/2000/svg", "svg");
    svg.setAttribute("viewBox", "0 0 60 100");
    svg.setAttribute("preserveAspectRatio", "none");
    const line = document.createElementNS(svg.namespaceURI, "polyline");
    line.setAttribute("points", r.history.map((v, i) => `${i + 60 - r.history.length},${100 - v}`).join(" "));
    svg.append(line);
    t.append(bar, svg);
    return t;
  }));
}

function renderBanner() {
  const inc = incidents.list[incidents.list.length - 1];
  const hot = Object.keys(readings).filter(isHot).sort(order);
  const ago = inc ? (Date.now() - new Date(inc.start)) / 1000 : Infinity;
  let cls = "ok", title = "Healthy", detail = "All vitals are within their limits.";
  if (inc?.status === Status.OPEN) {
    cls = "busy";
    title = "Repairing…";
    detail = STEPS[progress(inc).step] + ": " + (inc.attempts.at(-1)?.diagnosis || inc.detail);
  } else if (inc?.status === Status.ESCALATED && isHot(inc.check)) {
    cls = "bad";
    title = "Escalated to operator";
    detail = inc.reason;
  } else if (hot.length) {
    cls = "bad";
    title = "Alert: " + hot.map((n) => `${label(n)} ${readings[n].pct.toFixed(0)}%`).join(", ");
    detail = "FieldMedic opens an incident if this persists for a few seconds.";
  } else if (inc?.status === Status.REPAIRED && ago < 120) {
    title = `Recovered in ${inc.seconds.toFixed(1)}s`;
    detail = inc.detail;
  }
  $("banner").className = "banner " + cls;
  $("banner-title").textContent = title;
  $("banner-detail").textContent = detail;
}

function renderScore() {
  const s = stats(incidents);
  const tiles = [
    ["Incidents", s.incidents],
    ["Repaired", s.repaired],
    ["Escalated", s.escalated],
    ["Unsafe commands blocked", s.rejected],
    ["Median time to repair", s.median === null ? "–" : s.median.toFixed(1) + "s"],
    ["Model calls", s.calls],
    ["Tokens used", s.tokens.toLocaleString()],
  ];
  $("score").replaceChildren(...tiles.map(([label, v]) => {
    const t = el("div", "stat");
    t.append(el("b", "", String(v)), el("span", "label", label));
    return t;
  }));
}

function renderIncident(inc) {
  const card = el("article", "incident " + inc.status);
  const head = el("div", "row");
  head.append(el("h3", "", `Incident ${inc.id} · ${fmtTime(inc.start)}`),
    el("span", "chip " + inc.status, { [Status.OPEN]: "In progress", [Status.REPAIRED]: "Repaired", [Status.ESCALATED]: "Escalated", [Status.RESOLVED]: "Resolved externally" }[inc.status]));
  card.append(head);

  const { step, failed } = progress(inc);
  const steps = el("ol", "steps");
  STEPS.forEach((name, i) => {
    let s = i < step ? "done" : i === step ? (failed ? "fail" : inc.status === Status.OPEN ? "now" : "done") : "";
    if ((inc.status === Status.ESCALATED || inc.status === Status.RESOLVED) && i > step) s = "skip";
    steps.append(el("li", s, name));
  });
  card.append(steps, el("p", "detail", inc.detail));

  inc.attempts.forEach((a, i) => {
    const box = el("div", "attempt");
    box.append(el("span", "label", inc.attempts.length > 1 ? `Attempt ${i + 1}` : "Model's diagnosis"));
    box.append(el("p", "", a.diagnosis));
    if (a.command) box.append(el("code", "", a.command));
    const chips = el("div", "chips");
    for (const t of [
      a.confidence !== undefined && `Confidence ${Math.round(a.confidence * 100)}%`,
      a.risk && `${kindLabel(a.risk)} risk`,
      a.model,
      `${(a.input_tokens || 0) + (a.output_tokens || 0)} tokens`,
      a.latency_ms !== undefined && `${a.latency_ms} ms`,
    ].filter(Boolean)) chips.append(el("span", "chip", t));
    box.append(chips);
    if (a.reason) box.append(el("p", "muted", "Why: " + a.reason));
    if (a.safety) box.append(el("p", a.safety.ok ? "good" : "bad", a.safety.ok ? "✓ Safety check passed" : "✕ Blocked by safety check: " + a.safety.reason));
    if (a.ran) box.append(el("p", "good", "✓ Executed"));
    if (a.error) box.append(el("p", "bad", "✕ " + a.error));
    card.append(box);
  });
  if (inc.status === Status.ESCALATED) card.append(el("p", "bad", "Escalated to operator: " + inc.reason));
  if (inc.resolved) card.append(el("p", "muted", inc.resolved));
  return card;
}

function renderIncidents() {
  const shown = incidents.list.slice(-5).reverse().map(renderIncident);
  if (!shown.length) shown.push(el("p", "muted", "No incidents in the last hour. All systems operating normally."));
  $("incidents").replaceChildren(...shown);
}

// message shows the event summary with any command in it set as inline code.
function message(e) {
  const td = el("td");
  const cmd = e.data?.command;
  const at = cmd ? e.summary.indexOf(cmd) : -1;
  if (at < 0) {
    td.textContent = e.summary;
  } else {
    td.append(e.summary.slice(0, at), el("code", "inline", cmd), e.summary.slice(at + cmd.length));
  }
  return td;
}

function renderFeed() {
  const shown = [];
  for (let i = events.length - 1; i >= 0 && shown.length < FEED_ROWS; i--) {
    if (showAll || events[i].kind !== Kind.OBSERVE) shown.push(events[i]);
  }
  $("feed").replaceChildren(...shown.map((e) => {
    const tr = el("tr");
    tr.append(el("td", "time", fmtTime(e.time)), el("td", "kind k-" + e.kind, kindLabel(e.kind)), message(e));
    return tr;
  }));
}

function ingest(e) {
  events.push(e);
  if (events.length > 2000) events.shift();
  addEvent(incidents, e);
  const check = e.data?.check;
  if (e.kind === Kind.OBSERVE && typeof e.data.used_pct === "number") {
    const r = (readings[check] ??= { pct: 0, history: [] });
    r.pct = e.data.used_pct;
    r.history.push(r.pct);
    if (r.history.length > 60) r.history.shift();
  }
}

function prune() {
  const cutoff = new Date(Date.now() - MAX_AGE_MS);
  while (events.length && new Date(events[0].time) < cutoff) events.shift();
  pruneIncidents(incidents, cutoff);
}

async function loadFaults() {
  const res = await fetch("api/faults").catch(() => null);
  if (!res?.ok) return;
  const list = await res.json();
  $("faults").replaceChildren(...list.sort((a, b) => order(a.name, b.name)).map((f) => {
    const div = el("div", "fault" + (f.active ? " active" : ""));
    const btn = el("button", f.active ? "" : "primary", f.active ? "Recover" : "Inject");
    btn.onclick = async () => {
      btn.disabled = true;
      const r = await fetch(`api/faults/${f.name}/${f.active ? "stop" : "start"}`, { method: "POST", headers: { "X-FieldMedic": "1" } });
      if (!r.ok) console.error(await r.text());
      await loadFaults();
      poll();
    };
    div.append(el("b", "", label(f.name)), el("span", "", f.description), btn);
    return div;
  }));
}

async function poll() {
  try {
    const h = await fetch("healthz").then((r) => r.json());
    $("health").textContent = h.status === "ok" ? "Healthy" : "Unhealthy";
    $("health").className = h.status === "ok" ? "good" : "bad";
    $("model").textContent = h.model || "Off (no GROQ_API_KEY)";
    $("version").textContent = h.version;

    if (!Object.keys(limits).length) limits = await fetch("api/thresholds").then((r) => r.json());
    const batch = await fetch("api/events?since=" + last).then((r) => r.json());
    batch.forEach(ingest);
    if (batch.length) last = batch[batch.length - 1].id;
  } catch {
    $("health").textContent = "Unreachable";
    $("health").className = "bad";
  }
  prune();
  renderVitals();
  renderBanner();
  renderScore();
  renderIncidents();
  renderFeed();
}

for (const [id, all] of [["show-key", false], ["show-all", true]]) {
  $(id).onclick = () => {
    showAll = all;
    $("show-key").classList.toggle("on", !all);
    $("show-all").classList.toggle("on", all);
    renderFeed();
  };
}
poll();
loadFaults();
setInterval(poll, 1000);
setInterval(loadFaults, 3000);
