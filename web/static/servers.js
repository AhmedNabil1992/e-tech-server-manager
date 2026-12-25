import { h, icon } from "./dom.js";
import { api, bytes, pct, ago, toast, fail, busy, confirmDialog, drawer, badge, empty, field, meter, poll } from "./lib.js";

// ---- Servers: the core's own server and every agent it controls ----------------

function stateBadge(s) {
  if (s.local) return badge("good", "Core");
  if (s.status.online) return badge("good", "Online");
  if (s.status.paired) return badge("critical", "Offline");
  return badge("warning", "Waiting for the agent");
}

export function servers(root, app) {
  const body = h("div", {});
  const add = h("button", { class: "primary", type: "button", onclick: () => editServer(null, load) }, icon("plus"), "Add server");
  root.append(h("div", { class: "page" },
    h("div", { class: "page-head" }, h("h1", {}, "Servers"), h("span", { class: "sub" }, "This core and every server it controls"), h("span", { class: "spacer" }), add),
    body));

  async function load() {
    const r = await api.get("/api/servers");
    render(r.servers, r.version);
    app.refreshServers();
  }

  function render(list, coreVersion) {
    const rows = list.map(s => {
      const o = s.status.overview ? safeParse(s.status.overview) : null;
      const x = o?.host;
      const open = h("a", { href: `#/${encodeURIComponent(s.id)}/overview`, class: "cell-main" }, s.name);
      const act = (text, fn, cls) => h("button", { class: "ghost sm " + (cls || ""), type: "button", "aria-label": `${text} ${s.name}`, onclick: e => busy(e.currentTarget, fn) }, text);
      const versionWarn = !s.local && s.status.version && coreVersion && s.status.version !== coreVersion;
      return h("tr", {},
        h("td", {}, open, h("div", { class: "cell-sub" },
          s.local ? "where this panel runs" : `${s.address}:${s.port}`,
          s.status.hostname && s.status.hostname !== s.name ? ` · ${s.status.hostname}` : "")),
        h("td", {}, stateBadge(s),
          !s.local && !s.status.online && s.status.error ? h("div", { class: "error-text" }, s.status.error) : null,
          !s.local && s.status.lastSeen && !s.status.online ? h("div", { class: "cell-sub" }, `last seen ${ago(s.status.lastSeen)}`) : null),
        h("td", { class: "num" }, x ? meterCell(x.cpu, pct(x.cpu)) : "–"),
        h("td", { class: "num" }, x ? meterCell(x.memPct, `${bytes(x.memUsed, true)} / ${bytes(x.memTotal, true)}`) : "–"),
        h("td", { class: "num" }, x && x.diskTotal ? meterCell(x.diskPct, pct(x.diskPct), 75, 85) : "–"),
        h("td", {}, o ? `${o.containers.running}/${o.containers.total}` : "–",
          o?.alerts?.length ? h("div", {}, badge("critical", `${o.alerts.length} alert${o.alerts.length > 1 ? "s" : ""}`)) : null),
        h("td", {}, s.status.version || "–", versionWarn ? h("div", { class: "cell-sub" }, `core is ${coreVersion}`) : null),
        h("td", {}, h("div", { class: "actions" },
          h("button", { class: "ghost sm", type: "button", onclick: () => { location.hash = `#/${encodeURIComponent(s.id)}/overview`; } }, "Open"),
          s.local ? null : act("Install command", () => showToken(s, "get")),
          s.local ? null : act("Edit", () => editServer(s, load)),
          s.local ? null : act("New token", () => newToken(s)),
          s.local ? null : act("Remove", () => remove(s), "danger"))));
    });
    const table = h("div", { class: "card table-wrap" }, h("table", {},
      h("thead", {}, h("tr", {}, h("th", {}, "Server"), h("th", {}, "State"), h("th", { class: "num" }, "CPU"), h("th", { class: "num" }, "Memory"),
        h("th", { class: "num" }, "Disk"), h("th", {}, "Containers"), h("th", {}, "Version"), h("th", {}, h("span", { hidden: true }, "Actions")))),
      h("tbody", {}, rows)));
    body.replaceChildren(table, list.length === 1 ? h("div", { class: "card" }, empty("No other servers yet",
      "Add a server here to get its token and install command. Run that command on the server: it installs mg-server-gate-agent, which only lets this core in.", add.cloneNode(true))) : "");
    body.querySelector(".empty button")?.addEventListener("click", () => editServer(null, load));
  }

  async function newToken(s) {
    if (!await confirmDialog({ title: `New token for ${s.name}?`, body: "The current token stops working at once, and the agent goes offline until you set it up again with the new token (or paste the new token into GATE_AGENT_TOKEN in its .env and run docker compose up -d).", confirm: "Make a new token", danger: true })) return;
    await showToken(s, "new");
    load();
  }

  async function remove(s) {
    if (!await confirmDialog({ title: `Remove ${s.name}?`, body: "This core stops controlling it. The agent keeps running on that server but nothing can use it: stop it there with docker compose down.", confirm: "Remove server", danger: true })) return;
    try { await api.del(`/api/servers/${encodeURIComponent(s.id)}`); toast(`${s.name} removed`); } catch (e) { fail(e); }
    load();
  }

  return poll(load, 15000);
}

