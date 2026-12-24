import { h, icon } from "./dom.js";
import { api, setAuthLost, field } from "./lib.js";
import * as pages from "./pages.js";

const root = document.getElementById("app");
const ROUTES = {
  overview: ["Overview", pages.overview],
  containers: ["Containers", pages.containers],
  domains: ["Domains", pages.domains],
  nginx: ["Nginx", pages.nginx],
  alerts: ["Alerts", pages.alerts],
  settings: ["Settings", pages.settings],
};

let session = null;
let cleanup = null;

function brand(host) {
  return h("div", { class: "brand" }, h("div", { class: "brand-mark" }, icon("gate")),
    h("div", {}, h("div", { class: "brand-name" }, "Server Gate"), host ? h("div", { class: "brand-host" }, host) : null));
}

// ---- sign-in screens --------------------------------------------------------------

function authScreen(...content) {
  cleanup?.(); cleanup = null;
  root.replaceChildren(h("div", { class: "auth" }, h("div", { class: "card" }, brand(), content)));
}

function loginScreen() {
  const user = h("input", { autocomplete: "username", required: true });
  const pw = h("input", { type: "password", autocomplete: "current-password", required: true });
  const err = h("div", { class: "error-text", role: "alert" });
  const btn = h("button", { class: "primary", type: "submit" }, "Sign in");
  const f = h("form", { class: "form" }, h("h1", {}, "Sign in"), field("Username", user), field("Password", pw), err, btn);
  f.addEventListener("submit", async e => {
    e.preventDefault(); err.textContent = ""; btn.disabled = true;
    try {
      await api.post("/api/login", { username: user.value.trim(), password: pw.value });
      start();
    } catch (ex) {
      btn.disabled = false;
      err.textContent = ex.message;
      pw.select();
    }
  });
  authScreen(f);
  user.focus();
}

// ---- shell -------------------------------------------------------------------------

let navLinks = {}, hostEl = null, alertCount = null;

function shell() {
  navLinks = {};
  const nav = h("nav", { class: "nav", "aria-label": "Main" }, Object.entries(ROUTES).map(([k, [label]]) => {
    const a = h("a", { href: "#/" + k }, icon(k), label);
    navLinks[k] = a;
    return a;
  }));
  alertCount = h("span", { class: "count", hidden: true });
  navLinks.alerts.append(alertCount);
  hostEl = h("div", { class: "brand-host" });
  const main = h("main", { id: "main" });
  const logout = h("button", { class: "sm", type: "button", onclick: async () => { await api.post("/api/logout").catch(() => {}); start(); } }, "Sign out");
  root.replaceChildren(h("div", { class: "shell" },
    h("aside", { class: "side" }, h("div", { class: "brand" }, h("div", { class: "brand-mark" }, icon("gate")),
      h("div", {}, h("div", { class: "brand-name" }, "Server Gate"), hostEl)),
      nav, h("div", { class: "side-foot" }, h("div", {}, `Signed in as ${session.user}`), logout, h("div", {}, session.version))),
    main));
  return main;
}

const app = {
  get user() { return session?.user; },
  setHost(n) { if (hostEl && n) { hostEl.textContent = n; document.title = `${n} · Server Gate`; } },
  setAlertCount(n) { if (alertCount) { alertCount.textContent = String(n); alertCount.hidden = !n; } },
};

function route() {
  if (!session?.authenticated) return;
  let key = location.hash.replace(/^#\/?/, "").split("/")[0];
  if (!ROUTES[key]) key = "overview";
  let main = document.getElementById("main");
  if (!main) {
    main = shell();
    api.get("/api/overview").then(o => { app.setHost(o.host.hostname); app.setAlertCount(o.alerts.length); }).catch(() => {});
  }
  Object.entries(navLinks).forEach(([k, a]) => k === key ? a.setAttribute("aria-current", "page") : a.removeAttribute("aria-current"));
  cleanup?.();
  main.replaceChildren();
  main.scrollTop = 0;
  cleanup = ROUTES[key][1](main, app) || null;
  main.focus?.();
}

async function start() {
  try {
    session = await api.get("/api/session");
  } catch (e) {
    authScreen(h("p", {}, "The gate is not responding: " + e.message), h("button", { type: "button", onclick: start }, "Try again"));
    return;
  }
  if (!session.authenticated) return loginScreen();
  root.replaceChildren();
  route();
}

setAuthLost(() => start());
window.addEventListener("hashchange", route);
start();
