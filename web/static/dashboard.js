import { h } from "./dom.js";
import { createChart } from "./chart.js";
import { api, bytes, rate, pct, ago, badge, empty, meter, poll } from "./lib.js";
import { peaksCard } from "./peaks.js";
import { serviceCount } from "./native.js";

// ---- Dashboard: every server at once, with history charts that compare them ------

const RANGES = [["1h", "1 hour"], ["6h", "6 hours"], ["24h", "24 hours"], ["168h", "7 days"]];
const SLOTS = 8; // series colors; a 9th server is never given a made-up color
const STORE_KEY = "gate.dashboard.compare";

// Fields of a /metrics/host point: [time, cpu, memPct, memUsed, swapUsed, load1, netRx, netTx, diskRead, diskWrite, diskPct]
const F = { cpu: 1, mem: 2, netRx: 6, netTx: 7, diskRead: 8, diskWrite: 9, disk: 10 };

const CHARTS = [
  { key: "cpu", title: "CPU", format: pct, fixedMax: 100, value: r => r[F.cpu] },
  { key: "mem", title: "Memory", format: pct, fixedMax: 100, value: r => r[F.mem] },
  { key: "disk", title: "Disk used", format: pct, fixedMax: 100, value: r => r[F.disk] },
  { key: "io", title: "Disk I/O (read + write)", format: rate, value: r => sum(r[F.diskRead], r[F.diskWrite]) },
  { key: "rx", title: "Network in", format: rate, value: r => r[F.netRx] },
  { key: "tx", title: "Network out", format: rate, value: r => r[F.netTx] },
];

const sum = (a, b) => (a == null && b == null ? null : (a || 0) + (b || 0));

function overviewOf(s) {
  const v = s.status?.overview;
  if (!v) return null;
  if (typeof v === "object") return v;
  try { return JSON.parse(v); } catch { return null; }
}

const isOnline = s => s.local || s.status.online;

function stateBadge(s) {
  if (s.local) return badge("good", "Core");
  if (s.status.online) return badge("good", "Online");
  if (s.status.paired) return badge("critical", "Offline");
  return badge("warning", "Not linked");
}

function segmented(options, value, onChange) {
  const el = h("div", { class: "seg", role: "group", "aria-label": "History range" });
  const render = v => el.replaceChildren(...options.map(([k, label]) =>
    h("button", { type: "button", "aria-pressed": String(k === v), onclick: () => { render(k); onChange(k); } }, label)));
  render(value);
  return el;
}

function tile(label, value, unit, foot, bar) {
  return h("div", { class: "card tile" }, h("div", { class: "tile-label" }, label),
    h("div", { class: "tile-value" }, value, unit ? h("small", {}, unit) : null), bar || null,
    foot ? h("div", { class: "tile-foot" }, foot) : null);
}

// Line up the histories of several servers on one time axis: samples land in
// buckets of the typical sample gap (5 minutes past the first hour), averaged.
function align(histories, range) {
  let bucket = 300;
  if (range === "1h") {
    const gaps = [];
    for (const pts of histories) if (pts) for (let i = 1; i < pts.length; i++) gaps.push(pts[i][0] - pts[i - 1][0]);
    gaps.sort((a, b) => a - b);
    bucket = Math.max(5, gaps[Math.floor(gaps.length / 2)] || 15);
  }
  const keys = new Set();
  const maps = histories.map(pts => {
    const m = new Map();
    for (const p of pts || []) {
      const k = Math.round(p[0] / bucket) * bucket;
      let acc = m.get(k);
      if (!acc) { acc = { s: [], n: [] }; m.set(k, acc); keys.add(k); }
      for (let i = 1; i < p.length; i++) {
        if (p[i] == null) continue;
        acc.s[i] = (acc.s[i] || 0) + p[i];
        acc.n[i] = (acc.n[i] || 0) + 1;
      }
    }
    return m;
  });
  const times = [...keys].sort((a, b) => a - b);
  const rows = maps.map(m => times.map(t => {
    const acc = m.get(t);
    if (!acc) return null;
    const r = [t];
    for (let i = 1; i < acc.s.length; i++) r[i] = acc.n[i] ? acc.s[i] / acc.n[i] : null;
    return r;
  }));
  return { times, rows };
}

