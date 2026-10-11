// Run with: node --test web/*.test.ts
import test from "node:test";
import assert from "node:assert/strict";
import {
  Kind, Status, Outcome, TREE, newIncidents, addEvent, progress, active, pruneIncidents, stats, foldIncident,
  repairTree, layoutTree, anatomy, proofSummary, type AgentEvent, type EventData,
} from "./src/incidents.ts";

let nextId = 1;
const ev = (kind: string, data: EventData = {}, summary: string = kind, time = "2026-10-03T12:00:00Z"): AgentEvent => ({ id: nextId++, time, kind, summary, data });

function fold(...evs: AgentEvent[]) {
  const s = newIncidents();
  evs.forEach((e) => addEvent(s, e));
  return s;
}

test("ignores events without an incident", () => {
  const s = fold(ev(Kind.OBSERVE, { check: "cpu" }), ev(Kind.ALERT));
  assert.equal(s.list.length, 0);
  assert.equal(s.rev, 0);
});

test("rev counts changes per incident and overall", () => {
  const s = fold(ev(Kind.DETECT, { incident: 1 }), ev(Kind.TOOL, { incident: 1 }), ev(Kind.DETECT, { incident: 2 }));
  assert.equal(s.byId.get(1)!.rev, 2);
  assert.equal(s.byId.get(2)!.rev, 1);
  assert.equal(s.rev, 3);
  pruneIncidents(s, new Date(0));
  assert.equal(s.rev, 3, "nothing dropped, so nothing to redraw");
});

test("prune keeps an escalation that still needs a person", () => {
  const old = "2026-10-03T10:00:00Z";
  const s = fold(
    ev(Kind.DETECT, { incident: 1 }, "cpu", old), ev(Kind.ESCALATE, { incident: 1 }, "operator", old),
    ev(Kind.DETECT, { incident: 2 }, "disk", old), ev(Kind.VERIFY, { incident: 2, seconds: 3 }, "fixed", old),
  );
  pruneIncidents(s, new Date("2026-10-03T12:00:00Z"));
  assert.deepEqual(s.list.map((i) => i.id), [1]);
});

test("a failed notification isn't a failed command", () => {
  const s = fold(
    ev(Kind.DETECT, { incident: 1 }), ev(Kind.PROPOSE, { incident: 1, command: "kill 7" }), ev(Kind.EXECUTE, { incident: 1 }),
    ev(Kind.ESCALATE, { incident: 1 }), ev(Kind.ERROR, { incident: 1, channel: "email", error: "API key is invalid" }, "Notification by email failed"),
  );
  assert.equal(s.byId.get(1)!.attempts[0].runError, "");
  addEvent(s, ev(Kind.ERROR, { incident: 1, command: "kill 7" }, "Command failed: no such process"));
  assert.equal(s.byId.get(1)!.attempts[0].runError, "Command failed: no such process");
});

