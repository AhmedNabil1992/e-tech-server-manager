// Time-series line chart: 2px lines, an area wash for a single series, one y axis,
// a crosshair tooltip listing every series, keyboard stepping, and a table view.
import { h, svg } from "./dom.js";

const PAD = { top: 8, right: 8, bottom: 20, left: 48 };

function niceStep(max, count) {
  const raw = max / count;
  const mag = 10 ** Math.floor(Math.log10(raw));
  const n = raw / mag;
  return (n <= 1 ? 1 : n <= 2 ? 2 : n <= 2.5 ? 2.5 : n <= 5 ? 5 : 10) * mag;
}

function timeLabel(t, span) {
  const d = new Date(t * 1000);
  if (span > 2 * 86400) return d.toLocaleDateString(undefined, { weekday: "short", day: "numeric" });
  return d.toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit" });
}

function fullTime(t) {
  return new Date(t * 1000).toLocaleString(undefined, { weekday: "short", hour: "2-digit", minute: "2-digit", second: "2-digit" });
}

/**
 * createChart({ title, series: [{ name, slot }], format, fixedMax, ref: {value, label} })
 * slot (1-8) picks the series color, so one entity keeps its color across charts.
 * returns { el, update(times, valuesPerSeries, nowText) }
 */
export function createChart(opt) {
  const multi = opt.series.length > 1;
  const cls = i => "s" + (opt.series[i].slot || i + 1);
  const nowEl = h("span", { class: "now" });
  const tableBtn = h("button", { class: "ghost sm", type: "button", "aria-expanded": "false" }, "Table");
  const legend = multi
    ? h("div", { class: opt.series.length > 2 ? "legend wide" : "legend" }, opt.series.map((s, i) => h("span", {}, h("i", { class: cls(i) }), s.name)))
    : null;
  const plot = h("div", { class: "plot", tabindex: "0", role: "img" });
  const tip = h("div", { class: "tip", hidden: true });
  const tableBox = h("div", { class: "chart-table", hidden: true });
  const el = h("div", { class: "chart" },
    h("div", { class: "chart-head" }, h("h3", {}, opt.title), nowEl, h("span", { class: "spacer" }), legend, tableBtn),
    plot, tip, tableBox);

  let times = [], vals = [], cursor = -1, geo = null;

  tableBtn.addEventListener("click", () => {
    const open = tableBox.hidden;
    tableBox.hidden = !open;
    tableBtn.setAttribute("aria-expanded", String(open));
    if (open) renderTable();
  });

  function renderTable() {
    const rows = [];
    for (let i = times.length - 1; i >= 0 && rows.length < 500; i--) {
      rows.push(h("tr", {}, h("td", {}, fullTime(times[i])),
        vals.map(v => h("td", { class: "num" }, v[i] == null ? "–" : opt.format(v[i])))));
    }
    tableBox.replaceChildren(h("table", {},
      h("thead", {}, h("tr", {}, h("th", {}, "Time"), opt.series.map(s => h("th", { class: "num" }, s.name)))),
      h("tbody", {}, rows)));
  }

  function draw() {
    const W = plot.clientWidth, H = plot.clientHeight;
    if (!W) return;
    const iw = W - PAD.left - PAD.right, ih = H - PAD.top - PAD.bottom;
    const root = svg("svg", { viewBox: `0 0 ${W} ${H}`, "aria-hidden": "true" });
    plot.replaceChildren(root);
    if (times.length < 2) {
      root.append(svg("text", { class: "nodata", x: W / 2, y: H / 2, "text-anchor": "middle" }, "Collecting data…"));
      geo = null;
      return;
    }
    let max = opt.fixedMax || 0;
    if (!opt.fixedMax) for (const v of vals) for (const x of v) if (x > max) max = x;
    if (opt.ref && opt.ref.value > max) max = opt.ref.value;
    if (max <= 0) max = 1;
    const step = niceStep(max, 4);
    const top = opt.fixedMax || Math.ceil(max / step) * step;
    const t0 = times[0], t1 = times[times.length - 1], span = Math.max(1, t1 - t0);
    const X = t => PAD.left + ((t - t0) / span) * iw;
    const Y = v => PAD.top + ih - (Math.min(v, top) / top) * ih;

    for (let v = 0; v <= top + 1e-9; v += opt.fixedMax ? top / 4 : step) {
      const y = Y(v);
      root.append(svg("line", { class: v === 0 ? "base-line" : "grid-line", x1: PAD.left, x2: W - PAD.right, y1: y, y2: y }));
      root.append(svg("text", { class: "tick", x: PAD.left - 8, y: y + 4, "text-anchor": "end" }, opt.format(v, true)));
    }
    const nx = Math.max(2, Math.floor(iw / 110));
    for (let i = 0; i <= nx; i++) {
      const t = t0 + (span * i) / nx;
      root.append(svg("text", { class: "tick", x: X(t), y: H - 4, "text-anchor": i === 0 ? "start" : i === nx ? "end" : "middle" }, timeLabel(t, span)));
    }
    if (opt.ref) {
      const y = Y(opt.ref.value);
      root.append(svg("line", { class: "ref", x1: PAD.left, x2: W - PAD.right, y1: y, y2: y }));
      root.append(svg("text", { class: "ref-label", x: W - PAD.right, y: y - 4, "text-anchor": "end" }, `${opt.ref.label} ${opt.format(opt.ref.value)}`));
    }
    // Break the line where samples are missing (the gate was down).
    const gaps = [];
    for (let i = 1; i < times.length; i++) gaps.push(times[i] - times[i - 1]);
    const typical = gaps.slice().sort((a, b) => a - b)[Math.floor(gaps.length / 2)] || 1;
    vals.forEach((v, si) => {
      let d = "", area = "", start = -1, prev = -1;
      for (let i = 0; i < times.length; i++) {
        if (v[i] == null) continue;
        const brk = prev < 0 || times[i] - times[prev] > typical * 3;
        const x = X(times[i]).toFixed(1), y = Y(v[i]).toFixed(1);
        if (brk) {
          if (start >= 0 && !multi) area += `L${X(times[prev]).toFixed(1)},${Y(0)}Z`;
          d += `M${x},${y}`;
          if (!multi) area += `M${x},${Y(0)}L${x},${y}`;
          start = i;
        } else {
          d += `L${x},${y}`;
          if (!multi) area += `L${x},${y}`;
        }
        prev = i;
      }
      if (!multi && start >= 0) area += `L${X(times[prev]).toFixed(1)},${Y(0)}Z`;
      if (!multi) root.append(svg("path", { class: "area", d: area }));
      root.append(svg("path", { class: `line ${cls(si)}`, d }));
    });
    geo = { X, Y, W, root };
    if (cursor >= 0) showCursor(cursor);
  }

  function showCursor(i) {
    if (!geo || i < 0 || i >= times.length) return;
    cursor = i;
    geo.root.querySelectorAll(".hover").forEach(n => n.remove());
    const x = geo.X(times[i]);
    geo.root.append(svg("line", { class: "cross hover", x1: x, x2: x, y1: PAD.top, y2: plot.clientHeight - PAD.bottom }));
    vals.forEach((v, si) => {
      if (v[i] != null) geo.root.append(svg("circle", { class: `dot ${cls(si)} hover`, cx: x, cy: geo.Y(v[i]), r: 4 }));
    });
    tip.replaceChildren(h("div", { class: "t" }, fullTime(times[i])),
      ...vals.map((v, si) => h("div", { class: "r" }, h("i", { class: cls(si) }),
        h("b", {}, v[i] == null ? "–" : opt.format(v[i])), h("span", { class: "n" }, opt.series[si].name))));
    tip.hidden = false;
    const tw = tip.offsetWidth;
    const left = x + 14 + tw > geo.W ? x - 14 - tw : x + 14;
    tip.style.left = Math.max(0, left) + "px";
    tip.style.top = (plot.offsetTop + 8) + "px";
  }

  function hideCursor() {
    cursor = -1;
    tip.hidden = true;
    if (geo) geo.root.querySelectorAll(".hover").forEach(n => n.remove());
  }

  function nearest(clientX) {
    const r = plot.getBoundingClientRect();
    const px = clientX - r.left;
    let best = 0, bd = Infinity;
    for (let i = 0; i < times.length; i++) {
      const d = Math.abs(geo.X(times[i]) - px);
      if (d < bd) { bd = d; best = i; }
    }
    return best;
  }

  plot.addEventListener("pointermove", e => { if (geo) showCursor(nearest(e.clientX)); });
  plot.addEventListener("pointerleave", hideCursor);
  plot.addEventListener("blur", hideCursor);
  plot.addEventListener("keydown", e => {
    if (!geo) return;
    if (e.key === "ArrowLeft") { showCursor(Math.max(0, (cursor < 0 ? times.length : cursor) - 1)); e.preventDefault(); }
    if (e.key === "ArrowRight") { showCursor(Math.min(times.length - 1, cursor + 1)); e.preventDefault(); }
    if (e.key === "Escape") hideCursor();
  });

  const ro = new ResizeObserver(() => draw());
  ro.observe(plot);

  return {
    el,
    update(t, v, nowText) {
      times = t; vals = v;
      if (cursor >= times.length) cursor = -1;
      nowEl.textContent = nowText || "";
      plot.setAttribute("aria-label", `${opt.title}${nowText ? ": " + nowText : ""}. Use the arrow keys to read values, or open the table.`);
      draw();
      if (!tableBox.hidden) renderTable();
    },
    destroy() { ro.disconnect(); },
  };
}