export function dashboard(root, app) {
  let range = "1h", list = [], sortKey = "name", sortDir = 1;
  // Server id -> color slot. A server keeps its slot while it is selected, so
  // turning another one off never repaints it.
  let slots = loadSlots(), chosen = slots !== null;
  slots = slots || {};
  let charts = [], chartKey = null;

  const alertsBox = h("div", { class: "stack" });
  const tiles = h("div", { class: "grid grid-4" });
  const tableBody = h("tbody", {});
  const thead = h("thead", {});
  const picker = h("div", { class: "picker", role: "group", "aria-label": "Servers to compare" });
  const pickerNote = h("span", { class: "muted small" });
  const chartGrid = h("div", { class: "grid grid-charts" });
  const chartsEmpty = h("div", { class: "card", hidden: true });
  const rangeSeg = segmented(RANGES, range, v => { range = v; loadCharts(); });
  const peaks = peaksCard(() => list, isOnline);

  root.append(h("div", { class: "page" },
    h("div", { class: "page-head" }, h("h1", {}, "Dashboard"), h("span", { class: "sub" }, "Every server's resources, side by side")),
    alertsBox, tiles,
    h("div", { class: "card" },
      h("div", { class: "card-head" }, h("h2", {}, "Right now"), h("span", { class: "sub small" }, "Select a column heading to sort")),
      h("div", { class: "table-wrap" }, h("table", { class: "compare" }, thead, tableBody))),
    app.native ? null : peaks.el,
    h("div", { class: "card-head", style: "margin: 8px 0 0" }, h("h2", {}, "Compare over time"), h("span", { class: "spacer" }), rangeSeg),
    h("div", { class: "row" }, picker, pickerNote),
    chartsEmpty, chartGrid));

  // ---- servers snapshot ----------------------------------------------------------

  async function load() {
    const r = await api.get("/api/servers");
    list = r.servers;
    reconcileSlots();
    renderAlerts();
    renderTiles();
    renderTable();
    renderPicker();
    if (chartKey !== selectionKey()) loadCharts();
    const pk = list.map(s => `${s.id}:${isOnline(s)}`).join(",");
    if (!app.native && pk !== peaksKey) { peaksKey = pk; peaks.refresh(); }
  }
  let peaksKey = null;

  function reconcileSlots() {
    const ids = new Set(list.map(s => s.id));
    for (const id of Object.keys(slots)) if (!ids.has(id)) delete slots[id];
    // Until the user picks, compare the first online servers that fit.
    if (!chosen) {
      for (const s of list) {
        if (!isOnline(s) || slots[s.id]) continue;
        const free = freeSlot();
        if (!free) break;
        slots[s.id] = free;
      }
    }
  }

  function freeSlot() {
    const used = new Set(Object.values(slots));
    for (let i = 1; i <= SLOTS; i++) if (!used.has(i)) return i;
    return 0;
  }

  function renderAlerts() {
    const items = [];
    for (const s of list) {
      const o = overviewOf(s);
      for (const a of o?.alerts || []) items.push(h("p", {}, h("a", { href: `#/${encodeURIComponent(s.id)}/alerts` }, s.name), `: ${a.message}`, h("span", { class: "muted" }, ` · since ${ago(a.since)}`)));
    }
    const down = list.filter(s => !isOnline(s));
    alertsBox.replaceChildren(
      items.length ? h("div", { class: "callout critical" }, h("h3", {}, `${items.length} active alert${items.length > 1 ? "s" : ""}`), items) : "",
      down.length ? h("div", { class: "callout warning" }, h("h3", {}, `${down.length} server${down.length > 1 ? "s" : ""} not reporting`),
        down.map(s => h("p", {}, s.name, h("span", { class: "muted" }, s.status.lastSeen ? ` · last seen ${ago(s.status.lastSeen)}` : s.status.paired ? "" : " · waiting for the agent"))),
        h("a", { href: "#/servers" }, "Open Servers")) : "");
  }

  function renderTiles() {
    const up = list.filter(isOnline).map(s => ({ s, o: overviewOf(s) })).filter(x => x.o);
    let cores = 0, cpuW = 0, memU = 0, memT = 0, diskU = 0, diskT = 0, rx = 0, tx = 0, run = 0, tot = 0, unhealthy = 0, alerts = 0;
    let busiest = null;
    for (const { s, o } of up) {
      const x = o.host, n = x.cpus || 1;
      cores += n; cpuW += (x.cpu || 0) * n;
      memU += x.memUsed || 0; memT += x.memTotal || 0;
      if (x.diskTotal) { diskU += x.diskUsed || 0; diskT += x.diskTotal; }
      rx += x.netRx || 0; tx += x.netTx || 0;
      if (app.native) { const c = serviceCount(o); run += c?.active || 0; tot += c?.total || 0; }
      else { run += o.containers?.running || 0; tot += o.containers?.total || 0; unhealthy += o.containers?.unhealthy || 0; }
      alerts += o.alerts?.length || 0;
      if (!busiest || x.cpu > busiest.cpu) busiest = { name: s.name, cpu: x.cpu };
    }
    const online = list.filter(isOnline).length;
    const cpu = cores ? cpuW / cores : null;
    const memPct = memT ? (memU / memT) * 100 : null;
    const diskPct = diskT ? (diskU / diskT) * 100 : null;
    tiles.replaceChildren(
      tile("Servers", String(online), `of ${list.length} online`, online === list.length ? "All reporting" : `${list.length - online} not reporting`),
      tile("CPU, all servers", pct(cpu), null, `${cores} cores${busiest && up.length > 1 ? ` · busiest ${busiest.name} ${pct(busiest.cpu)}` : ""}`, cpu != null ? meter(cpu) : null),
      tile("Memory, all servers", bytes(memU), `of ${bytes(memT)}`, memPct != null ? `${pct(memPct)} used` : null, memPct != null ? meter(memPct) : null),
      tile("Disk, all servers", diskT ? bytes(diskU) : "–", diskT ? `of ${bytes(diskT)}` : null, diskPct != null ? `${pct(diskPct)} used` : "No disk data", diskPct != null ? meter(diskPct, 75, 85) : null),
      tile("Network, all servers", rate(rx), "in", `${rate(tx)} out`),
      tile(app.native ? "Required services" : "Containers", String(run), `of ${tot} active`, unhealthy ? `${unhealthy} unhealthy` : `${tot - run} not active`),
      tile("Alerts", String(alerts), null, alerts ? "See the list above" : "Nothing needs attention"),
    );
  }

  // ---- comparison table -------------------------------------------------------------

  const COLS = [
    { key: "name", label: "Server", val: s => s.name.toLowerCase() },
    { key: "state", label: "State" },
    { key: "cpu", label: "CPU", val: (s, o) => o?.host.cpu },
    { key: "mem", label: "Memory", val: (s, o) => o?.host.memPct },
    { key: "disk", label: "Disk", val: (s, o) => o?.host.diskTotal ? o.host.diskPct : null },
    { key: "net", label: "Network", num: true, val: (s, o) => o ? (o.host.netRx || 0) + (o.host.netTx || 0) : null },
    { key: "ctr", label: app.native ? "Services" : "Containers", num: true, val: (s, o) => app.native ? serviceCount(o)?.active : o?.containers?.running },
  ];

  function renderHead() {
    thead.replaceChildren(h("tr", {}, COLS.map(c => {
      if (!c.val) return h("th", {}, c.label);
      const on = c.key === sortKey;
      const btn = h("button", { type: "button", class: on ? "on" : null, onclick: () => {
        if (sortKey === c.key) sortDir = -sortDir;
        else { sortKey = c.key; sortDir = c.key === "name" ? 1 : -1; }
        renderTable();
      } }, c.label, on ? (sortDir > 0 ? " ↑" : " ↓") : "");
      return h("th", { class: c.num ? "num" : null, "aria-sort": on ? (sortDir > 0 ? "ascending" : "descending") : null }, btn);
    })));
  }

  function renderTable() {
    renderHead();
    const col = COLS.find(c => c.key === sortKey);
    const rows = list.map(s => ({ s, o: isOnline(s) ? overviewOf(s) : null }));
    rows.sort((a, b) => {
      const va = col.val(a.s, a.o), vb = col.val(b.s, b.o);
      if (va == null && vb == null) return 0;
      if (va == null) return 1; // servers with no data sink to the bottom either way
      if (vb == null) return -1;
      return (va < vb ? -1 : va > vb ? 1 : 0) * sortDir;
    });
    const bar = (v, text, warn, crit) => v == null
      ? h("td", { class: "bar muted" }, "–")
      : h("td", { class: "bar" }, h("div", { class: "bar-val" }, h("span", {}, pct(v)), text ? h("span", {}, text) : null), meter(v, warn, crit));
    tableBody.replaceChildren(...rows.map(({ s, o }) => {
      const x = o?.host;
      const slot = slots[s.id];
      return h("tr", { class: o ? null : "off" },
        h("td", {}, h("a", { class: "cell-main", href: `#/${encodeURIComponent(s.id)}/overview` },
          h("span", { class: "swatch" + (slot ? " s" + slot : ""), title: slot ? "Shown in the charts below in this color" : "Not in the charts below" }), s.name),
          h("div", { class: "cell-sub" }, s.local ? "core" : `${s.address}`, x?.cpus ? ` · ${x.cpus} cores` : "")),
        h("td", {}, stateBadge(s)),
        bar(x?.cpu, x ? `load ${x.load1.toFixed(2)}` : null),
        bar(x?.memPct, x ? `${bytes(x.memUsed, true)} / ${bytes(x.memTotal, true)}` : null),
        x?.diskTotal ? bar(x.diskPct, `${bytes(x.diskUsed, true)} / ${bytes(x.diskTotal, true)}`, 75, 85) : bar(null),
        h("td", { class: "num" }, x ? h("div", { class: "stack" }, `↓ ${rate(x.netRx)}`, h("span", { class: "cell-sub" }, `↑ ${rate(x.netTx)}`)) : "–"),
        h("td", { class: "num" }, o ? app.native ? (serviceCount(o) ? `${serviceCount(o).active}/${serviceCount(o).total}` : "–") : `${o.containers.running}/${o.containers.total}` : "–",
          o?.alerts?.length ? h("div", {}, badge("critical", `${o.alerts.length} alert${o.alerts.length > 1 ? "s" : ""}`)) : null));
    }));
  }

  // ---- history charts ---------------------------------------------------------------

  function selected() {
    return list.filter(s => slots[s.id]);
  }
  const selectionKey = () => selected().map(s => `${s.id}:${slots[s.id]}:${s.name}`).join(",");

  function renderPicker() {
    const full = !freeSlot();
    picker.replaceChildren(...list.map(s => {
      const on = !!slots[s.id];
      const off = !isOnline(s);
      return h("button", {
        type: "button", class: "sm", "aria-pressed": String(on),
        disabled: !on && (full || off) ? true : null,
        title: !on && off ? "Not reporting: no history to fetch" : !on && full ? `Up to ${SLOTS} servers at once` : null,
        onclick: () => {
          chosen = true;
          if (on) delete slots[s.id];
          else slots[s.id] = freeSlot();
          saveSlots(slots);
          renderPicker();
          renderTable();
          loadCharts();
        },
      }, h("span", { class: "swatch" + (on ? " s" + slots[s.id] : "") }), s.name, off ? " (offline)" : "");
    }));
    pickerNote.textContent = list.length > SLOTS ? `Up to ${SLOTS} at once` : "";
  }

  function buildCharts(sel) {
    charts.forEach(c => c.chart.destroy());
    charts = CHARTS.map(def => ({
      def,
      chart: createChart({ title: def.title, format: def.format, fixedMax: def.fixedMax, series: sel.map(s => ({ name: s.name, slot: slots[s.id] })) }),
    }));
    chartGrid.replaceChildren(...charts.map(c => h("div", { class: "card" }, c.chart.el)));
  }

  let loadSeq = 0;
  async function loadCharts() {
    const sel = selected();
    const key = selectionKey();
    if (key !== chartKey) { chartKey = key; buildCharts(sel); }
    chartsEmpty.hidden = sel.length > 0;
    chartGrid.hidden = !sel.length;
    if (!sel.length) {
      chartsEmpty.replaceChildren(empty("No servers selected", "Pick servers above to compare their history."));
      return;
    }
    const seq = ++loadSeq;
    chartGrid.classList.add("loading");
    try {
      const res = await Promise.allSettled(sel.map(s => isOnline(s)
        ? api.get(`/api/s/${encodeURIComponent(s.id)}/metrics/host?range=${range}`)
        : Promise.reject(new Error("offline"))));
      if (seq !== loadSeq) return; // a newer load (other range or servers) took over
      const { times, rows } = align(res.map(r => r.status === "fulfilled" ? r.value.points : null), range);
      for (const { def, chart } of charts) {
        const vals = rows.map(rs => rs.map(r => r ? def.value(r) : null));
        chart.update(times, vals, highest(sel, vals, def.format));
      }
    } finally {
      if (seq === loadSeq) chartGrid.classList.remove("loading");
    }
  }

  // "now" text: the server with the highest latest value.
  function highest(sel, vals, format) {
    let best = null;
    vals.forEach((v, i) => {
      for (let j = v.length - 1; j >= 0; j--) {
        if (v[j] == null) continue;
        if (!best || v[j] > best.v) best = { v: v[j], name: sel[i].name };
        break;
      }
    });
    return best && sel.length > 1 ? `highest now: ${best.name} ${format(best.v)}` : best ? `${format(best.v)} now` : "";
  }

  const s1 = poll(load, 15000);
  const s2 = poll(() => list.length ? loadCharts() : null, 30000);
  // Peaks change at most once a sample; a minute keeps them fresh enough. The
  // first load comes from load(), once the server list is in.
  const s3 = poll(() => list.length ? peaks.refresh() : null, 60000);
  return () => { s1(); s2(); s3(); loadSeq++; peaks.destroy(); charts.forEach(c => c.chart.destroy()); };
}

function loadSlots() {
  try {
    const v = JSON.parse(localStorage.getItem(STORE_KEY));
    if (!v || typeof v !== "object") return null;
    const out = {}, used = new Set();
    for (const [id, slot] of Object.entries(v)) {
      if (Number.isInteger(slot) && slot >= 1 && slot <= SLOTS && !used.has(slot)) { out[id] = slot; used.add(slot); }
    }
    return out;
  } catch { return null; }
}

function saveSlots(slots) {
  try { localStorage.setItem(STORE_KEY, JSON.stringify(slots)); } catch { /* private mode */ }
}