test("investigation, repair and verification", () => {
  const s = fold(
    ev(Kind.DETECT, { incident: 1, check: "disk" }, "Disk 95%"),
    ev(Kind.TOOL, { incident: 1, tool: "filesystems", args: "{}", output: "/ 95%", latency_ms: 3, prefetched: true }),
    ev(Kind.TOOL, { incident: 1, tool: "largest_files", args: '{"dir":"/var/log"}', output: "big.log" }),
    ev(Kind.PROPOSE, { incident: 1, command: "rm /var/log/big.log", reason: "it is the log", steps: 3, input_tokens: 900, output_tokens: 60 }, "Log filled the disk", "2026-10-03T12:00:03Z"),
    ev(Kind.EXECUTE, { incident: 1, command: "rm /var/log/big.log" }, "execute", "2026-10-03T12:00:04Z"),
    ev(Kind.VERIFY, { incident: 1, seconds: 4.2 }, "Disk 40%, repaired in 4.2s", "2026-10-03T12:00:20Z"),
  );
  const inc = s.list[0];
  assert.equal(inc.status, Status.REPAIRED);
  assert.equal(inc.check, "disk");
  assert.equal(inc.alert, "Disk 95%", "the alert survives the verify summary");
  assert.equal(active(inc), false);
  assert.equal(inc.attempts.length, 1);
  const a = inc.attempts[0];
  assert.deepEqual(a.steps.map((x) => x.tool), ["filesystems", "largest_files"]);
  assert.equal(a.steps[0].prefetched, true);
  assert.equal(a.steps[1].prefetched, false);
  assert.equal(a.decision!.summary, "Log filled the disk");
  assert.equal(a.decision!.tokens, 960);
  assert.equal(a.ran, true);
  assert.equal(a.outcome, Outcome.FIXED);
  assert.deepEqual([a.decision!.time, a.ranAt, a.verifiedAt], ["2026-10-03T12:00:03Z", "2026-10-03T12:00:04Z", "2026-10-03T12:00:20Z"],
    "the timeline places the decision, the command and the verification");
  assert.deepEqual(progress(inc), { step: 4, failed: false });
  const st = stats(s);
  assert.equal(st.repaired, 1);
  assert.equal(st.median, 4.2);
  assert.equal(st.calls, 3);
  assert.equal(st.tokens, 960);
});

test("a fix that didn't help, then escalation with next steps", () => {
  const s = fold(
    ev(Kind.DETECT, { incident: 2, check: "cpu" }),
    ev(Kind.TOOL, { incident: 2, tool: "list_processes" }),
    ev(Kind.REJECT, { incident: 2, command: "kill 1", reason: "protected" }),
    ev(Kind.PROPOSE, { incident: 2, command: "kill 42" }),
    ev(Kind.EXECUTE, { incident: 2 }),
    ev(Kind.TOOL, { incident: 2, tool: "list_processes" }), // second attempt starts
    ev(Kind.PROPOSE, { incident: 2, command: "kill 43" }),
    ev(Kind.EXECUTE, { incident: 2 }),
    ev(Kind.ESCALATE, { incident: 2, diagnosis: "respawning", next_steps: ["check the supervisor"] }, "Still over the limit after 2 attempts"),
    ev(Kind.NOTIFY, { incident: 2, channel: "email" }, "Operator notified by email"),
    ev(Kind.NOTIFY, { incident: 2, channel: "webhook" }, "Operator notified by webhook"),
  );
  const inc = s.list[0];
  assert.equal(inc.status, Status.ESCALATED);
  assert.equal(inc.attempts.length, 2);
  assert.equal(inc.attempts[0].rejected[0].command, "kill 1");
  assert.equal(inc.attempts[0].outcome, Outcome.PERSISTED);
  assert.equal(inc.attempts[1].outcome, Outcome.PERSISTED);
  assert.deepEqual(inc.escalation!.nextSteps, ["check the supervisor"]);
  assert.equal(inc.escalation!.diagnosis, "respawning");
  assert.deepEqual(inc.notified.map((n) => n.summary), ["Operator notified by email", "Operator notified by webhook"]);
  assert.equal(active(inc), true);
  addEvent(s, ev(Kind.RESOLVE, { incident: 2 }, "CPU 4%"));
  assert.equal(active(inc), false, "an escalation that cleared needs no one");
  assert.deepEqual(progress(inc), { step: 4, failed: true });
  assert.equal(stats(s).rejected, 1);
});

test("operator retry reopens; failed investigation counts as an attempt", () => {
  const s = fold(
    ev(Kind.DETECT, { incident: 3, check: "memory" }),
    ev(Kind.ERROR, { incident: 3, model: "m", input_tokens: 5 }, "Investigation failed: budget"),
    ev(Kind.ESCALATE, { incident: 3 }, "could not decide"),
    ev(Kind.OPERATOR, { incident: 3, action: "retry" }, "Operator asked to retry"),
  );
  const inc = s.list[0];
  assert.equal(inc.status, Status.OPEN);
  assert.equal(inc.attempts[0].error, "Investigation failed: budget");
  assert.equal(inc.operator[0].action, "retry");
  assert.equal(stats(s).tokens, 5);
});

