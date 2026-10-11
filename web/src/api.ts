// Talking to the agent: JSON requests, and the sign-in that changes from the internet need.

import { $, el } from "./dom.ts";

interface Session { needed: boolean; user: string } // user is "" when signed out
const FETCH_TIMEOUT_MS = 5000;
const CSRF = { "X-FieldMedic": "1" };

// HTTPError is a reply getJSON didn't want, with its status.
class HTTPError extends Error {
  status: number;
  constructor(message: string, status: number) {
    super(message);
    this.status = status;
  }
}

const statusOf = (err: unknown) => (err instanceof HTTPError ? err.status : 0);

// getJSON fails on a timeout or an unexpected status, so a hung agent can't stall
// the page. accept lists extra statuses whose JSON body is still wanted.
export async function getJSON<T>(path: string, opts: RequestInit = {}, accept: number[] = []): Promise<T> {
  const ctl = new AbortController();
  const timer = setTimeout(() => ctl.abort(), FETCH_TIMEOUT_MS);
  try {
    const res = await fetch(path, { ...opts, signal: ctl.signal });
    if (!res.ok && !accept.includes(res.status)) {
      throw new HTTPError(`${path}: ${res.status} ${(await res.text()).trim()}`, res.status);
    }
    return res.status === 204 ? (null as T) : await res.json();
  } finally {
    clearTimeout(timer);
  }
}

// post makes a change; from the internet that takes signing in once, then the
// session cookie lasts 30 days.
export async function post(path: string) {
  const send = () => getJSON<null>(path, { method: "POST", headers: CSRF });
  try {
    return await send();
  } catch (err) {
    if (statusOf(err) !== 401 || !(await signIn())) throw err;
    return send();
  }
}

// renderSession shows in the header whether changes need signing in, and if so
// whether this browser is signed in.
export async function renderSession() {
  const box = $("session");
  let s: Session;
  try {
    s = await getJSON<Session>("api/session");
  } catch {
    return;
  }
  box.hidden = !s.needed;
  if (!s.needed) return;
  if (!s.user) {
    const b = el("button", "small", "Sign in");
    b.onclick = async () => { await signIn(); renderSession(); };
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
  menu.append(el("span", "label", "Signed in"), out);
  d.append(summary, menu);
  box.replaceChildren(d);
}

// signIn shows the sign-in card and resolves to whether the user signed in.
function signIn(): Promise<boolean> {
  return new Promise((resolve) => {
    const dlg = el("dialog", "signin");
    const form = el("form");
    const field = (label: string, attrs: { type: string; name: string; autocomplete: string; value?: string }): [HTMLLabelElement, HTMLInputElement] => {
      const input = Object.assign(el("input"), { required: true, ...attrs });
      const wrap = el("label", "field");
      wrap.append(el("span", "label", label), input);
      return [wrap, input];
    };
    const [userField, user] = field("Username", { type: "text", name: "username", autocomplete: "username" });
    const [passField, pass] = field("Password", { type: "password", name: "password", autocomplete: "current-password" });
    const reveal = Object.assign(el("button", "link", "Show"), { type: "button" });
    reveal.onclick = () => {
      pass.type = pass.type === "password" ? "text" : "password";
      reveal.textContent = pass.type === "password" ? "Show" : "Hide";
    };
    passField.querySelector(".label")!.append(" ", reveal);
    const error = el("p", "error");
    error.hidden = true;
    const submit = el("button", "primary wide", "Sign in");
    const cancel = Object.assign(el("button", "link", "Cancel"), { type: "button" });
    const done = (ok: boolean) => { dlg.close(); dlg.remove(); resolve(ok); };
    cancel.onclick = () => done(false);
    dlg.oncancel = () => done(false); // Esc
    dlg.onclick = (e) => { if (e.target === dlg) done(false); }; // the backdrop
    form.onsubmit = async (e) => {
      e.preventDefault();
      submit.disabled = true;
      submit.textContent = "Signing in…";
      try {
        await getJSON("api/login", { method: "POST", headers: { ...CSRF, "Content-Type": "application/json" }, body: JSON.stringify({ user: user.value, password: pass.value }) });
        done(true);
        renderSession();
      } catch (err) {
        error.textContent = statusOf(err) === 401 ? "Wrong username or password." : "Can't reach FieldMedic. Try again.";
        error.hidden = false;
        submit.disabled = false;
        submit.textContent = "Sign in";
        pass.select();
      }
    };
    const brand = el("div", "brand");
    brand.append(Object.assign(el("img"), { src: "icon.svg", alt: "" }), "FieldMedic");
    form.append(brand, el("h2", "", "Sign in"), error, userField, passField, submit, cancel);
    dlg.append(form);
    document.body.append(dlg);
    dlg.showModal();
    user.focus();
  });
}
