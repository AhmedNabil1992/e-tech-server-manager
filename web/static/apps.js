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
          h("div", { class: "row" }, h("span", {}, t.name), runBadge(t), t.auto ? h("span", { class: "chip" }, "auto") : null),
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
  } catch (e) { fail(e); }
  done?.();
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
  const setupBox = h("div", { class: "stack" });
  const d = drawer("App");
  d.body.append(statusBox, setupBox);
  let a = null, built = false;

  async function load() {
    a = await api.get(`/api/apps/${encodeURIComponent(id)}`);
    d.head.textContent = a.name;
    renderStatus();
    if (!built) { built = true; renderSetup(); }
  }

  function renderStatus() {
    const rows = a.targets.map(t => {
      const act = (text, fn, cls) => h("button", { class: "ghost sm " + (cls || ""), type: "button", onclick: e => busy(e.currentTarget, fn) }, text);
      return h("tr", {},
        h("td", {}, h("div", { class: "cell-main" }, t.name), h("div", { class: "cell-sub" }, t.auto ? "deploys on every push" : "deploys by hand")),
        h("td", {}, runBadge(t),
          t.last?.message && t.last.state !== "succeeded" ? h("div", { class: t.last.state === "failed" ? "error-text" : "cell-sub" }, t.last.message) : null,
          t.queued ? h("div", { class: "cell-sub" }, `then ${t.queued === "latest" ? "the latest commit" : short(t.queued)}`) : null,
          t.last ? h("div", { class: "cell-sub" }, `${triggerText[t.last.trigger] || t.last.trigger || ""} · started ${ago(t.last.started)}`) : null,
          t.deployed && t.last?.state !== "succeeded" ? h("div", { class: "cell-sub" }, `running ${short(t.deployed)} since ${ago(t.at)}`) : null),
        h("td", {}, h("div", { class: "actions" },
          t.missing ? null : act("Deploy", () => deployNow(a, [t.server], load)),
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
      h("button", { class: "sm", type: "button", onclick: () => { d.close(); editApp(a, app, refresh); } }, icon("edit"), "Edit"))];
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
    const stateBadge = r => r.state === "succeeded" ? badge("good", "Succeeded") : r.state === "running" ? badge("warning", "Running")
      : r.state === "canceled" ? badge("idle", "Canceled") : badge("critical", "Failed");
    const took = r => r.finished && r.started ? `${Math.max(1, Math.round((Date.parse(r.finished) - Date.parse(r.started)) / 1000))} s` : "";
    box.className = "table-wrap";
    box.replaceChildren(h("table", {}, h("thead", {}, h("tr", {}, h("th", {}, "Started"), h("th", {}, "Commit"), h("th", {}, "Result"), h("th", {}, h("span", { hidden: true }, "Actions")))),
      h("tbody", {}, runs.map(r => h("tr", {},
        h("td", {}, new Date(r.started).toLocaleString(), h("div", { class: "cell-sub" }, `${triggerText[r.trigger] || r.trigger}${r.user ? ` · ${r.user}` : ""}`)),
        h("td", { class: "mono" }, short(r.commit) || "–"),
        h("td", {}, stateBadge(r), r.message && r.state !== "succeeded" ? h("div", { class: "cell-sub" }, r.message) : null, took(r) ? h("div", { class: "cell-sub" }, took(r)) : null),
        h("td", {}, h("div", { class: "actions" },
          h("button", { class: "ghost sm", type: "button", onclick: () => runLog(t.server, t.name, r.id) }, "Log"),
          r.commit && r.state !== "running" ? h("button", { class: "ghost sm", type: "button", onclick: e => busy(e.currentTarget, () => deployNow(a, [t.server], done, r.commit)) }, "Deploy again") : null)))))),
      h("p", { class: "muted small" }, `Each server keeps the last 10 deploys of an app.`));
  } catch (e) { box.textContent = e.message; }
}

function runLog(server, name, runID) {
  const pre = h("pre", { class: "out logs", tabindex: "0", "aria-label": "Deploy log" });
  const ctrl = new AbortController();
  const d = drawer(`Deploy log · ${name}`, pre);
  d.onClose(() => ctrl.abort());
  streamInto(pre, `/api/s/${encodeURIComponent(server)}/deploys/${encodeURIComponent(runID)}/logs?tail=5000&follow=1`, ctrl.signal)
    .catch(e => { if (e.name !== "AbortError") pre.append(document.createTextNode("\n" + e.message)); });
}

// ---- add or change an app ----------------------------------------------------------

function editApp(a, app, done) {
  const isNew = !a;
  const name = h("input", { type: "text", required: true, maxlength: "64", value: a?.name || "", placeholder: "shop" });
  const repo = h("input", { type: "text", required: true, value: a?.repo || "", placeholder: "git@github.com:owner/repo.git", spellcheck: "false" });
  const branch = h("input", { type: "text", required: true, value: a?.branch || "master", spellcheck: "false" });
  const authSel = h("select", {}, [["key", "Deploy key (SSH URL)"], ["token", "Access token (HTTPS URL)"], ["none", "Public repository"]]
    .map(([v, l]) => h("option", { value: v }, l)));
  authSel.value = a?.auth || "key";
  const token = h("input", { type: "password", autocomplete: "off", spellcheck: "false",
    placeholder: a?.hasToken ? "Saved. Paste to replace" : "github_pat_… or glpat-…" });
  const tokenField = field("Access token", token, "read access to the repository is enough");
  const dir = h("input", { type: "text", required: true, value: a?.dir || "/opt/apps/", spellcheck: "false" });
  let dirTouched = !isNew;
  dir.addEventListener("input", () => { dirTouched = true; });
  name.addEventListener("input", () => { if (!dirTouched) dir.value = "/opt/apps/" + slug(name.value); });
  const command = h("textarea", { rows: "3", spellcheck: "false" }, a?.command || DEFAULT_COMMAND);
  const envFile = h("textarea", { rows: "5", spellcheck: "false", placeholder: "DATABASE_URL=…\nSECRET_KEY=…" }, a?.envFile || "");
  const timeout = h("input", { type: "number", min: "1", max: "120", value: String(a?.timeoutMin || 20) });
  const pollOn = h("input", { type: "checkbox", checked: !!a?.poll });
  const pollMin = h("input", { type: "number", min: "1", max: "1440", value: String(a?.pollMinutes || 2) });
  const clearHosts = h("input", { type: "checkbox" });

  const servers = app.servers.length ? app.servers : [{ id: "local", name: "This server", local: true }];
  const picks = servers.map(s => {
    const t = a?.targets.find(x => x.server === s.id);
    const on = h("input", { type: "checkbox", checked: isNew ? s.local : !!t });
    const auto = h("input", { type: "checkbox", checked: isNew ? true : !!t?.auto });
    const sync = () => { auto.disabled = !on.checked; };
    on.addEventListener("change", sync);
    sync();
    return { id: s.id, on, auto, row: h("tr", {},
      h("td", {}, check(s.local ? `${s.name} (core)` : s.name, on)),
      h("td", {}, check("Auto-deploy on push", auto))) };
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
      authSel.value === "key" && isNew ? h("p", { class: "muted small" }, "The gate makes a deploy key for this app. After saving, add it to the repository.") : null,
      !isNew && a.knownHosts ? check("Forget the git server's pinned SSH host key", clearHosts, "Only if that server really changed its key.") : null),
    h("fieldset", {}, h("legend", {}, "On each server"),
      field("Folder", dir, "the checkout, on the server's host"),
      field("Deploy command", command, "runs in the folder after every checkout"),
      h("p", { class: "muted small" }, "It runs in a container with git, bash and the docker CLI (compose included), talking to the server's Docker. Lines run in order and the deploy stops at the first that fails. Use the docker CLI, not host tools like systemctl. MG_COMMIT, MG_BRANCH and MG_SERVER are set."),
      h("details", { open: a?.envFile ? true : null }, h("summary", {}, ".env file (optional)"),
        h("div", { class: "stack" }, h("p", { class: "muted small" }, "Written as .env in the folder before every deploy. Leave it empty to keep a .env you put there by hand."), envFile)),
      h("div", { class: "form-row" }, field("Time limit (minutes)", timeout))),
    h("fieldset", {}, h("legend", {}, "Servers"),
      h("div", { class: "table-wrap" }, h("table", {}, h("tbody", {}, picks.map(p => p.row)))),
      h("p", { class: "muted small" }, "Auto-deploy servers get every push to the branch. The others are only deployed when you press Deploy.")),
    h("fieldset", {}, h("legend", {}, "Find new commits"),
      h("p", { class: "muted small" }, "Pushes arrive by webhook (set up after saving). Polling works without any inbound access."),
      h("div", { class: "row" }, check("Also check the branch every", pollOn), pollMin, h("span", {}, "minutes"))),
    err, h("div", { class: "form-actions" }, h("button", { type: "button", onclick: () => dr.close() }, "Cancel"), save));
  pollMin.style.width = "90px";
  const dr = drawer(isNew ? "Add app" : `Edit ${a.name}`, form);
  name.focus();

  form.addEventListener("submit", async e => {
    e.preventDefault(); err.textContent = "";
    const payload = {
      name: name.value.trim(), repo: repo.value.trim(), branch: branch.value.trim(), auth: authSel.value, token: token.value.trim(),
      dir: dir.value.trim(), command: command.value, envFile: envFile.value, timeoutMin: Number(timeout.value),
      poll: pollOn.checked, pollMinutes: Number(pollMin.value), clearKnownHosts: clearHosts.checked,
      targets: picks.filter(p => p.on.checked).map(p => ({ server: p.id, auto: p.auto.checked })),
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