test("progress while investigating and for a command failure", () => {
  const s = fold(ev(Kind.DETECT, { incident: 4 }), ev(Kind.TOOL, { incident: 4, tool: "load" }));
  assert.deepEqual(progress(s.list[0]), { step: 1, failed: false });
  addEvent(s, ev(Kind.PROPOSE, { incident: 4, command: "kill 9" }));
  addEvent(s, ev(Kind.ERROR, { incident: 4, command: "kill 9" }, "Command failed: no such process"));
  assert.equal(s.list[0].attempts[0].runError, "Command failed: no such process");
  assert.deepEqual(progress(s.list[0]), { step: 2, failed: true });
});

test("events arriving for several incidents keep them apart and ordered", () => {
  const s = fold(ev(Kind.DETECT, { incident: 6 }), ev(Kind.DETECT, { incident: 5 }), ev(Kind.RESOLVE, { incident: 5 }));
  assert.deepEqual(s.list.map((i) => i.id), [5, 6]);
  assert.equal(s.byId.get(5)!.status, Status.RESOLVED);
});

test("prune drops old finished incidents but keeps open ones", () => {
  const s = fold(
    ev(Kind.DETECT, { incident: 7 }, "", "2026-10-03T10:00:00Z"),
    ev(Kind.RESOLVE, { incident: 7 }, "", "2026-10-03T10:01:00Z"),
    ev(Kind.DETECT, { incident: 8 }, "", "2026-10-03T10:00:00Z"),
    ev(Kind.DETECT, { incident: 9 }, "", "2026-10-03T11:30:00Z"),
    ev(Kind.RESOLVE, { incident: 9 }, "", "2026-10-03T11:31:00Z"),
  );
  pruneIncidents(s, new Date("2026-10-03T11:00:00Z"));
  assert.deepEqual(s.list.map((i) => i.id), [8, 9]);
  assert.equal(s.byId.has(7), false);
});

test("foldIncident builds one incident from history", () => {
  const inc = foldIncident([ev(Kind.DETECT, { incident: 10, check: "oom" }), ev(Kind.RESOLVE, { incident: 10 })])!;
  assert.equal(inc.id, 10);
  assert.equal(inc.status, Status.RESOLVED);
  assert.equal(foldIncident([]), null);
});

test("repairTree lays out the generate-and-verify loop", () => {
  const t = (s: number) => `2026-10-03T12:00:${String(s).padStart(2, "0")}Z`;
  const fail = [{ rule: "No shell syntax", passed: true }, { rule: "An existing regular file", passed: false, why: "not a regular file" }];
  const pass = [{ rule: "No shell syntax", passed: true }, { rule: "An existing regular file", passed: true }];
  const s = fold(
    ev(Kind.DETECT, { incident: 7, check: "disk" }, "Disk 95%", t(0)),
    ev(Kind.TOOL, { incident: 7, tool: "filesystems", args: "{}" }, "", t(1)),
    ev(Kind.REJECT, { incident: 7, command: "rm /var/lib/app", reason: "not a regular file", checks: fail }, "", t(2)),
    ev(Kind.TOOL, { incident: 7, tool: "largest_files", args: "{}", error: "timeout" }, "", t(3)),
    ev(Kind.PROPOSE, { incident: 7, model: "m", command: "truncate -s 0 /var/log/app.log", checks: pass }, "Runaway log", t(4)),
    ev(Kind.EXECUTE, { incident: 7, command: "truncate -s 0 /var/log/app.log" }, "", t(5)),
    ev(Kind.TOOL, { incident: 7, tool: "list_processes", args: "{}" }, "", t(6)), // a second attempt, still investigating
  );
  const rows = repairTree(s.byId.get(7)!);
  assert.equal(rows.length, 2);
  assert.deepEqual(rows[0].nodes.map((n) => [n.kind, n.label, n.passed]), [
    ["probe", "filesystems", true],
    ["candidate", "rm /var/lib/app", false],
    ["probe", "largest_files", false],
    ["candidate", "truncate -s 0 /var/log/app.log", true],
    ["run", "Run", true],
    ["check", "Still over", false], // the next attempt began, so the first didn't fix it
  ]);
  assert.deepEqual(rows[0].nodes[1].checks, fail);
  assert.equal(rows[1].live, true);
  assert.deepEqual(rows[1].nodes.map((n) => n.label), ["list_processes"]);
});

