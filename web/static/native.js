import { h } from "./dom.js";
import { node, badge, poll, duration, bytes, ago } from "./lib.js";

export function serviceCount(o) {
  const units = o?.native?.services;
  if (!units) return null;
  return { active: units.filter(s => s.state === "active").length, total: units.length };
}

export function nativeCards(snapshot) {
  if (!snapshot) return h("div", { class: "callout warning" }, "Native monitoring is not reporting on this server.");
  const ts = Date.parse(snapshot.checkedAt);
  const fresh = Number.isFinite(ts) && ts > 0 && Date.now() - ts < 65000;
  const state = x => badge(!fresh ? "warning" : ["active","healthy"].includes(x) ? "good" : x === "unknown" ? "warning" : "critical", fresh ? x : "Awaiting sample");
  const db = snapshot.database;
  const backup = snapshot.backup;
  const m = db?.metrics || {};
  const n = key => m[key] == null || !fresh ? "–" : Number(m[key]).toLocaleString();
  const metric = (name, value, foot) => h("div", { class: "card tile" },
    h("div", { class: "tile-label" }, name), h("div", { class: "tile-value" }, value),
    foot ? h("div", { class: "tile-foot" }, foot) : null);
  return h("div", { class: "stack" },
    h("div", { class: "card" },
      h("div", { class: "card-head" }, h("h2", {}, "Linux services"), h("span", {class:"sub"}, fresh ? "Sampled " + ago(snapshot.checkedAt) : "Waiting for a fresh sample")),
      snapshot.services.length ? h("div", { class: "table-wrap" }, h("table", {},
        h("thead", {}, h("tr", {}, h("th", {}, "Systemd unit"), h("th", {}, "State"), h("th", {}, "Detail"))),
        h("tbody", {}, snapshot.services.map(s => h("tr", {}, h("td", {}, s.name), h("td", {}, state(s.state)), h("td", {}, fresh ? s.detail || "–" : "–"))))))
        : h("p", {class:"muted"}, "No required services are configured. Set GATE_SERVICES in this host's local configuration.")),
    snapshot.disks?.length ? h("div", {class:"card"},
      h("div", {class:"card-head"}, h("h2", {}, "Additional disk paths")),
      h("div",{class:"table-wrap"},h("table",{}, h("thead",{},h("tr",{},h("th",{},"Path"),h("th",{},"Used"),h("th",{},"Available"),h("th",{},"Full"))),
        h("tbody",{},snapshot.disks.map(d=>h("tr",{},h("td",{},d.path),h("td",{},fresh && d.state==="ok"?bytes(d.used):"–"),h("td",{},fresh && d.state==="ok"?bytes(d.available):"–"),h("td",{},fresh && d.state==="ok"?d.percent.toFixed(1)+"%":state(d.state)))))))) : null,
    h("div", {class:"card"},
      h("div",{class:"card-head"},h("h2",{},"Database backup"),
        !backup ? badge("idle","Not configured") : !fresh ? badge("warning","Awaiting sample")
        : badge(backup.state==="healthy"?"good":["running","first-backup-running"].includes(backup.state)?"warning":"critical", backup.state.replaceAll("-"," "))),
      backup ? h("div",{class:"grid grid-4"},
        metric("Last successful backup",fresh && Date.parse(backup.lastSuccess)>0 ? ago(backup.lastSuccess):"None reported"),
        metric("Last attempt",fresh && Date.parse(backup.lastAttempt)>0 ? ago(backup.lastAttempt):"–"),
        metric("Logical dump size",fresh && backup.bytes ? bytes(backup.bytes):"–"),
        metric("Maximum backup age",duration(backup.maxAgeSeconds)),
        h("p",{class:"muted",style:"grid-column:1/-1"}, "Status is from the local backup worker; it does not prove a successful test restore. No dump is accessible from this panel.")) :
      h("p",{class:"muted"}, "Optional encrypted Restic backup worker. Configure it locally on the database host.")),
    h("div", {class:"card"}, h("div", {class:"card-head"}, h("h2", {}, "MySQL / MariaDB"), db ? state(db.state) : badge("idle", "Not configured")),
      db ? h("div", {class:"stack"},
        fresh && db.version ? h("p", {class:"muted"}, db.version) : null,
        h("div", {class:"grid grid-4"},
          metric("Connections", n("threads_connected"), m.max_connections != null && fresh ? "Max " + n("max_connections") : null),
          metric("Running threads", n("threads_running")),
          metric("Queries", n("questions"), "Since database startup"),
          metric("Slow queries", n("slow_queries"), "Since database startup"),
          metric("Aborted connections", n("aborted_connects")),
          metric("Database uptime", fresh && m.uptime != null ? duration(m.uptime) : "–"),
          metric("Received", fresh && m.bytes_received != null ? bytes(m.bytes_received) : "–"),
          metric("Sent", fresh && m.bytes_sent != null ? bytes(m.bytes_sent) : "–")),
        db.state !== "healthy" ? h("p", {class:"muted"}, "Verify the local client, Unix socket and dedicated monitoring account on the host.") : null)
      : h("p", {class:"muted"}, "Optional: configure a local, least-privilege MySQL/MariaDB monitoring account. No database credentials leave the host.")));
}

export function services(root) {
  const body = h("div", {});
  root.append(h("div", {class:"page"}, h("div", {class:"page-head"}, h("h1", {}, "Services & database")), body));
  return poll(async () => body.replaceChildren(nativeCards(await node.get("/native"))), 15000);
}
