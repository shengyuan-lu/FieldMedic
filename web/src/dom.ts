// Small helpers for building the page and formatting values.

export const $ = (id: string) => document.getElementById(id)!;

export const capitalize = (s?: string) => (s ? s.charAt(0).toUpperCase() + s.slice(1) : "");
export const fmtSeconds = (s?: number | null) => (s == null ? "–" : s.toFixed(1) + "s");
export const fmtTime = (t: string | Date) => new Date(t).toLocaleTimeString([], { hour12: false });
export const fmtDate = (t: string) => new Date(t).toLocaleString([], { hour12: false, month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" });

export function el<K extends keyof HTMLElementTagNameMap>(tag: K, cls?: string, text?: string | number | null): HTMLElementTagNameMap[K] {
  const n = document.createElement(tag);
  if (cls) n.className = cls;
  if (text !== undefined && text !== null) n.textContent = String(text);
  return n;
}

export function link(href: string, text: string, cls = "btn") {
  const a = el("a", cls, text);
  a.href = href;
  return a;
}

// codeBlock shows JSON pretty-printed, and anything else as is.
export function codeBlock(text: string, cls = "") {
  let shown = text;
  try {
    const v = JSON.parse(text);
    if (v && typeof v === "object") shown = JSON.stringify(v, null, 2);
  } catch { /* not JSON */ }
  return el("pre", cls, shown);
}

// splitError separates a readable message from a JSON blob an API error may carry:
// 'model API 400 (code): message' stays text; '...: {"error":...}' moves to a code block.
export function splitError(msg: string) {
  const at = msg.indexOf("{");
  return at < 0 ? { text: msg, json: "" } : { text: msg.slice(0, at).replace(/[:\s]+$/, ""), json: msg.slice(at) };
}