test("repairTree marks a decision whose checklist failed, and escalations", () => {
  const s = fold(
    ev(Kind.DETECT, { incident: 8 }),
    ev(Kind.PROPOSE, { incident: 8, model: "m", command: "kill 42", checks: [{ rule: "Not FieldMedic or a protected process", passed: false }] }),
    ev(Kind.DETECT, { incident: 9 }),
    ev(Kind.PROPOSE, { incident: 9, model: "m", reason: "unclear" }),
  );
  assert.equal(repairTree(s.byId.get(8)!)[0].nodes[0].passed, false);
  assert.deepEqual(repairTree(s.byId.get(9)!)[0].nodes.map((n) => n.kind), ["escalate"]);
});

const alertNode = { kind: "alert", label: "Disk alert", passed: false };
const step = (kind: string, label: string, passed = true) => ({ kind, label, passed });

test("a second opinion stays in the same attempt and its tokens count", () => {
  const s = fold(
    ev(Kind.DETECT, { incident: 1, check: "cpu" }, "CPU 99%"),
    ev(Kind.TOOL, { incident: 1, tool: "list_processes" }, "tool", "2026-10-03T12:00:01Z"),
    ev(Kind.REVIEW, { incident: 1, model: "fast", command: "kill 7", risk: "high", input_tokens: 100, output_tokens: 10 }, "Asked strong for a second opinion: high risk", "2026-10-03T12:00:02Z"),
    ev(Kind.TOOL, { incident: 1, tool: "process_tree" }, "tool", "2026-10-03T12:00:03Z"),
    ev(Kind.PROPOSE, { incident: 1, model: "strong", command: "renice -n 10 -p 7", input_tokens: 200, output_tokens: 20 }, "Busy build", "2026-10-03T12:00:04Z"),
  );
  const inc = s.byId.get(1)!;
  assert.equal(inc.attempts.length, 1);
  assert.equal(inc.attempts[0].reviews[0].model, "fast");
  assert.equal(stats(s).tokens, 330);
  const [row] = repairTree(inc);
  assert.deepEqual(row.nodes.map((n) => n.kind), ["probe", "review", "probe", "candidate"]);
  assert.equal(row.nodes[3].label, "renice -n 10 -p 7");
});

test("an investigation waiting on a second opinion is still under way", () => {
  const s = fold(ev(Kind.DETECT, { incident: 1, check: "cpu" }), ev(Kind.REVIEW, { incident: 1, model: "fast" }, "Asked strong for a second opinion: high risk"));
  const inc = s.byId.get(1)!;
  assert.deepEqual(progress(inc), { step: 1, failed: false });
  assert.equal(repairTree(inc).length, 1);
});

test("an incident a restart closed isn't one that cleared on its own", () => {
  const s = fold(ev(Kind.DETECT, { incident: 1 }), ev(Kind.RESOLVE, { incident: 1, restart: true }, "Closed when FieldMedic restarted"));
  assert.equal(s.byId.get(1)!.status, Status.CLOSED);
});

