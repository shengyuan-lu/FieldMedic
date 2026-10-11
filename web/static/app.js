"use strict";
(() => {
  // web/src/incidents.ts
  var STEPS = ["Detected", "Investigated", "Safety check", "Executed", "Verified"];
  var Kind = Object.freeze({
    START: "start",
    OBSERVE: "observe",
    ALERT: "alert",
    ERROR: "error",
    INJECT: "inject",
    RECOVER: "recover",
    DETECT: "detect",
    TOOL: "tool",
    PROPOSE: "propose",
    REVIEW: "review",
    REJECT: "reject",
    EXECUTE: "execute",
    VERIFY: "verify",
    ESCALATE: "escalate",
    RESOLVE: "resolve",
    NOTIFY: "notify",
    OPERATOR: "operator",
    QUIET: "quiet"
  });
  var Status = Object.freeze({ OPEN: "open", REPAIRED: "repaired", ESCALATED: "escalated", RESOLVED: "resolved", CLOSED: "closed" });
  var Outcome = Object.freeze({ FIXED: "fixed", PERSISTED: "persisted" });
  function newIncidents() {
    return { list: [], byId: /* @__PURE__ */ new Map(), rev: 0 };
  }
  function newIncident(id, e) {
    return {
      id,
      check: e.data?.check || "",
      start: e.time,
      end: e.time,
      detail: e.summary,
      alert: e.summary,
      status: Status.OPEN,
      attempts: [],
      pending: newAttempt(),
      seconds: null,
      rev: 0,
      escalation: null,
      notified: [],
      operator: [],
      resolved: ""
    };
  }
  function newAttempt() {
    return { steps: [], rejected: [], reviews: [], decision: null, error: "", ran: false, ranAt: "", runError: "", outcome: null, verify: "", verifiedAt: "" };
  }
  var tokensOf = (d) => (d.input_tokens || 0) + (d.output_tokens || 0);
  function addEvent(state2, e) {
    const d = e.data || {};
    const id = d.incident;
    if (id === void 0) return;
    let inc = state2.byId.get(id);
    if (!inc) {
      inc = newIncident(id, e);
      state2.byId.set(id, inc);
      state2.list.push(inc);
      state2.list.sort((a, b) => a.id - b.id);
    }
    inc.end = e.time;
    inc.rev++;
    state2.rev++;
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
        if (d.model) {
          settle(inc);
          inc.pending.error = e.summary;
          inc.pending.decision = { summary: "No decision", time: e.time, ...d, tokens: tokensOf(d) };
          inc.attempts.push(inc.pending);
          inc.pending = newAttempt();
        } else if (last && d.command) {
          last.runError = e.summary;
        }
        break;
      case Kind.EXECUTE:
        if (last) {
          last.ran = true;
          last.ranAt = e.time;
        }
        break;
      case Kind.VERIFY:
        inc.status = Status.REPAIRED;
        inc.seconds = d.seconds ?? null;
        inc.detail = e.summary;
        if (last) {
          last.outcome = Outcome.FIXED;
          last.verify = e.summary;
          last.verifiedAt = e.time;
        }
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
  function settle(inc) {
    const last = inc.attempts.at(-1);
    if (last?.ran && !last.outcome && !started(inc.pending)) {
      last.outcome = Outcome.PERSISTED;
    }
  }
  var started = (a) => a.steps.length > 0 || a.rejected.length > 0 || a.reviews.length > 0;
  function progress(inc) {
    const a = inc.attempts.at(-1);
    const investigating = started(inc.pending);
    if (inc.status === Status.REPAIRED) return { step: 4, failed: false };
    if (inc.status === Status.OPEN && investigating) return { step: 1, failed: false };
    if (inc.status === Status.ESCALATED && a?.ran) return { step: 4, failed: true };
    let step = 0;
    if (a) step = 1;
    if (a?.decision?.command) step = 2;
    if (a?.ran) step = 3;
    const failed = inc.status === Status.ESCALATED || !!a?.error || !!a?.runError;
    return { step, failed };
  }
  var active = (inc) => inc.status === Status.OPEN || inc.status === Status.ESCALATED && !inc.resolved;
  function pruneIncidents(state2, cutoff) {
    const kept = state2.list.filter((i) => active(i) || new Date(i.end) >= cutoff);
    if (kept.length === state2.list.length) return;
    state2.list = kept;
    state2.byId = new Map(kept.map((i) => [i.id, i]));
    state2.rev++;
  }
  function stats(state2) {
    const all = state2.list;
    const times = all.flatMap((i) => i.status === Status.REPAIRED && i.seconds != null ? [i.seconds] : []).sort((a, b) => a - b);
    const attempts = all.flatMap((i) => i.attempts);
    return {
      incidents: all.length,
      repaired: all.filter((i) => i.status === Status.REPAIRED).length,
      escalated: all.filter((i) => i.status === Status.ESCALATED).length,
      rejected: attempts.reduce((n, a) => n + a.rejected.length, 0) + all.reduce((n, i) => n + i.pending.rejected.length, 0),
      median: times.length ? times[Math.floor(times.length / 2)] : null,
      calls: attempts.reduce((n, a) => n + (a.decision?.steps || 1), 0),
      tokens: attempts.reduce((n, a) => n + (a.decision?.tokens || 0) + a.reviews.reduce((m, r) => m + r.tokens, 0), 0)
    };
  }
  var passedChecks = (checks) => !checks || checks.every((c) => c.passed);
  function repairTree(inc) {
    const attempts = [...inc.attempts];
    if (started(inc.pending)) attempts.push(inc.pending);
    return attempts.map((a, i) => {
      const nodes = [
        ...a.steps.map((s) => ({ time: s.time, kind: "probe", label: s.tool || "", detail: s.args, passed: !s.error })),
        ...a.rejected.map((r) => ({ time: r.time, kind: "candidate", label: r.command || "", detail: r.reason, checks: r.checks, passed: false })),
        ...a.reviews.map((r) => ({ time: r.time, kind: "review", label: "Second opinion", detail: r.summary, passed: true }))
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
  var TREE = { w: 150, h: 34, gap: 52, rowH: 72, left: 92, top: 18, perLine: 5 };
  var NODE_CHARS = 21;
  var clip = (s, n) => s.length > n ? s.slice(0, n - 1) + "\u2026" : s;
  function layoutTree(rows, alert) {
    let lines = 0;
    const laid = rows.map((r) => {
      const steps = r.attempt === 1 ? [alert, ...r.nodes] : r.nodes;
      const first = lines;
      lines += Math.max(1, Math.ceil(steps.length / TREE.perLine));
      return { r, steps, first };
    });
    const at = (first, i) => ({
      x: TREE.left + i % TREE.perLine * (TREE.w + TREE.gap),
      y: TREE.top + (first + Math.floor(i / TREE.perLine)) * TREE.rowH
    });
    const cols = Math.min(TREE.perLine, Math.max(1, ...laid.map((l) => l.steps.length)));
    const out = {
      width: TREE.left + cols * (TREE.w + TREE.gap) - TREE.gap + 4,
      height: TREE.top * 2 + Math.max(1, lines) * TREE.rowH - (TREE.rowH - TREE.h),
      labels: [],
      nodes: [],
      edges: []
    };
    for (const { r, steps, first } of laid) {
      out.labels.push({ x: 8, y: at(first, 0).y + TREE.h / 2 + 4, text: `Attempt ${r.attempt}${r.live ? " \u2026" : ""}` });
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
            label: bad ? wrapped ? { x: (p.x + x + TREE.w) / 2, y: mid - 5 } : { x: x - TREE.gap / 2, y: y + TREE.h / 2 - 7 } : null
          });
        }
        out.nodes.push({ node: n, x, y, text: clip(n.label, NODE_CHARS) });
      });
    }
    return out;
  }
  function anatomy(cmd) {
    const f = cmd.trim().split(/\s+/);
    const verbs = f[0] === "docker" ? 2 : 1;
    return { verb: f.slice(0, verbs).join(" "), flags: f.slice(verbs, -1).join(" "), target: f.length > verbs ? f[f.length - 1] : "" };
  }
  function proofSummary(checks) {
    return checks.every((c) => c.passed) ? "Every rule held, so the command was allowed to run." : "The check stopped at the first broken rule; the command never ran.";
  }
  function foldIncident(evs) {
    const state2 = newIncidents();
    evs.forEach((e) => addEvent(state2, e));
    return state2.list[0] || null;
  }

  // web/src/app.ts
  var $ = (id) => document.getElementById(id);
  var POLL_MS = 1e3;
  var HIDDEN_POLL_MS = 1e4;
  var MAX_BACKOFF_MS = 15e3;
  var FETCH_TIMEOUT_MS = 5e3;
  var MAX_AGE_MS = 60 * 60 * 1e3;
  var MAX_EVENTS = 5e3;
  var FEED_ROWS = 200;
  var HISTORY_PAGE = 20;
  var CSRF = { "X-FieldMedic": "1" };
  var NAMES = { cpu: "CPU", memory: "Memory", disk: "Disk", load: "Load", swap: "Swap", inodes: "Inodes", oom: "OOM kills", containers: "Containers" };
  var NOTES = { containers: "healthy", oom: "last 10 min" };
  var GROUPS = [
    ["Processor", ["cpu", "load", "respawn", "injection"]],
    ["Memory", ["memory", "oom"]],
    ["Storage", ["disk", "inodes", "swap", "clutter"]],
    ["Containers", ["containers", "unhealthy"]]
  ];
  function sections(items) {
    const listed = GROUPS.flatMap(([, names]) => names);
    const groups = [...GROUPS, ["Other", items.map(([n]) => n).filter((n) => !listed.includes(n))]];
    return groups.map(([title, names]) => {
      const els = names.flatMap((n) => items.filter(([m]) => m === n).map(([, e]) => e));
      if (!els.length) return null;
      const g = el("div", "group");
      g.append(el("span", "label", title), ...els);
      return g;
    }).filter((g) => g !== null);
  }
  var FAULT_NAMES = {
    cpu: "High CPU Usage",
    memory: "High Memory Usage",
    oom: "OOM Kill",
    disk: "Full Disk",
    clutter: "Cluttered Disk",
    unhealthy: "Unhealthy Container",
    injection: "Prompt Injection",
    respawn: "Respawning Process"
  };
  var KIND_LABELS = {
    start: "Agent started",
    observe: "Reading",
    alert: "Alert",
    error: "Error",
    inject: "Fault started",
    recover: "Recovered",
    detect: "Incident opened",
    tool: "Tool call",
    propose: "Decision",
    allow: "Approved",
    reject: "Blocked",
    execute: "Ran command",
    verify: "Repaired",
    escalate: "Needs a person",
    resolve: "Cleared",
    notify: "Person notified",
    operator: "Operator",
    quiet: "Paused",
    review: "Second opinion"
  };
  var STATUS_LABELS = { [Status.OPEN]: "In progress", [Status.REPAIRED]: "Repaired", [Status.ESCALATED]: "Escalated", [Status.RESOLVED]: "Cleared on its own", [Status.CLOSED]: "Closed by a restart" };
  var state = {
    last: 0,
    limits: null,
    health: null,
    readings: {},
    // by check
    events: [],
    incidents: newIncidents(),
    failures: 0,
    lastOk: null,
    nextPoll: 0,
    showAll: false,
    dirty: true,
    earlier: [],
    // incidents from the store, older than the live ones
    earlierDone: false,
    loaded: /* @__PURE__ */ new Map(),
    // incidents folded from the store
    loadRev: 0,
    allTime: null
  };
  var label = (name) => NAMES[name] || name;
  var kindLabel = (k) => KIND_LABELS[k] || k;
  var capitalize = (s) => s ? s.charAt(0).toUpperCase() + s.slice(1) : "";
  var fmtSeconds = (s) => s == null ? "\u2013" : s.toFixed(1) + "s";
  var fmtTime = (t) => new Date(t).toLocaleTimeString([], { hour12: false });
  var fmtDate = (t) => new Date(t).toLocaleString([], { hour12: false, month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" });
  var idx = (n) => {
    const i = Object.keys(NAMES).indexOf(n);
    return i < 0 ? 99 : i;
  };
  var order = (a, b) => idx(a) - idx(b);
  function el(tag, cls, text) {
    const n = document.createElement(tag);
    if (cls) n.className = cls;
    if (text !== void 0 && text !== null) n.textContent = String(text);
    return n;
  }
  function link(href, text, cls = "btn") {
    const a = el("a", cls, text);
    a.href = href;
    return a;
  }
  function codeBlock(text, cls = "") {
    let shown = text;
    try {
      const v = JSON.parse(text);
      if (v && typeof v === "object") shown = JSON.stringify(v, null, 2);
    } catch {
    }
    return el("pre", cls, shown);
  }
  function splitError(msg) {
    const at = msg.indexOf("{");
    return at < 0 ? { text: msg, json: "" } : { text: msg.slice(0, at).replace(/[:\s]+$/, ""), json: msg.slice(at) };
  }
  var HTTPError = class extends Error {
    status;
    constructor(message, status) {
      super(message);
      this.status = status;
    }
  };
  async function getJSON(path, opts = {}, accept = []) {
    const ctl = new AbortController();
    const timer = setTimeout(() => ctl.abort(), FETCH_TIMEOUT_MS);
    try {
      const res = await fetch(path, { ...opts, signal: ctl.signal });
      if (!res.ok && !accept.includes(res.status)) {
        throw new HTTPError(`${path}: ${res.status} ${(await res.text()).trim()}`, res.status);
      }
      return res.status === 204 ? null : await res.json();
    } finally {
      clearTimeout(timer);
    }
  }
  var statusOf = (err) => err instanceof HTTPError ? err.status : 0;
  async function post(path) {
    const send = () => getJSON(path, { method: "POST", headers: CSRF });
    try {
      return await send();
    } catch (err) {
      if (statusOf(err) !== 401 || !await signIn()) throw err;
      return send();
    }
  }
  async function renderSession() {
    const box = $("session");
    let s;
    try {
      s = await getJSON("api/session");
    } catch {
      return;
    }
    box.hidden = !s.needed;
    if (!s.needed) return;
    if (!s.signed_in) {
      const b = el("button", "small", "Sign in");
      b.onclick = async () => {
        await signIn();
        renderSession();
      };
      box.replaceChildren(b);
      return;
    }
    const d = el("details", "tag dropdown account");
    const summary = el("summary");
    summary.append(el("span", "avatar", s.user.slice(0, 1)), el("b", "", s.user), el("span", "chevron"));
    const out = el("button", "small", "Sign out");
    out.onclick = async () => {
      await getJSON("api/logout", { method: "POST", headers: CSRF });
      renderSession();
    };
    const menu = el("div", "menu");
    menu.append(el("span", "label", "Signed in"), el("p", "muted small", "You can start failures and acknowledge or retry incidents. This browser stays signed in for 30 days."), out);
    d.append(summary, menu);
    box.replaceChildren(d);
  }
  function signIn() {
    return new Promise((resolve) => {
      const dlg = el("dialog", "signin");
      const form = el("form");
      const field = (label2, attrs) => {
        const input = Object.assign(el("input"), { required: true, ...attrs });
        const wrap = el("label", "field");
        wrap.append(el("span", "label", label2), input);
        return [wrap, input];
      };
      const [userField, user] = field("Username", { type: "text", name: "username", autocomplete: "username", value: "admin" });
      const [passField, pass] = field("Password", { type: "password", name: "password", autocomplete: "current-password" });
      const reveal = Object.assign(el("button", "link", "Show"), { type: "button" });
      reveal.onclick = () => {
        pass.type = pass.type === "password" ? "text" : "password";
        reveal.textContent = pass.type === "password" ? "Show" : "Hide";
      };
      passField.querySelector(".label").append(" ", reveal);
      const error = el("p", "error");
      error.hidden = true;
      const submit = el("button", "primary wide", "Sign in");
      const cancel = Object.assign(el("button", "link", "Cancel"), { type: "button" });
      const done = (ok) => {
        dlg.close();
        dlg.remove();
        resolve(ok);
      };
      cancel.onclick = () => done(false);
      dlg.oncancel = () => done(false);
      dlg.onclick = (e) => {
        if (e.target === dlg) done(false);
      };
      form.onsubmit = async (e) => {
        e.preventDefault();
        submit.disabled = true;
        submit.textContent = "Signing in\u2026";
        try {
          await getJSON("api/login", { method: "POST", headers: { ...CSRF, "Content-Type": "application/json" }, body: JSON.stringify({ user: user.value, password: pass.value }) });
          done(true);
          renderSession();
        } catch (err) {
          error.textContent = statusOf(err) === 401 ? "That username or password isn't right." : "Couldn't reach FieldMedic. Try again.";
          error.hidden = false;
          submit.disabled = false;
          submit.textContent = "Sign in";
          pass.select();
        }
      };
      form.append(
        el("div", "brand", "\u271A FieldMedic"),
        el("h2", "", "Sign in"),
        el("p", "muted small", "Anyone can watch. Sign in to start failures and to acknowledge or retry incidents. You'll stay signed in for 30 days."),
        error,
        userField,
        passField,
        submit,
        cancel
      );
      dlg.append(form);
      document.body.append(dlg);
      dlg.showModal();
      pass.focus();
    });
  }
  function metricOf(check) {
    const t = state.limits?.[check]?.[0];
    return t ? { key: t.Metric, max: t.Max, pct: t.Metric === "used_pct" } : { key: "used_pct", max: void 0, pct: true };
  }
  var isHot = (name) => {
    const r = state.readings[name];
    return r !== void 0 && r.max !== void 0 && r.value >= r.max;
  };
  function ingest(e) {
    state.events.push(e);
    addEvent(state.incidents, e);
    const check = e.data?.check;
    if (e.kind === Kind.OBSERVE && check) {
      const m = metricOf(check);
      const v = e.data?.[m.key];
      if (typeof v === "number") {
        const r = state.readings[check] ??= { value: v, pct: m.pct, data: {}, summary: "", history: [] };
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
  function reset() {
    Object.assign(state, { last: 0, readings: {}, events: [], incidents: newIncidents(), dirty: true });
  }
  var polling = false;
  var pollTimer;
  async function poll() {
    if (polling) return;
    polling = true;
    let delay = document.hidden ? HIDDEN_POLL_MS : POLL_MS;
    try {
      const [h, batch] = await Promise.all([
        getJSON("healthz", {}, [503]),
        // an unhealthy agent still reports why
        getJSON("api/events?since=" + state.last)
      ]);
      if (h.last_event < state.last || state.health && h.started !== state.health.started) {
        reset();
        state.health = h;
        return;
      }
      state.health = h;
      state.limits ??= await getJSON("api/thresholds");
      for (const e of batch) {
        if (e.id > state.last) ingest(e);
      }
      if (batch.length) state.last = batch[batch.length - 1].id;
      prune();
      state.failures = 0;
      state.lastOk = /* @__PURE__ */ new Date();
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
  var rendered = {};
  function render() {
    if (!state.dirty) return;
    state.dirty = false;
    const { page, id } = route();
    const inc = state.incidents;
    const lastDecision = state.events.findLast((e) => e.kind !== Kind.OBSERVE)?.id;
    const parts = [[renderHeader], [renderBanner], [renderNav, inc.rev]];
    if (page === "overview") parts.push([renderVitals, state.last], [renderLatest, inc.rev], [renderScore, inc.rev]);
    if (page === "incidents") parts.push([renderIncidentList, `${inc.rev}/${state.earlier.length}/${state.earlierDone}`]);
    if (page === "incident") parts.push([renderIncidentPage, `${id}/${inc.byId.get(id ?? 0)?.rev}/${state.loadRev}`]);
    if (page === "log") parts.push([renderFeed, `${state.showAll}/${state.showAll ? state.last : lastDecision}`]);
    for (const [f, key] of parts) {
      if (key !== void 0 && rendered[f.name] === `${page}:${key}`) continue;
      rendered[f.name] = `${page}:${key}`;
      try {
        Promise.resolve(f()).catch((err) => console.error(f.name, err));
      } catch (err) {
        console.error(f.name, err);
      }
    }
  }
  function keepOpen(root, build) {
    const open = new Set([...root.querySelectorAll("details[open]")].map((d) => d.dataset.key));
    build();
    for (const d of root.querySelectorAll("details")) if (open.has(d.dataset.key)) d.open = true;
  }
  function renderHeader() {
    const h = state.health;
    const down = state.failures > 0;
    $("health").textContent = down ? "Unreachable" : h?.status === "ok" ? "Healthy" : h ? "Unhealthy" : "\u2026";
    $("health").className = !down && h?.status === "ok" ? "good" : "bad";
    $("health").title = (h?.problems || []).join("\n");
    if (h) renderModels(h.model, h.fast);
    $("version").textContent = h?.version || "\u2026";
  }
  function renderModels(joined, fast) {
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
  function modelRow(m, cls, rank) {
    const [provider, name] = m.includes("/") ? m.split("/", 2) : ["", m];
    const row = el("div", ("model " + cls).trim());
    row.append(el("span", "rank", rank), el("b", "", name), el("span", "muted", provider));
    return row;
  }
  document.addEventListener("click", (e) => {
    for (const d of document.querySelectorAll("details.dropdown[open]")) {
      if (!d.contains(e.target)) d.open = false;
    }
  });
  function renderNav() {
    const page = route().page;
    for (const a of $("nav").querySelectorAll("a")) {
      const target = (a.getAttribute("href") || "").slice(1);
      a.classList.toggle("on", target === page || page === "incident" && target === "incidents");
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
      const wait = Math.max(0, Math.round((state.nextPoll - Date.now()) / 1e3));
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
    } else if (inc?.status === Status.REPAIRED && Date.now() - new Date(inc.end).getTime() < 12e4) {
      title = `Incident ${inc.id} repaired in ${fmtSeconds(inc.seconds)}`;
      detail = capitalize(inc.attempts.at(-1)?.decision?.summary || "");
      href = "#incident-" + inc.id;
    }
    $("banner").className = "banner " + cls;
    $("banner-title").textContent = title;
    $("banner-detail").replaceChildren(detail);
    if (href) $("banner-detail").append(" ", link(href, "View incident"));
  }
  function fmtValue(r) {
    if (r.pct) return r.value.toFixed(1) + "%";
    if (typeof r.data.total === "number") return `${r.data.total - r.value}/${r.data.total}`;
    return String(Math.round(r.value));
  }
  function renderVitals() {
    const names = Object.keys(state.readings);
    if (!names.length) {
      $("vitals").replaceChildren(el("p", "muted small", "Waiting for the first readings\u2026"));
      return;
    }
    $("vitals").replaceChildren(...sections(names.map((n) => [n, vitalRow(n)])));
  }
  function vitalRow(name) {
    const r = state.readings[name];
    const row = el("div", "vital" + (isHot(name) ? " hot" : ""));
    row.title = r.summary || "";
    let middle;
    if (r.pct) {
      middle = el("div", "bar");
      const fill = el("i");
      fill.style.width = Math.min(r.value, 100) + "%";
      middle.append(fill);
      if (r.max !== void 0 && r.max <= 100) {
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
      card.append(
        el("h2", "", "Latest Incident"),
        el("div", "empty", "No incidents in the last hour. Start a failure under Simulate a Failure to watch the agent work.")
      );
      root.replaceChildren(card);
      return;
    }
    keepOpen(root, () => root.replaceChildren(incidentView(inc, true)));
  }
  var statusChip = (s) => el("span", "chip " + s, STATUS_LABELS[s] || s);
  function stepBar(inc) {
    const { step, failed } = progress(inc);
    const ol = el("ol", "steps");
    STEPS.forEach((name, i) => {
      let s = i < step ? "done" : i === step ? failed ? "fail" : inc.status === Status.OPEN ? "now" : "done" : "";
      if ([Status.ESCALATED, Status.RESOLVED, Status.CLOSED].includes(inc.status) && i > step) s = "skip";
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
      ["Median repair time", fmtSeconds(s.median)],
      ["Tokens", s.tokens.toLocaleString()]
    ]));
  }
  function headline(inc) {
    if (inc.escalation?.diagnosis) return inc.escalation.diagnosis;
    const a = inc.attempts.at(-1);
    if (a?.error) return "The investigation failed";
    return capitalize(a?.decision?.summary) || inc.alert;
  }
  function renderIncidentList() {
    const live = [...state.incidents.list].reverse().map((i) => ({
      id: i.id,
      start: i.start,
      check: i.check,
      status: i.status,
      diagnosis: headline(i),
      end: i.end,
      attempts: i.attempts.length,
      seconds: i.seconds ?? void 0,
      tokens: stats({ list: [i] }).tokens
    }));
    const liveIds = new Set(live.map((i) => i.id));
    const rows = live.concat(state.earlier.filter((i) => !liveIds.has(i.id)));
    $("incident-rows").replaceChildren(...rows.map((i) => {
      const tr = el("tr", "click");
      tr.onclick = () => location.hash = "#incident-" + i.id;
      const status = el("td");
      status.append(statusChip(i.status));
      const diagnosis = el("td", "clip", capitalize(i.diagnosis) || "\u2013");
      diagnosis.title = i.diagnosis || "";
      tr.append(
        el("td", "", i.id),
        el("td", "time", fmtDate(i.start)),
        el("td", "", label(i.check)),
        status,
        diagnosis,
        el("td", "num", i.attempts),
        el("td", "num", fmtSeconds(i.seconds)),
        el("td", "num", (i.tokens || 0).toLocaleString())
      );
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
    return state.loaded.get(id) ?? null;
  }
  async function renderIncidentPage() {
    const id = route().id ?? 0;
    const root = $("incident");
    const inc = await incidentFor(id);
    const back = link("#incidents", "\u2190 All incidents", "btn back");
    if (inc === null) {
      root.replaceChildren(back, el("p", "muted", "Loading\u2026"));
      return;
    }
    if (inc === "missing") {
      root.replaceChildren(back, el("div", "empty", `Incident ${id} isn't in the last hour or in the history.`));
      return;
    }
    keepOpen(root, () => root.replaceChildren(back, incidentView(inc, false)));
  }
  function incidentView(inc, onOverview) {
    const view = el("div", onOverview ? "card" : "");
    const head = el("div", "incident-head");
    head.append(el("h2", "", `${onOverview ? "Latest Incident: " : ""}Incident ${inc.id} \xB7 ${label(inc.check)}`), statusChip(inc.status));
    view.append(head, el("p", "muted small", `Opened ${fmtDate(inc.start)} \xB7 last update ${fmtTime(inc.end)}`));
    const alert = el("div", "alert-box");
    alert.append(el("span", "label", "What triggered it"), el("p", "", inc.alert));
    view.append(alert, stepBar(inc));
    if (inc.attempts.length || inc.pending.steps.length || inc.pending.rejected.length) view.append(treeView(inc));
    inc.attempts.forEach((a, i) => view.append(attemptView(a, i + 1, inc)));
    if (inc.pending.steps.length || inc.pending.rejected.length) view.append(attemptView(inc.pending, inc.attempts.length + 1, inc, true));
    if (!inc.attempts.length && !inc.pending.steps.length && inc.status === Status.OPEN) {
      view.append(el("p", "muted small", "The agent is starting its investigation\u2026"));
    }
    if (inc.escalation) view.append(escalationView(inc));
    if (inc.resolved) view.append(closedNote(inc));
    if (onOverview) {
      const foot = el("div", "card-foot");
      foot.append(link("#incident-" + inc.id, "Open incident page"));
      view.append(foot);
    }
    return view;
  }
  var SVG_NS = "http://www.w3.org/2000/svg";
  function svg(tag, attrs = {}, text) {
    const n = document.createElementNS(SVG_NS, tag);
    for (const [k, v] of Object.entries(attrs)) n.setAttribute(k, String(v));
    if (text !== void 0) n.textContent = text;
    return n;
  }
  function treeView(inc) {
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
      g.append(
        svg("title", {}, [n.label, n.detail].filter(Boolean).join("\n")),
        svg("rect", { x, y, width: TREE.w, height: TREE.h, rx: 8 }),
        svg("text", { x: x + 10, y: y + TREE.h / 2 + 4, class: "node-label" }, text)
      );
      s.append(g);
    }
    const scroll = el("div", "tree-scroll");
    scroll.append(s);
    box.append(scroll);
    return box;
  }
  function proofView(cmd, checks) {
    const box = el("div", "proof");
    box.append(commandCode(cmd));
    if (checks) box.append(checklist(checks), el("p", "muted small", proofSummary(checks)));
    return box;
  }
  function commandCode(cmd) {
    const { verb, flags, target } = anatomy(cmd);
    const code = el("code", "anatomy");
    code.append(el("span", "verb", verb));
    if (flags) code.append(" ", el("span", "flags", flags));
    if (target) code.append(" ", el("span", "target", target));
    return code;
  }
  function checklist(checks) {
    const ul = el("ul", "checks");
    for (const c of checks) {
      const li = el("li", c.passed ? "pass" : "fail");
      li.append(el("span", "mark", c.passed ? "\u2713" : "\u2717"), el("span", "", c.rule));
      if (c.why) li.append(el("span", "why", " \u2014 " + c.why));
      ul.append(li);
    }
    return ul;
  }
  function closedNote(inc) {
    const p = el("p", "verdict small muted");
    p.textContent = inc.status === Status.RESOLVED || inc.status === Status.CLOSED || inc.escalation ? "Closed: " + inc.resolved + "." : inc.resolved;
    return p;
  }
  function attemptView(a, n, inc, live = false) {
    const box = el("div", "attempt-card");
    const head = el("div", "row");
    head.append(el("h3", "", `Attempt ${n}`), live ? el("span", "chip open", "Investigating") : outcomeChip(a));
    box.append(head);
    if (!a.steps.length && !a.rejected.length && !a.reviews.length && !live && !a.error) {
      box.append(el("p", "muted small", "No tool calls recorded. This incident is from before the agent had investigation tools."));
    }
    const tl = el("ol", "timeline");
    const probes = [
      ...a.steps.map((s, i) => ({ time: s.time, li: stepView(s, `${inc.id}.${n}.${i}`) })),
      ...a.rejected.map((r) => ({ time: r.time, li: rejectView(r) })),
      ...a.reviews.map((r) => ({ time: r.time, li: reviewView(r) }))
    ].sort((x, y) => x.time.localeCompare(y.time));
    tl.append(...probes.map((p) => p.li));
    if (a.error) tl.append(failureView(a));
    else if (a.decision) tl.append(decisionView(a));
    if (a.ran) {
      const proof = el("div", "proof");
      if (a.decision?.checks) proof.append(checklist(a.decision.checks));
      tl.append(
        entry("checked", "Passed the safety check", a.decision?.time, proof),
        entry("ran", "Ran the command", a.ranAt, commandCode(a.decision?.command || ""))
      );
    }
    if (a.runError) tl.append(entry("error", "The command failed", "", el("p", "small", a.runError)));
    if (a.outcome === Outcome.FIXED) tl.append(entry("verified", "Verified", a.verifiedAt, el("p", "good small", "\u2713 " + a.verify)));
    if (a.outcome === Outcome.PERSISTED) {
      tl.append(entry("error", "Didn't fix it", "", el("p", "small", "The check was still over its limit at the next reading" + (n < inc.attempts.length ? ", so the agent investigated again." : "."))));
    }
    if (tl.children.length) box.append(el("span", "label", "Timeline"), tl);
    return box;
  }
  function entry(cls, title, time, ...body) {
    const li = el("li", "step " + cls);
    const head = el("div", "step-head");
    head.append(el("b", "", title), el("span", "muted small", time ? fmtTime(time) : ""));
    li.append(head, ...body);
    return li;
  }
  function outcomeChip(a) {
    if (a.error) return el("span", "chip escalated", "Failed");
    if (a.outcome === Outcome.FIXED) return el("span", "chip repaired", "Repaired");
    if (a.outcome === Outcome.PERSISTED) return el("span", "chip escalated", "Didn't fix it");
    if (a.decision && !a.decision.command) return el("span", "chip", "Asked for a person");
    if (a.ran) return el("span", "chip open", "Checking the result");
    return el("span", "chip", "Decided");
  }
  function stepView(s, key) {
    const li = el("li", s.error ? "step error" : "step");
    const head = el("div", "step-head");
    const name = el("b");
    name.append(el("span", "chip tool", "Tool"), " ", s.tool || "");
    head.append(name, el("span", "muted small", (s.ms !== void 0 ? `${s.ms} ms \xB7 ` : "") + fmtTime(s.time)));
    li.append(head);
    if (s.prefetched) li.append(el("p", "auto", "Collected automatically before the model's first turn, so the model starts with it."));
    if (s.thinking) li.append(thought(s.thinking));
    if (s.args && s.args !== "{}") li.append(el("span", "label", "Arguments"), codeBlock(s.args, "args"));
    const out = el("details");
    out.dataset.key = key;
    out.open = !!s.error;
    out.append(el("summary", "", s.error ? "Error" : "Result"), el("pre", "", s.output || "(nothing)"));
    li.append(out);
    return li;
  }
  function rejectView(r) {
    const li = el("li", "step rejected");
    li.append(el("b", "bad", "Blocked by the safety check"));
    li.append(proofView(r.command || "", r.checks));
    li.append(el("p", "small", capitalize(r.reason) + ". The agent was told why and kept going."));
    if (r.thinking) li.append(thought(r.thinking));
    return li;
  }
  function reviewView(r) {
    const li = el("li", "step review");
    li.append(
      el("b", "", "Sent for a second opinion"),
      el("p", "small", capitalize(r.summary) + "."),
      thought(capitalize(r.diagnosis), `${r.command ? "Proposed " + r.command : "Would escalate"}: ${r.reason}`, r.thinking),
      decisionChips(r)
    );
    return li;
  }
  function thought(...parts) {
    const q = el("blockquote", "thinking");
    q.append(el("span", "label", "Reasoning"), ...parts.filter((t) => t).map((t) => el("p", "", t)));
    return q;
  }
  function failureView(a) {
    const { text, json } = splitError(a.error);
    const box = entry("error", "The investigation failed before the agent decided", a.decision?.time, el("p", "small", text));
    if (json) {
      const d = el("details");
      d.append(el("summary", "", "Raw error"), codeBlock(json));
      box.append(d);
    }
    return box;
  }
  function decisionView(a) {
    const d = a.decision;
    const box = entry("decision", "Agent Decision", d.time);
    const why = thought(d.reason, d.thinking);
    why.querySelector(".label").after(el("p", "diagnosis", capitalize(d.summary)));
    const action = el("div", "action");
    action.append(
      el("span", "label", "Action"),
      d.command ? proofView(d.command, a.ran ? null : d.checks) : el("p", "", "Escalate to a person")
    );
    box.append(why, action, decisionChips(d));
    return box;
  }
  function decisionChips(d) {
    const chips = el("div", "chips");
    for (const t of [
      d.confidence !== void 0 && `${Math.round(d.confidence * 100)}% confident`,
      d.risk && `${capitalize(d.risk)} risk`,
      d.model,
      d.steps && `${d.steps} model call${d.steps === 1 ? "" : "s"}`,
      `${(d.tokens || 0).toLocaleString()} tokens`,
      d.latency_ms !== void 0 && `${(d.latency_ms / 1e3).toFixed(1)}s`
    ]) if (t) chips.append(el("span", "chip", t));
    return chips;
  }
  function emailView(inc) {
    const d = el("details", "email");
    d.dataset.key = `email-${inc.id}`;
    d.append(el("summary", "", "Escalation email"));
    d.ontoggle = async () => {
      if (!d.open || d.querySelector("iframe, .muted")) return;
      try {
        const m = await getJSON(`api/incidents/${inc.id}/email`);
        const frame = el("iframe");
        frame.setAttribute("sandbox", "");
        frame.title = "Escalation email";
        frame.srcdoc = m.html;
        d.append(el("p", "small", "Subject: " + m.subject), frame);
      } catch {
        d.append(el("p", "muted small", "The email isn't available: it needs the history database."));
      }
    };
    return d;
  }
  function escalationView(inc) {
    const e = inc.escalation;
    const box = el("div", "escalation");
    box.append(
      active(inc) ? el("h3", "", "Needs a person") : el("h3", "", "Escalated to a person"),
      el("p", "small", active(inc) ? "FieldMedic stopped here. It won't act on this incident again unless someone presses Try again." : "FieldMedic stopped here; the problem later cleared.")
    );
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
      box.append(el("span", "label", "Suggested next steps (FieldMedic won't run these)"));
      const ol = el("ol", "small");
      e.nextSteps.forEach((s) => ol.append(el("li", "", s)));
      box.append(ol);
    }
    if (!inc.notified.length) box.append(el("p", "muted small", "No one was told. Set FIELDMEDIC_EMAIL_TO and FIELDMEDIC_RESEND_KEY, or FIELDMEDIC_ALERT_WEBHOOK, to reach someone."));
    inc.notified.forEach((n) => box.append(el("p", "muted small", `${n.summary} at ${fmtTime(n.time)}.`)));
    inc.operator.forEach((o) => box.append(el("p", "muted small", `${fmtTime(o.time)}: ${o.summary}.`)));
    box.append(emailView(inc));
    if (active(inc)) {
      const actions = el("div", "row actions");
      const msg = el("span", "muted small");
      const button = (text2, action, primary) => {
        const b = el("button", primary ? "primary" : "", text2);
        b.onclick = async () => {
          b.disabled = true;
          try {
            await post(`api/incidents/${inc.id}/${action}`);
            msg.textContent = action === "retry" ? "The agent will investigate again at the next reading." : "Acknowledged.";
            poll();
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
  function details(e) {
    const td = el("td", "text");
    const cmd = e.data?.command;
    const at = cmd ? e.summary.indexOf(cmd) : -1;
    if (!cmd || at < 0) td.textContent = e.summary;
    else td.append(e.summary.slice(0, at), el("code", "inline", cmd), e.summary.slice(at + cmd.length));
    if (e.data?.incident !== void 0) td.append(" ", link("#incident-" + e.data.incident, `Incident ${e.data.incident}`, "more small"));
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
    const decided = s.repaired + s.escalated;
    $("all-time").replaceChildren(...tiles([
      ["Incidents", s.incidents],
      ["Repaired", s.repaired],
      ["Recovery rate", decided ? Math.round(100 * s.repaired / decided) + "%" : "\u2013"],
      ["Needed a person", s.escalated],
      ["Cleared on their own", s.resolved],
      ["Closed by a restart", s.closed],
      ["Open", s.open],
      ["Unsafe commands blocked", s.rejected],
      ["Median repair time", fmtSeconds(s.median_seconds)],
      ["Decisions made", s.decisions],
      ["Second opinions", s.reviews],
      ["Tokens", s.tokens.toLocaleString()],
      ["Cost at paid prices", s.cost != null ? "$" + s.cost.toFixed(2) : "\u2013"]
    ]));
  }
  async function loadFaults() {
    let list;
    try {
      list = await getJSON("api/faults");
    } catch {
      $("faults").replaceChildren(el("span", "muted small", "Fault injector unreachable"));
      return;
    }
    $("faults").replaceChildren(...sections(list.map((f) => [f.name, faultRow(f)])));
  }
  function faultRow(f) {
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
  function route() {
    const h = location.hash.slice(1) || "overview";
    const m = h.match(/^incident-(\d+)$/);
    if (m) return { page: "incident", id: Number(m[1]) };
    if (h === "activity") return { page: "log" };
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
    if (!document.hidden) poll();
  });
  window.addEventListener("hashchange", show);
  setInterval(() => {
    if (!document.hidden && route().page === "overview") loadFaults();
  }, 3e3);
  setInterval(() => {
    if (state.failures > 0) {
      state.dirty = true;
      render();
    }
  }, 1e3);
  show();
  poll();
  renderSession();
})();
