import { h, icon } from "./dom.js";
import { api, ago, toast, fail, busy, confirmDialog, drawer, badge, empty, field, check, poll, streamInto } from "./lib.js";

// ---- Apps: git repositories the gate deploys to servers ----------------------------

const DEFAULT_COMMAND = "docker compose up -d --build --remove-orphans";
const short = c => (c ? c.slice(0, 7) : "");
const slug = s => s.toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "").slice(0, 40) || "app";

function runBadge(t) {
  const l = t.last;
  if (t.missing) return badge("critical", "Server removed");
  if (!l) return t.deployed ? badge("good", `Deployed ${short(t.deployed)}`) : badge("idle", "Not deployed yet");
  switch (l.state) {
    case "starting": return badge("warning", "Starting…");
    case "running": return badge("warning", `Deploying ${short(l.commit) || "…"}`);
    case "succeeded": return badge("good", `Deployed ${short(l.commit)}`);
    case "canceled": return badge("idle", "Canceled");
    default: return badge("critical", "Deploy failed");
  }
}

const running = t => t.last && (t.last.state === "starting" || t.last.state === "running");
const triggerText = { manual: "by hand", webhook: "on push", poll: "new commit found", redeploy: "redeploy" };

function hookURL(a) { return location.origin + a.webhookPath; }