test("layoutTree puts the alert first and joins steps with edges in order", () => {
  const t = layoutTree([{ attempt: 1, live: false, nodes: [step("probe", "filesystems"), step("candidate", "truncate -s 0 /var/log/a.log")] }], alertNode);
  assert.deepEqual(t.nodes.map((n) => [n.node.kind, n.x, n.y]), [
    ["alert", TREE.left, TREE.top],
    ["probe", TREE.left + TREE.w + TREE.gap, TREE.top],
    ["candidate", TREE.left + 2 * (TREE.w + TREE.gap), TREE.top],
  ]);
  assert.deepEqual(t.edges.map((e) => e.bad), [false, false]);
  assert.equal(t.edges[0].d, `M${TREE.left + TREE.w},${TREE.top + TREE.h / 2} H${TREE.left + TREE.w + TREE.gap - 2}`);
  assert.deepEqual(t.labels, [{ x: 8, y: TREE.top + TREE.h / 2 + 4, text: "Attempt 1" }]);
  assert.equal(t.width, TREE.left + 3 * (TREE.w + TREE.gap) - TREE.gap + 4);
  assert.equal(t.height, TREE.top * 2 + TREE.h);
});

test("layoutTree marks the edge after a rejected command and wraps long attempts", () => {
  const nodes = [step("probe", "a"), step("candidate", "kill 1", false), step("probe", "b"), step("probe", "c"), step("candidate", "kill 42"), step("run", "Run")];
  const t = layoutTree([{ attempt: 1, live: false, nodes }, { attempt: 2, live: true, nodes: [step("probe", "d")] }], alertNode);
  // 7 steps in attempt 1: 5 on its first line, 2 on the next; attempt 2 starts a third line.
  assert.deepEqual(t.nodes.map((n) => (n.y - TREE.top) / TREE.rowH), [0, 0, 0, 0, 0, 1, 1, 2]);
  assert.deepEqual(t.nodes.slice(5).map((n) => n.x), [TREE.left, TREE.left + TREE.w + TREE.gap, TREE.left]);
  const bad = t.edges.filter((e) => e.bad);
  assert.equal(bad.length, 1);
  assert.equal(t.edges.indexOf(bad[0]), 2); // into the node after "kill 1"
  assert.ok(bad[0].label, "a rejection is labelled");
  const wrap = t.edges.find((e) => e.d.includes("V"))!;
  assert.equal(t.edges.indexOf(wrap), 4);
  assert.equal(t.edges.length, 6, "no edge between attempts");
  assert.deepEqual(t.labels.map((l) => l.text), ["Attempt 1", "Attempt 2 …"]);
  assert.equal(t.width, TREE.left + 5 * (TREE.w + TREE.gap) - TREE.gap + 4);
  assert.equal(t.height, TREE.top * 2 + 3 * TREE.rowH - (TREE.rowH - TREE.h));
});

test("layoutTree clips long labels", () => {
  const t = layoutTree([{ attempt: 1, live: false, nodes: [step("candidate", "truncate -s 0 /var/log/app/runaway.log"), step("probe", "x", false), step("run", "Run", false)] }], alertNode);
  assert.deepEqual(t.nodes.map((n) => n.text), ["Disk alert", "truncate -s 0 /var/l…", "x", "Run"]);
});

test("anatomy splits a command into action, options and target", () => {
  assert.deepEqual(anatomy("truncate -s 0 /var/log/a.log"), { verb: "truncate", flags: "-s 0", target: "/var/log/a.log" });
  assert.deepEqual(anatomy("kill -9 4321"), { verb: "kill", flags: "-9", target: "4321" });
  assert.deepEqual(anatomy("rm /tmp/x"), { verb: "rm", flags: "", target: "/tmp/x" });
  assert.deepEqual(anatomy("docker restart shop-api"), { verb: "docker restart", flags: "", target: "shop-api" });
  assert.deepEqual(anatomy("reboot"), { verb: "reboot", flags: "", target: "" });
});

test("proofSummary says whether the command was allowed", () => {
  const v = (passed: boolean) => ({ rule: "r", passed });
  assert.match(proofSummary([v(true), v(true)]), /All rules passed/);
  assert.match(proofSummary([v(true), v(false)]), /never ran/);
});
