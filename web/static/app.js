let last = 0, count = 0;
const $ = (id) => document.getElementById(id);
const fmtTime = (t) => new Date(t).toLocaleTimeString();

function row(e) {
  const tr = document.createElement("tr");
  const data = e.data ? Object.entries(e.data).map(([k, v]) => `${k}=${typeof v === "object" ? JSON.stringify(v) : v}`).join("  ") : "";
  for (const [cls, text] of [["time", fmtTime(e.time)], ["kind k-" + e.kind, e.kind], ["", e.summary], ["data", data]]) {
    const td = document.createElement("td");
    td.className = cls;
    td.textContent = text;
    tr.appendChild(td);
  }
  return tr;
}

const history = {};

// One tile per check. Checks reporting used_pct also get a bar and a trend line.
function tile(name) {
  let t = $("check-" + name);
  if (!t) {
    t = document.createElement("div");
    t.className = "tile";
    t.id = "check-" + name;
    t.innerHTML = '<span class="muted"></span><b></b><div class="bar"><i></i></div><svg viewBox="0 0 60 20" preserveAspectRatio="none"><polyline/></svg>';
    t.querySelector("span").textContent = name;
    $("tiles").appendChild(t);
  }
  return t;
}

function observe(e) {
  const t = tile(e.data.check), pct = e.data.used_pct;
  t.querySelector("b").textContent = e.summary;
  t.classList.remove("hot");
  if (typeof pct !== "number") return;
  const h = (history[e.data.check] ??= []);
  h.push(pct);
  if (h.length > 60) h.shift();
  t.classList.add("pct");
  t.querySelector("i").style.width = pct + "%";
  t.querySelector("polyline").setAttribute("points", h.map((v, i) => `${i + 60 - h.length},${20 - v / 5}`).join(" "));
}

async function loadFaults() {
  const res = await fetch("api/faults");
  if (!res.ok) return;
  const list = await res.json();
  $("faults").replaceChildren(...list.map((f) => {
    const div = document.createElement("div");
    div.className = "fault" + (f.active ? " active" : "");
    div.innerHTML = "<b></b><span></span><button></button>";
    div.querySelector("b").textContent = f.name;
    div.querySelector("span").textContent = f.description;
    const btn = div.querySelector("button");
    btn.textContent = f.active ? "Recover" : "Inject";
    btn.onclick = async () => {
      btn.disabled = true;
      const r = await fetch(`api/faults/${f.name}/${f.active ? "stop" : "start"}`, { method: "POST", headers: { "X-FieldMedic": "1" } });
      if (!r.ok) alert(await r.text());
      await loadFaults();
      poll();
    };
    return div;
  }));
}

async function poll() {
  try {
    const h = await fetch("healthz").then((r) => r.json());
    $("health").textContent = h.status;
    $("health").className = "pill " + (h.status === "ok" ? "ok" : "bad");
    $("version").textContent = h.version;
    $("tick").textContent = fmtTime(h.last_tick);

    const events = await fetch("api/events?since=" + last).then((r) => r.json());
    for (const e of events) {
      $("feed").prepend(row(e));
      if (e.kind === "observe" && e.data?.check) observe(e);
      if (e.kind === "alert") tile(e.data.check).classList.add("hot");
      last = e.id;
    }
    count += events.length;
    $("count").textContent = count;
  } catch {
    $("health").textContent = "unreachable";
    $("health").className = "pill bad";
  }
}
poll();
loadFaults();
setInterval(poll, 2000);
setInterval(loadFaults, 5000);