// A webhook address GitHub can never reach: through an SSH tunnel or a private address.
function hookUnreachable() {
  const host = location.hostname;
  return location.protocol !== "https:" || /^(localhost|127\.|10\.|192\.168\.|172\.(1[6-9]|2\d|3[01])\.|\[?::1)/.test(host);
}

function copyButton(getText, label = "Copy") {
  const b = h("button", { class: "sm", type: "button" }, icon("copy"), label);
  b.addEventListener("click", async () => {
    try { await navigator.clipboard.writeText(getText()); toast("Copied"); }
    catch { toast("Your browser blocked copying: select the text and copy it by hand", "error"); }
  });
  return b;
}

export function apps(root, app) {
  const body = h("div", {});
  const add = () => editApp(null, app, a => { load(); showApp(a.id, app, load); });
  root.append(h("div", { class: "page" },
    h("div", { class: "page-head" }, h("h1", {}, "Apps"), h("span", { class: "sub" }, "Deploy from git to your servers"),
      h("span", { class: "spacer" }), h("button", { class: "primary", type: "button", onclick: add }, icon("plus"), "Add app")),
    body));

  let list = [];
  async function load() {
    const r = await api.get("/api/apps");
    list = r.apps;
    render();
  }

  function render() {
    if (!list.length) {
      body.replaceChildren(h("div", { class: "card" }, empty("No apps yet",
        "Add a repository with a docker-compose.yml or a deploy script. The gate checks it out on the servers you choose and runs the deploy command there, by hand or on every push to the branch.",
        h("button", { class: "primary", type: "button", onclick: add }, icon("plus"), "Add app"))));
      return;
    }
    const rows = list.map(a => {
      const auto = a.targets.filter(t => t.auto).length;
      return h("tr", {},
        h("td", {}, h("a", { href: "#/apps", class: "cell-main", onclick: e => { e.preventDefault(); showApp(a.id, app, load); } }, a.name),
          h("div", { class: "cell-sub mono" }, a.repo), h("div", { class: "cell-sub" }, `branch ${a.branch}`, a.head ? ` · at ${short(a.head)}` : "")),
        h("td", {}, a.targets.length ? h("div", { class: "stack" }, a.targets.map(t => h("div", {},
          h("div", { class: "row" }, h("span", {}, t.name), runBadge(t), t.auto ? h("span", { class: "chip" }, "auto") : null,
            t.last?.id && !t.missing ? h("button", { class: "ghost sm", type: "button", "aria-label": `Deploy log of ${a.name} on ${t.name}`,
              onclick: () => runLog(t.server, t.name, t.last.id) }, icon("logs"), "Log") : null),
          t.queued ? h("div", { class: "cell-sub" }, `then ${t.queued === "latest" ? "the latest commit" : short(t.queued)}`) : null,
          t.last?.state === "failed" ? h("div", { class: "error-text" }, t.last.message) : null,
          t.last && !running(t) && t.last.finished ? h("div", { class: "cell-sub" }, `${triggerText[t.last.trigger] || t.last.trigger} · ${ago(t.last.finished)}`) : null)))
          : h("span", { class: "muted" }, "No servers")),
        h("td", {}, auto ? h("div", { class: "stack small" },
          h("div", {}, "Webhook on push"),
          a.poll ? h("div", {}, `Polling every ${a.pollMinutes} min`) : null,
          a.pollError ? h("div", { class: "error-text" }, a.pollError) : null) : h("span", { class: "muted" }, "By hand only")),
        h("td", {}, h("div", { class: "actions" },
          h("button", { class: "ghost sm", type: "button", disabled: a.targets.length ? null : true, "aria-label": `Deploy ${a.name}`,
            onclick: e => busy(e.currentTarget, () => deployNow(a, null, load)) }, "Deploy"),
          h("button", { class: "ghost sm", type: "button", onclick: () => showApp(a.id, app, load) }, "Open"),
          h("button", { class: "ghost sm", type: "button", onclick: () => editApp(a, app, load) }, "Edit"),
          h("button", { class: "ghost sm", type: "button", "aria-label": `Duplicate ${a.name}`,
            onclick: () => editApp(a, app, c => { load(); showApp(c.id, app, load); }, true) }, "Duplicate"),
          h("button", { class: "ghost sm danger", type: "button", onclick: e => busy(e.currentTarget, () => removeApp(a, load)) }, "Delete"))));
    });
    body.replaceChildren(h("div", { class: "card table-wrap" }, h("table", {},
      h("thead", {}, h("tr", {}, h("th", {}, "App"), h("th", {}, "Servers"), h("th", {}, "Deploys automatically"), h("th", {}, h("span", { hidden: true }, "Actions")))),
      h("tbody", {}, rows))));
  }

  return poll(load, 5000);
}

async function deployNow(a, servers, done, commit) {
  const names = (servers ? a.targets.filter(t => servers.includes(t.server)) : a.targets).map(t => t.name).join(", ");
  if (!await confirmDialog({ title: commit ? `Deploy ${short(commit)} of ${a.name}?` : `Deploy ${a.name}?`, confirm: "Deploy",
    body: `${commit ? `Commit ${short(commit)}` : `The newest commit of ${a.branch}`} is checked out in ${a.dir} on ${names}, then the deploy command runs there.` })) return;
  try {
    const r = await api.post(`/api/apps/${encodeURIComponent(a.id)}/deploy`, { servers: servers || [], commit: commit || "" });
    toast(`Deploying ${a.name} to ${r.servers} server${r.servers > 1 ? "s" : ""}`);
    done?.();
    return true;
  } catch (e) { fail(e); }
  done?.();
  return false;
}

// deployAndWatch deploys to one server and opens the live log once the run starts.
async function deployAndWatch(a, t, done, commit) {
  const before = t.last ? { id: t.last.id, started: t.last.started } : null;
  if (await deployNow(a, [t.server], done, commit)) watchNewRun(a.id, t.server, before, t.name);
}

async function removeApp(a, done) {
  if (!await confirmDialog({ title: `Delete ${a.name}?`, danger: true, confirm: "Delete app",
    body: `The gate stops deploying it and forgets its deploy history. Everything already running stays as it is, and ${a.dir} stays on each server: stop it there with docker compose down. Remove the deploy key and the webhook from the repository too.` })) return;
  try { await api.del(`/api/apps/${encodeURIComponent(a.id)}`); toast(`${a.name} deleted`); } catch (e) { fail(e); }
  done();
}

// ---- one app: its servers, setup and history -----------------------------------------

function showApp(id, app, refresh) {
  const statusBox = h("div", { class: "stack" }, h("div", { class: "muted" }, "Loading…"));
  const commitsBox = h("div", { class: "stack" });
  const setupBox = h("div", { class: "stack" });
  const d = drawer("App");
  d.body.append(statusBox, commitsBox, setupBox);
  let a = null, built = false;
  let commits = null, commitsErr = "", commitsHead; // commitsHead: the branch tip they were read at

  async function load() {
    a = await api.get(`/api/apps/${encodeURIComponent(id)}`);
    d.head.textContent = a.name;
    renderStatus();
    if (a.head !== commitsHead) { commitsHead = a.head; loadCommits(); }
    else renderCommits();
    if (!built) { built = true; renderSetup(); }
  }

  async function loadCommits() {
    if (!commits) renderCommits();
    try {
      const r = await api.get(`/api/apps/${encodeURIComponent(id)}/commits`);
      commits = r.commits; commitsErr = r.error || "";
    } catch (e) { commitsErr = e.message; }
    renderCommits();
  }

  // renderCommits lists the branch's newest commits and the servers running each.
  function renderCommits() {
    const head = h("div", { class: "card-head" }, h("h2", {}, "Latest commits"), h("span", { class: "sub" }, `on ${a.branch}`));
    if (!commits) { commitsBox.replaceChildren(head, h("p", { class: "muted" }, "Reading the repository…")); return; }
    if (!commits.length) {
      commitsBox.replaceChildren(head, h("div", { class: "callout warning" }, h("p", {}, commitsErr || "The branch has no commits yet.")));
      return;
    }
    const rows = commits.map(c => {
      const on = a.targets.filter(t => t.deployed === c.id);
      return h("tr", {},
        h("td", { class: "mono", title: c.id }, short(c.id)),
        h("td", {}, h("div", { class: "cell-main" }, c.subject || "(no message)"),
          h("div", { class: "cell-sub" }, [c.author, c.when ? ago(c.when) : ""].filter(Boolean).join(" · ")),
          on.length ? h("div", { class: "row" }, on.map(t => h("span", { class: "chip", title: `Running on ${t.name}` }, t.name))) : null),
        h("td", {}, h("div", { class: "actions" }, a.targets.length
          ? h("button", { class: "ghost sm", type: "button", "aria-label": `Deploy ${short(c.id)} to all servers`,
            onclick: e => busy(e.currentTarget, () => deployNow(a, null, load, c.id)) }, "Deploy") : null)));
    });
    commitsBox.replaceChildren(head,
      h("div", { class: "table-wrap" }, h("table", {}, h("tbody", {}, rows))),
      commitsErr ? h("p", { class: "error-text" }, commitsErr) : null);
  }

  function renderStatus() {
    const rows = a.targets.map(t => {
      const act = (text, fn, cls) => h("button", { class: "ghost sm " + (cls || ""), type: "button", onclick: e => busy(e.currentTarget, fn) }, text);
      return h("tr", {},
        h("td", {}, h("div", { class: "cell-main" }, t.name), h("div", { class: "cell-sub" }, t.auto ? "deploys on every push" : "deploys by hand", t.env?.length ? ` · ${t.env.length} own variable${t.env.length > 1 ? "s" : ""}` : "", t.envFile ? " · own .env" : "")),
        h("td", {}, runBadge(t),
          t.last?.message && t.last.state !== "succeeded" ? h("div", { class: t.last.state === "failed" ? "error-text" : "cell-sub" }, t.last.message) : null,
          t.queued ? h("div", { class: "cell-sub" }, `then ${t.queued === "latest" ? "the latest commit" : short(t.queued)}`) : null,
          t.last ? h("div", { class: "cell-sub" }, `${triggerText[t.last.trigger] || t.last.trigger || ""} · started ${ago(t.last.started)}`) : null,
          t.deployed && t.last?.state !== "succeeded" ? h("div", { class: "cell-sub" }, `running ${short(t.deployed)} since ${ago(t.at)}`) : null),
        h("td", {}, h("div", { class: "actions" },
          t.missing ? null : act("Deploy", () => deployAndWatch(a, t, load)),
          running(t) && t.last.id ? act("Cancel", () => cancel(t), "danger") : null,
          t.last?.id && !t.missing ? act("Log", async () => runLog(t.server, t.name, t.last.id)) : null,
          t.missing ? null : act("History", async () => history(a, t, load)))));
    });
    statusBox.replaceChildren(
      h("div", { class: "card-head" }, h("h2", {}, "Servers"), h("span", { class: "spacer" }),
        a.targets.length ? h("button", { class: "primary sm", type: "button", onclick: e => busy(e.currentTarget, () => deployNow(a, null, load)) }, "Deploy to all") : null),
      a.targets.length ? h("div", { class: "table-wrap" }, h("table", {}, h("tbody", {}, rows)))
        : h("p", { class: "muted" }, "No servers yet: choose them under Edit."),
      h("p", { class: "muted small" }, `Branch ${a.branch}`, a.head ? ` is at ${short(a.head)}${a.headSeen ? ` (seen ${ago(a.headSeen)})` : ""}` : "",
        ` · checked out in ${a.dir}`));
  }

  async function cancel(t) {
    if (!await confirmDialog({ title: `Cancel the deploy on ${t.name}?`, danger: true, confirm: "Cancel deploy",
      body: "The deploy is stopped where it is. Whatever its command already did stays done: containers it started keep running." })) return;
    try { await api.post(`/api/apps/${encodeURIComponent(a.id)}/cancel`, { server: t.server }); toast("Canceled"); } catch (e) { fail(e); }
    load();
  }

  function renderSetup() {
    const parts = [h("div", { class: "card-head" }, h("h2", {}, "Setup"), h("span", { class: "spacer" }),
      h("button", { class: "sm", type: "button", onclick: e => busy(e.currentTarget, testAccess) }, "Test access"),
      h("button", { class: "sm", type: "button", onclick: () => { d.close(); editApp(a, app, refresh); } }, icon("edit"), "Edit"),
      h("button", { class: "sm", type: "button", onclick: () => { d.close(); editApp(a, app, c => { refresh?.(); showApp(c.id, app, refresh); }, true); } }, icon("copy"), "Duplicate"))];
    if (a.auth === "key") {
      const pre = h("pre", { class: "out cmd", tabindex: "0", "aria-label": "Deploy key" }, a.keyPub);
      parts.push(h("fieldset", {}, h("legend", {}, "1. Deploy key"),
        h("p", { class: "small" }, "In the repository on GitHub: ", h("strong", {}, "Settings → Deploy keys → Add deploy key"),
          ". Paste this key and leave ", h("em", {}, "Allow write access"), " off. (GitLab: Settings → Repository → Deploy keys. Gitea: Settings → Deploy keys.)"),
        pre, h("div", { class: "row" }, copyButton(() => a.keyPub, "Copy key"),
          h("button", { class: "sm", type: "button", onclick: e => busy(e.currentTarget, newKey) }, "New key"))));
    } else if (a.auth === "token") {
      parts.push(h("fieldset", {}, h("legend", {}, "1. Access"),
        h("p", { class: "small" }, "The gate signs in with the access token saved for this app. It is sent only to ", h("span", { class: "mono" }, new URL(a.repo).host), ".")));
    } else {
      parts.push(h("fieldset", {}, h("legend", {}, "1. Access"), h("p", { class: "small" }, "Public repository: no sign-in.")));
    }
    const url = hookURL(a);
    const secret = h("pre", { class: "out cmd", tabindex: "0", "aria-label": "Webhook secret" }, a.webhookSecret);
    parts.push(h("fieldset", {}, h("legend", {}, "2. Deploy on push (webhook)"),
      h("p", { class: "small" }, "In the repository: ", h("strong", {}, "Settings → Webhooks → Add webhook"),
        ". Payload URL below, content type ", h("span", { class: "mono" }, "application/json"), ", the secret below, and ", h("em", {}, "Just the push event"),
        ". GitLab: Settings → Webhooks, Secret token, Push events. Gitea and Forgejo: Settings → Webhooks → Gitea."),
      field("Payload URL", h("pre", { class: "out cmd", tabindex: "0" }, url)),
      h("div", { class: "row" }, copyButton(() => url, "Copy URL")),
      hookUnreachable() ? h("div", { class: "callout warning" }, h("p", {},
        `GitHub cannot reach ${location.origin}: this panel is open through a tunnel or a private address. Use the gate's public HTTPS domain in the URL instead (see "Give the gate its own address" in the README), or turn on polling below.`)) : null,
      field("Secret", secret),
      h("div", { class: "row" }, copyButton(() => a.webhookSecret, "Copy secret"),
        h("button", { class: "sm", type: "button", onclick: e => busy(e.currentTarget, newSecret) }, "New secret")),
      h("p", { class: "muted small" }, "Only servers with auto-deploy on are deployed by a push. Pushes to other branches are ignored.")));
    parts.push(h("fieldset", {}, h("legend", {}, "3. Or poll for new commits"),
      h("p", { class: "small" }, a.poll
        ? `The core checks ${a.branch} every ${a.pollMinutes} min and deploys a new commit to the auto-deploy servers. No inbound access needed.`
        : "Off. Turn it on under Edit when GitHub cannot reach the gate."),
      a.polled ? h("p", { class: "muted small" }, `Last checked ${ago(a.polled)}`) : null,
      a.pollError ? h("div", { class: "callout critical" }, h("p", {}, a.pollError)) : null));
    setupBox.replaceChildren(h("div", { class: "card" }, h("div", { class: "form" }, parts)));
  }

  async function testAccess() {
    try {
      const r = await api.post(`/api/apps/${encodeURIComponent(a.id)}/check`);
      if (r.ok) toast(`Access works: ${a.branch} is at ${short(r.head)}`);
      else toast(r.error, "error");
    } catch (e) { fail(e); }
    await load(); renderSetup();
  }

  async function newKey() {
    if (!await confirmDialog({ title: "Make a new deploy key?", danger: true, confirm: "New key",
      body: "Deploys use the new key from now on. Add it to the repository, and remove the old one there." })) return;
    try { await api.post(`/api/apps/${encodeURIComponent(a.id)}/key`); toast("New deploy key: add it to the repository"); } catch (e) { fail(e); }
    await load(); renderSetup();
  }

  async function newSecret() {
    if (!await confirmDialog({ title: "Make a new webhook secret?", danger: true, confirm: "New secret",
      body: "Pushes are refused until the webhook in the repository has the new secret." })) return;
    try { await api.post(`/api/apps/${encodeURIComponent(a.id)}/secret`); toast("New secret: update the webhook"); } catch (e) { fail(e); }
    await load(); renderSetup();
  }

  const stop = poll(load, 3000);
  d.onClose(() => { stop(); refresh?.(); });
}

// ---- runs on one server --------------------------------------------------------------

async function history(a, t, done) {
  const box = h("div", { class: "muted" }, "Loading…");
  drawer(`${a.name} on ${t.name}`, box);
  try {
    const runs = await api.get(`/api/s/${encodeURIComponent(t.server)}/deploys?app=${encodeURIComponent(a.id)}`);
    if (!runs.length) { box.replaceChildren(empty("No deploys here yet", null)); return; }
    const took = r => r.finished && r.started ? duration(Math.max(1000, Date.parse(r.finished) - Date.parse(r.started))) : "";
    box.className = "table-wrap";
    box.replaceChildren(h("table", {}, h("thead", {}, h("tr", {}, h("th", {}, "Started"), h("th", {}, "Commit"), h("th", {}, "Result"), h("th", {}, h("span", { hidden: true }, "Actions")))),
      h("tbody", {}, runs.map(r => h("tr", {},
        h("td", {}, new Date(r.started).toLocaleString(), h("div", { class: "cell-sub" }, `${triggerText[r.trigger] || r.trigger}${r.user ? ` · ${r.user}` : ""}`)),
        h("td", { class: "mono" }, short(r.commit) || "–"),
        h("td", {}, runStateBadge(r), r.message && r.state !== "succeeded" ? h("div", { class: "cell-sub" }, r.message) : null, took(r) ? h("div", { class: "cell-sub" }, took(r)) : null),
        h("td", {}, h("div", { class: "actions" },
          h("button", { class: "ghost sm", type: "button", onclick: () => runLog(t.server, t.name, r.id) }, "Log"),
          r.commit && r.state !== "running" ? h("button", { class: "ghost sm", type: "button", onclick: e => busy(e.currentTarget, () => deployAndWatch(a, t, done, r.commit)) }, "Deploy again") : null)))))),
      h("p", { class: "muted small" }, `Each server keeps the last 10 deploys of an app.`));
  } catch (e) { box.textContent = e.message; }
}

const runStateBadge = r => r.state === "succeeded" ? badge("good", "Succeeded") : r.state === "running" ? badge("warning", "Running")
  : r.state === "canceled" ? badge("idle", "Canceled") : badge("critical", "Failed");

function duration(ms) {
  const s = Math.max(0, Math.round(ms / 1000));
  return s < 60 ? `${s} s` : `${Math.floor(s / 60)} min ${String(s % 60).padStart(2, "0")} s`;
}

// runLog shows a deploy's log, live while it runs, under a header that follows its state.
function runLog(server, name, runID) {
  const base = `/api/s/${encodeURIComponent(server)}/deploys/${encodeURIComponent(runID)}`;
  const pre = h("pre", { class: "out logs", tabindex: "0", "aria-label": "Deploy log" });
  const status = h("span", { role: "status" }, badge("warning", "Loading…"));
  const info = h("span", { class: "muted small" });
  const msg = h("div", { class: "cell-sub", hidden: true });
  const head = h("div", { class: "log-head" }, status, info, h("span", { class: "spacer" }), copyButton(() => pre.textContent, "Copy log"));
  const ctrl = new AbortController();
  const d = drawer(`Deploy log · ${name}`, head, msg, pre);
  let run = null, timer = 0, ticker = 0;

  const paint = () => {
    if (!run) return;
    const end = run.finished ? Date.parse(run.finished) : Date.now();
    const parts = [run.commit ? `commit ${short(run.commit)}` : "", triggerText[run.trigger] || run.trigger || "", run.user || "",
      run.started ? (run.finished ? `took ${duration(end - Date.parse(run.started))}` : `running for ${duration(end - Date.parse(run.started))}`) : ""];
    info.textContent = parts.filter(Boolean).join(" · ");
  };
  async function refresh() {
    try {
      run = await api.get(base);
      status.replaceChildren(runStateBadge(run));
      msg.textContent = run.message && run.state !== "succeeded" && run.state !== "running" ? run.message : "";
      msg.hidden = !msg.textContent;
      msg.className = run.state === "failed" ? "error-text" : "cell-sub";
      paint();
      if (run.state === "running") timer = setTimeout(refresh, 3000);
      else clearInterval(ticker);
    } catch (e) { status.replaceChildren(badge("idle", "Unknown")); msg.textContent = e.message; msg.hidden = false; }
  }
  ticker = setInterval(paint, 1000);
  d.onClose(() => { ctrl.abort(); clearTimeout(timer); clearInterval(ticker); });
  refresh();
  streamInto(pre, `${base}/logs?tail=5000&follow=1`, ctrl.signal)
    .then(() => { clearTimeout(timer); refresh(); }) // the run ended: show how
    .catch(e => { if (e.name !== "AbortError") pre.append(document.createTextNode("\n" + e.message)); });
}

// watchNewRun opens the log of the deploy that starts on a server after `before` (the
// target's last run when Deploy was pressed). It gives up after two minutes.
async function watchNewRun(appID, server, before, name) {
  for (let i = 0; i < 80; i++) {
    await new Promise(r => setTimeout(r, 1500));
    let a;
    try { a = await api.get(`/api/apps/${encodeURIComponent(appID)}`); } catch { return; }
    const l = a.targets.find(x => x.server === server)?.last;
    if (!l || (l.id === before?.id && l.started === before?.started)) continue;
    if (l.id && l.id !== before?.id) { runLog(server, name, l.id); return; }
    if (isFinished(l.state)) return; // it could not start: the app shows why
  }
}

const isFinished = s => s === "succeeded" || s === "failed" || s === "canceled";

// ---- add or change an app ----------------------------------------------------------

// envEditor edits the app's environment variables. A saved secret comes back without
// its value; sending it empty keeps the saved one (the server matches it by name).
function envEditor(initial) {
  const list = h("div", { class: "stack env-list" });
  const rows = [];

  function addRow(v = { name: "", value: "", secret: false }) {
    const saved = v.secret && v.set ? v.name : null; // name under which a value is saved
    const name = h("input", { type: "text", value: v.name, placeholder: "NAME", spellcheck: "false", autocomplete: "off", "aria-label": "Variable name", class: "mono" });
    const value = h("input", { type: v.secret ? "password" : "text", value: v.value || "", spellcheck: "false", autocomplete: "off", "aria-label": "Value" });
    const secret = h("input", { type: "checkbox", checked: !!v.secret });
    const sync = () => {
      value.type = secret.checked ? "password" : "text";
      const keeps = saved && secret.checked && name.value.trim() === saved;
      value.placeholder = keeps ? "Saved. Type to replace" : "value";
      // Renamed, or no longer secret: the saved value is not sent back, so ask for it.
      value.required = !!saved && !keeps;
    };
    secret.addEventListener("change", sync);
    name.addEventListener("input", sync);
    name.addEventListener("paste", e => {
      const parsed = parseEnv(e.clipboardData?.getData("text") || "");
      if (!parsed.length) return; // a plain name: paste as usual
      e.preventDefault();
      const [first, ...more] = parsed;
      name.value = first.name; value.value = first.value; sync();
      for (const p of more) {
        const same = rows.find(r => r.name.value.trim() === p.name);
        if (same) same.value.value = p.value;
        else addRow({ name: p.name, value: p.value, secret: false });
      }
    });
    const del = h("button", { class: "ghost icon", type: "button", "aria-label": "Remove variable", title: "Remove" }, icon("trash"));
    const r = { name, value, secret, el: h("div", { class: "env-row" }, name, value, h("label", { class: "check small", title: "Hide the value once saved" }, secret, h("span", {}, "Secret")), del) };
    del.addEventListener("click", () => { r.el.remove(); rows.splice(rows.indexOf(r), 1); });
    sync();
    rows.push(r);
    list.append(r.el);
    return r;
  }

  initial.forEach(addRow);
  const add = h("button", { class: "sm", type: "button" }, icon("plus"), "Add variable");
  add.addEventListener("click", () => addRow().name.focus());
  return {
    el: h("div", { class: "stack" }, list, h("div", { class: "row" }, add)),
    value: () => rows.map(r => ({ name: r.name.value.trim(), value: r.value.value, secret: r.secret.checked }))
      .filter(v => v.name || v.value),
  };
}

// parseEnv reads KEY=value lines, as in a .env file.
function parseEnv(text) {
  const out = [];
  for (let line of text.split(/\r?\n/)) {
    line = line.trim();
    if (!line || line.startsWith("#")) continue;
    line = line.replace(/^export\s+/, "");
    const i = line.indexOf("=");
    if (i < 1) continue;
    let v = line.slice(i + 1).trim();
    if (v.length >= 2 && (v[0] === '"' || v[0] === "'") && v.at(-1) === v[0]) v = v.slice(1, -1);
    out.push({ name: line.slice(0, i).trim(), value: v });
  }
  return out;
}

// editApp adds an app (a is null), changes a, or with copy adds a new app filled in from a.
function editApp(a, app, done, copy = false) {
  const isNew = !a || copy;
  const name = h("input", { type: "text", required: true, maxlength: "64", value: copy ? `${a.name} copy`.slice(0, 64) : a?.name || "", placeholder: "shop" });
  const repo = h("input", { type: "text", required: true, value: a?.repo || "", placeholder: "git@github.com:owner/repo.git", spellcheck: "false" });
  const branch = h("input", { type: "text", required: true, value: a?.branch || "master", spellcheck: "false" });
  const authSel = h("select", {}, [["key", "Deploy key (SSH URL)"], ["token", "Access token (HTTPS URL)"], ["none", "Public repository"]]
    .map(([v, l]) => h("option", { value: v }, l)));
  authSel.value = a?.auth || "key";
  const token = h("input", { type: "password", autocomplete: "off", spellcheck: "false",
    placeholder: a?.hasToken ? "Saved. Paste to replace" : "github_pat_… or glpat-…" });
  const tokenField = field("Access token", token, "read access to the repository is enough");
  const dir = h("input", { type: "text", required: true, value: copy ? "/opt/apps/" + slug(name.value) : a?.dir || "/opt/apps/", spellcheck: "false" });
  let dirTouched = !isNew;
  dir.addEventListener("input", () => { dirTouched = true; });
  name.addEventListener("input", () => { if (!dirTouched) dir.value = "/opt/apps/" + slug(name.value); });
  const command = h("textarea", { rows: "3", spellcheck: "false" }, a?.command || DEFAULT_COMMAND);
  const envFile = h("textarea", { rows: "5", spellcheck: "false", placeholder: "DATABASE_URL=…\nSECRET_KEY=…" }, a?.envFile || "");
  const env = envEditor(a?.env || []);
  const timeout = h("input", { type: "number", min: "1", max: "120", value: String(a?.timeoutMin || 20) });
  const pollOn = h("input", { type: "checkbox", checked: !!a?.poll });
  const pollMin = h("input", { type: "number", min: "1", max: "1440", value: String(a?.pollMinutes || 2) });
  const clearHosts = h("input", { type: "checkbox" });

  const servers = app.servers.length ? app.servers : [{ id: "local", name: "This server", local: true }];
  const picks = servers.map(s => {
    const t = a?.targets.find(x => x.server === s.id);
    const on = h("input", { type: "checkbox", checked: a ? !!t : s.local });
    const auto = h("input", { type: "checkbox", checked: a ? !!t?.auto : true });
    const label = s.local ? `${s.name} (core)` : s.name;
    const env = envEditor(t?.env || []);
    const count = h("span", {});
    const setCount = () => { const n = env.value().length; count.textContent = n ? ` (${n})` : ""; };
    env.el.addEventListener("input", setCount);
    env.el.addEventListener("click", () => setTimeout(setCount));
    setCount();
    const envBox = h("details", { class: "target-env", open: t?.env?.length ? true : null },
      h("summary", { class: "small" }, `Variables only for ${label}`, count),
      h("div", { class: "stack" },
        h("p", { class: "muted small" }, "Added to the app's variables on this server. One with the same name as an app variable replaces it here."),
        env.el));
    const envFile = h("textarea", { rows: "4", spellcheck: "false", placeholder: "Empty: this server gets the app's .env file" }, t?.envFile || "");
    const fileMark = h("span", {});
    const setMark = () => { fileMark.textContent = envFile.value ? " (own)" : ""; };
    envFile.addEventListener("input", setMark);
    setMark();
    const fileBox = h("details", { class: "target-env", open: t?.envFile ? true : null },
      h("summary", { class: "small" }, `.env file only for ${label}`, fileMark),
      h("div", { class: "stack" },
        h("p", { class: "muted small" }, "Written as .env on this server instead of the app's .env file. The whole file is replaced, not merged: leave it empty to use the app's."),
        envFile));
    const envRow = h("tr", {}, h("td", { colspan: "2" }, envBox, fileBox));
    const sync = () => { auto.disabled = !on.checked; envRow.hidden = !on.checked; };
    on.addEventListener("change", sync);
    sync();
    return { id: s.id, on, auto, env, envFile, rows: [h("tr", {},
      h("td", {}, check(label, on)),
      h("td", {}, check("Auto-deploy on push", auto))), envRow] };
  });

  const syncAuth = () => {
    tokenField.hidden = authSel.value !== "token";
    repo.placeholder = authSel.value === "key" ? "git@github.com:owner/repo.git" : "https://github.com/owner/repo.git";
  };
  authSel.addEventListener("change", syncAuth);
  syncAuth();

  const err = h("div", { class: "error-text", role: "alert" });
  const save = h("button", { class: "primary", type: "submit" }, isNew ? "Add app" : "Save changes");
  const form = h("form", { class: "form" },
    field("Name", name),
    h("fieldset", {}, h("legend", {}, "Repository"),
      field("Repository URL", repo, "SSH for a deploy key, HTTPS for a token or a public repository"),
      h("div", { class: "form-row" }, field("Access", authSel), field("Branch", branch, "deployed, and watched for pushes")),
      tokenField,
      authSel.value === "key" && !a ? h("p", { class: "muted small" }, "The gate makes a deploy key for this app. After saving, add it to the repository.") : null,
      copy && a.auth === "key" ? h("p", { class: "muted small" }, "With the same repository the copy uses the same deploy key. With another one, the gate makes a new key to add there.") : null,
      !isNew && a.knownHosts ? check("Forget the git server's pinned SSH host key", clearHosts, "Only if that server really changed its key.") : null),
    h("fieldset", {}, h("legend", {}, "On each server"),
      field("Folder", dir, "the checkout, on the server's host"),
      field("Deploy command", command, "runs in the folder after every checkout"),
      h("p", { class: "muted small" }, "It runs in a container with git, bash and the docker CLI (compose included), talking to the server's Docker. Lines run in order and the deploy stops at the first that fails. Use the docker CLI, not host tools like systemctl. MG_COMMIT, MG_BRANCH and MG_SERVER are set."),
      h("details", { open: a?.env?.length ? true : null }, h("summary", {}, `Environment variables${a?.env?.length ? ` (${a.env.length})` : " (optional)"}`),
        h("div", { class: "stack" },
          h("p", { class: "muted small" }, "Set for the deploy command only: your build steps see them, and docker compose fills in ${NAME} with them, build args included. Every server gets these; give a server its own under Servers below. They are not written to disk. Paste KEY=value lines into a name box to add many at once."),
          env.el)),
      h("details", { open: a?.envFile ? true : null }, h("summary", {}, ".env file (optional)"),
        h("div", { class: "stack" }, h("p", { class: "muted small" }, "Written as .env in the folder before every deploy. A server can have its own under Servers below. Leave it empty to keep a .env you put there by hand."), envFile)),
      h("div", { class: "form-row" }, field("Time limit (minutes)", timeout))),
    h("fieldset", {}, h("legend", {}, "Servers"),
      h("div", { class: "table-wrap" }, h("table", {}, h("tbody", {}, picks.map(p => p.rows)))),
      h("p", { class: "muted small" }, "Auto-deploy servers get every push to the branch. The others are only deployed when you press Deploy.")),
    h("fieldset", {}, h("legend", {}, "Find new commits"),
      h("p", { class: "muted small" }, "Pushes arrive by webhook (set up after saving). Polling works without any inbound access."),
      h("div", { class: "row" }, check("Also check the branch every", pollOn), pollMin, h("span", {}, "minutes"))),
    err, h("div", { class: "form-actions" }, h("button", { type: "button", onclick: () => dr.close() }, "Cancel"), save));
  pollMin.style.width = "90px";
  if (copy) form.prepend(h("p", { class: "muted small" }, `A new app with the settings of ${a.name}, its token and secret values included. It gets its own webhook secret and no deploy history. Change what you need, then add it.`));
  const dr = drawer(copy ? `Duplicate ${a.name}` : isNew ? "Add app" : `Edit ${a.name}`, form);
  name.focus();

  form.addEventListener("submit", async e => {
    e.preventDefault(); err.textContent = "";
    const payload = {
      name: name.value.trim(), repo: repo.value.trim(), branch: branch.value.trim(), auth: authSel.value, token: token.value.trim(),
      dir: dir.value.trim(), command: command.value, envFile: envFile.value, env: env.value(), timeoutMin: Number(timeout.value),
      poll: pollOn.checked, pollMinutes: Number(pollMin.value), clearKnownHosts: clearHosts.checked, copyFrom: copy ? a.id : "",
      targets: picks.filter(p => p.on.checked).map(p => ({ server: p.id, auto: p.auto.checked, env: p.env.value(), envFile: p.envFile.value })),
    };
    await busy(save, async () => {
      try {
        const saved = isNew ? await api.post("/api/apps", payload) : await api.put(`/api/apps/${encodeURIComponent(a.id)}`, payload);
        toast(`${saved.name} saved`);
        dr.close();
        done(saved);
      } catch (ex) { err.textContent = ex.message; }
    });
  });
}