function safeParse(v) {
  if (typeof v === "object") return v;
  try { return JSON.parse(v); } catch { return null; }
}

function meterCell(v, text, warn, crit) {
  const m = meter(v, warn, crit);
  m.style.marginTop = "4px";
  return h("div", { class: "stack" }, text, m);
}

function copyButton(getText, label = "Copy") {
  const b = h("button", { class: "sm", type: "button" }, icon("copy"), label);
  b.addEventListener("click", async () => {
    try { await navigator.clipboard.writeText(getText()); toast("Copied"); }
    catch { toast("Your browser blocked copying: select the text and copy it by hand", "error"); }
  });
  return b;
}

// showToken shows (mode "get") or replaces (mode "new") a server's token, with the
// command that installs the agent.
async function showToken(s, mode) {
  let t;
  try {
    t = mode === "new" ? await api.post(`/api/servers/${encodeURIComponent(s.id)}/token`) : await api.get(`/api/servers/${encodeURIComponent(s.id)}/token`);
  } catch (e) { fail(e); return; }
  installDrawer(t, mode === "new" ? `New token for ${t.name}` : `Install the agent on ${t.name}`);
}

function installDrawer(t, title) {
  const allowIn = h("input", { type: "text", value: t.allow, spellcheck: "false" });
  const cmd = h("pre", { class: "out cmd", tabindex: "0", "aria-label": "Install command" });
  const tok = h("pre", { class: "out cmd", tabindex: "0", "aria-label": "Token" }, t.token);
  const build = () => t.command.replace(`-allow '${t.allow}'`, `-allow '${allowIn.value.trim().replace(/'/g, "")}'`);
  const sync = () => { cmd.textContent = build(); };
  allowIn.addEventListener("input", sync);
  sync();
  drawer(title,
    h("ol", { class: "stack steps" },
      h("li", {}, h("strong", {}, "Allow only this core. "),
        "The agent drops every connection that does not come from these addresses. This is filled in with this core's public IP, the address it connects from. Several are comma separated. Avoid a domain: one behind a proxy such as Cloudflare resolves to the proxy's addresses, and the agent then refuses the core."),
      field("This core's public IP", allowIn),
      h("li", {}, h("strong", {}, "On the new server, "), `with Docker installed, run:`),
      cmd, h("div", { class: "row" }, copyButton(build, "Copy command")),
      h("li", {}, h("strong", {}, `Open port ${t.port} `), "in that server's cloud firewall or security group, for this core's IP only. Ports 80 and 443 too if it will serve websites."),
      h("li", {}, "Within about 15 seconds the server shows as ", h("strong", {}, "Online"), " here.")),
    h("details", {}, h("summary", {}, "Only the token"),
      h("div", { class: "stack" }, h("p", { class: "muted small" }, "For an agent that is already installed: put it in GATE_AGENT_TOKEN in its .env, then run docker compose up -d."), tok,
        h("div", { class: "row" }, copyButton(() => t.token, "Copy token")))),
    h("div", { class: "callout warning" }, h("p", {}, "The token lets a server join as this server. Treat it like a password: anyone who has it and can answer on the address above could pretend to be it.")));
}

function editServer(s, done) {
  const isNew = !s;
  const name = h("input", { type: "text", required: true, maxlength: "64", value: s?.name || "", placeholder: "web-2" });
  const addr = h("input", { type: "text", required: true, value: s?.address || "", placeholder: "203.0.113.20 or web-2.example.com", spellcheck: "false" });
  const port = h("input", { type: "number", min: "1", max: "65535", required: true, value: String(s?.port || 7443) });
  const err = h("div", { class: "error-text", role: "alert" });
  const save = h("button", { class: "primary", type: "submit" }, isNew ? "Create token" : "Save changes");
  const form = h("form", { class: "form" },
    h("p", { class: "muted" }, isNew
      ? "Tell the core where it will find the new server. Next you get a token and a command to run on that server."
      : "Changing the address or port only changes where this core connects. The agent keeps its token."),
    field("Name", name, "shown in this panel"),
    h("div", { class: "form-row" }, field("Server address", addr, "IP or domain this core connects to"), field("Agent port", port)),
    h("p", { class: "muted small" }, "Any free port except 80 and 443. The agent opens it only for this core."),
    err, h("div", { class: "form-actions" }, h("button", { type: "button", onclick: () => dr.close() }, "Cancel"), save));
  const dr = drawer(isNew ? "Add server" : `Edit ${s.name}`, form);
  name.focus();
  form.addEventListener("submit", async e => {
    e.preventDefault(); err.textContent = "";
    const payload = { name: name.value.trim(), address: addr.value.trim(), port: Number(port.value) };
    await busy(save, async () => {
      try {
        if (isNew) {
          const t = await api.post("/api/servers", payload);
          dr.close();
          installDrawer(t, `Install the agent on ${t.name}`);
        } else {
          await api.put(`/api/servers/${encodeURIComponent(s.id)}`, payload);
          toast(`${payload.name} saved`);
          dr.close();
        }
        done();
      } catch (ex) { err.textContent = ex.message; }
    });
  });
}
