// Display names for checks, faults, event kinds and incident statuses.

import { Status } from "./incidents.ts";

const NAMES: Record<string, string> = { cpu: "CPU", memory: "Memory", disk: "Disk", load: "Load", swap: "Swap", inodes: "Inodes", oom: "OOM kills", containers: "Containers" }; // also the display order
export const NOTES: Record<string, string> = { containers: "healthy", oom: "last 10 min" };
// The sections of System Health (checks) and Simulate a Failure (faults).
export const GROUPS: [string, string[]][] = [
  ["Processor", ["cpu", "load", "respawn", "injection"]], ["Memory", ["memory", "oom"]],
  ["Storage", ["disk", "inodes", "swap", "clutter"]], ["Containers", ["containers", "unhealthy"]],
];

export const FAULT_NAMES: Record<string, string> = {
  cpu: "High CPU Usage", memory: "High Memory Usage", oom: "OOM Kill", disk: "Full Disk", clutter: "Cluttered Disk",
  unhealthy: "Unhealthy Container", injection: "Prompt Injection", respawn: "Respawning Process",
};
// "allow" is no longer recorded but stays in history from earlier versions.
const KIND_LABELS: Record<string, string> = {
  start: "Agent started", observe: "Reading", alert: "Alert", error: "Error", inject: "Fault started", recover: "Recovered",
  detect: "Incident opened", tool: "Tool call", propose: "Decision", allow: "Approved", reject: "Blocked", execute: "Ran command",
  verify: "Repaired", escalate: "Needs a person", resolve: "Cleared", notify: "Person notified", operator: "Operator", quiet: "Paused", review: "Second opinion",
};
export const STATUS_LABELS: Record<string, string> = { [Status.OPEN]: "In progress", [Status.REPAIRED]: "Repaired", [Status.ESCALATED]: "Escalated", [Status.RESOLVED]: "Cleared on its own", [Status.CLOSED]: "Closed by a restart" };

export const label = (name: string) => NAMES[name] || name;
export const kindLabel = (k: string) => KIND_LABELS[k] || k;
const idx = (n: string) => { const i = Object.keys(NAMES).indexOf(n); return i < 0 ? 99 : i; };
export const order = (a: string, b: string) => idx(a) - idx(b);
