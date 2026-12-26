import { h, icon } from "./dom.js";
import { node, current, ApiError, bytes, pct, toast, fail, busy, drawer, badge, empty, check, meter } from "./lib.js";

// Where a server's disk goes: Docker's images, volumes, container layers and logs,
// and the host's own folders. Also the one-button cleanup of what nothing uses.

const KIND = { image: "Image", volume: "Volume", logs: "Logs", layer: "Container layer", cache: "Build cache" };

function tile(label, value, foot, bar) {
  return h("div", { class: "card tile" }, h("div", { class: "tile-label" }, label),
    h("div", { class: "tile-value" }, value), bar || null, foot ? h("div", { class: "tile-foot" }, foot) : null);
}

// A bar sized against the largest value in its list.
function bar(v, maxV) {
  return [h("div", { class: "bar-val" }, h("span", {}, bytes(v))), meter(maxV > 0 ? (v / maxV) * 100 : 0, 101, 101)];
}

// Like docker volume prune: unnamed volumes go by default, named ones only when picked.
const anonVol = v => /^[0-9a-f]{64}$/.test(v.name) && !v.project;

const imageName = im => im.tags?.find(t => t !== "<none>:<none>") || im.id.replace("sha256:", "").slice(0, 12);

export function storage(root) {
  let data = null;
  const tiles = h("div", { class: "grid grid-4" });
  const top = h("div", {});
  const ctrBody = h("tbody", {});
  const volBody = h("tbody", {});
  const imgBody = h("tbody", {});
  const folders = h("div", { class: "muted" }, "Sizes every folder on the host's disk, two levels deep. It reads the whole disk, so it can take a minute.");
  const cleanBtn = h("button", { class: "primary", type: "button", disabled: true, onclick: e => busy(e.currentTarget, cleanup) }, icon("trash"), "Clean up server");
  const refreshBtn = h("button", { type: "button", onclick: e => busy(e.currentTarget, load) }, icon("restart"), "Refresh");
  const scanBtn = h("button", { type: "button", onclick: e => busy(e.currentTarget, scan) }, "Scan folders");
  const status = h("div", { class: "muted" }, "Reading Docker's disk usage…");

  const table = (heads, body) => h("div", { class: "table-wrap" }, h("table", { class: "compare" },
    h("thead", {}, h("tr", {}, heads.map(([t, cls]) => h("th", { class: cls || "" }, t)))), body));

  root.append(h("div", { class: "page" },
    h("div", { class: "page-head" }, h("h1", {}, "Storage"), h("span", { class: "spacer" }), refreshBtn, cleanBtn),
    status, tiles,
    h("div", { class: "card" }, h("div", { class: "card-head" }, h("h2", {}, "Biggest items"),
      h("span", { class: "sub" }, "Docker's images, volumes, logs and layers, largest first")), top),
    h("div", { class: "card" }, h("div", { class: "card-head" }, h("h2", {}, "By container"),
      h("span", { class: "sub" }, "Own data is the container's layer, its log and its volumes. Its image may be shared with other containers.")),
      table([["Container"], ["Own data", "bar"], ["Layer", "num"], ["Logs", "num"], ["Volumes", "num"], ["Image", "num"]], ctrBody)),
    h("div", { class: "grid grid-2" },
      h("div", { class: "card" }, h("div", { class: "card-head" }, h("h2", {}, "Volumes")), table([["Volume"], ["Size", "bar"]], volBody)),
      h("div", { class: "card" }, h("div", { class: "card-head" }, h("h2", {}, "Images")), table([["Image"], ["Size", "bar"]], imgBody))),
    h("div", { class: "card" }, h("div", { class: "card-head" }, h("h2", {}, "Host folders"), h("span", { class: "spacer" }), scanBtn), folders)));

  async function load() {
    try {
      data = await node.get("/docker/storage");
    } catch (e) {
      if (e instanceof ApiError && e.status === 404) {
        status.replaceChildren(empty("This server cannot show storage yet", "Update its agent from the Servers page, then come back."));
        return;
      }
      status.textContent = e.message;
      fail(e);
      return;
    }
    status.hidden = true;
    cleanBtn.disabled = false;
    render();
  }

  function render() {
    const d = data, t = d.totals, c = d.cleanup;
    const dockerTotal = t.images + t.volumes + t.containers + t.logs + t.buildCache;
    const anon = c.volumes.filter(anonVol), named = c.volumes.length - anon.length;
    const freeable = c.imagesSize + c.buildCache + anon.reduce((n, v) => n + Math.max(v.size, 0), 0);
    const diskPct = d.disk.total ? (d.disk.used / d.disk.total) * 100 : null;
    tiles.replaceChildren(
      tile("Disk", d.disk.total ? `${bytes(d.disk.used)} of ${bytes(d.disk.total)}` : "–", diskPct != null ? `${pct(diskPct)} used, ${bytes(d.disk.total - d.disk.used)} free` : null, diskPct != null ? meter(diskPct, 75, 85) : null),
      tile("Docker", bytes(dockerTotal), `Images ${bytes(t.images)} · volumes ${bytes(t.volumes)} · layers ${bytes(t.containers)} · logs ${bytes(t.logs)} · build cache ${bytes(t.buildCache)}`),
      tile("Can be freed", bytes(freeable), `${c.images} unused images, ${bytes(c.buildCache)} of build cache, ${anon.length} unnamed volumes` + (named ? `. ${named} named volumes no container uses can be picked too.` : "")));

    // One list of everything Docker keeps, largest first.
    const items = [];
    for (const x of d.containers) {
      if (x.logs > 0) items.push({ kind: "logs", name: x.name, size: x.logs, sub: "Log file" });
      if (x.writable > 0) items.push({ kind: "layer", name: x.name, size: x.writable, sub: "Files the container wrote outside its volumes" });
    }
    for (const v of d.volumes) if (v.size > 0) items.push({ kind: "volume", name: v.name, size: v.size, sub: v.users?.length ? `Used by ${v.users.join(", ")}` : "Not used by any container", unused: !v.refs });
    for (const im of d.images) items.push({ kind: "image", name: imageName(im), size: im.size, sub: im.containers > 0 ? `${im.containers} container${im.containers > 1 ? "s" : ""}` : "Not used by any container", unused: im.containers === 0 });
    if (t.buildCache > 0) items.push({ kind: "cache", name: "Build cache", size: t.buildCache, sub: `${bytes(c.buildCache)} not in use` });
    items.sort((a, b) => b.size - a.size);
    const shown = items.slice(0, 12), maxI = shown[0]?.size || 0;
    top.replaceChildren(shown.length ? h("div", { class: "table-wrap" }, h("table", { class: "compare" }, h("tbody", {},
      shown.map(x => h("tr", {},
        h("td", {}, h("div", { class: "cell-main" }, x.name, " ", x.unused ? badge("idle", "Unused") : null), h("div", { class: "cell-sub" }, `${KIND[x.kind]} · ${x.sub}`)),
        h("td", { class: "bar" }, bar(x.size, maxI))))))) : empty("Docker keeps nothing on this server yet"));

    const maxC = Math.max(0, ...d.containers.map(x => x.own));
    ctrBody.replaceChildren(...(d.containers.length ? d.containers.map(x => h("tr", {},
      h("td", {}, h("div", { class: "cell-main" }, x.name, x.self ? h("span", { class: "muted" }, current.id === "local" ? " · this gate" : " · the agent") : null),
        h("div", { class: "cell-sub" }, [x.image, x.state !== "running" ? x.state : null, x.binds?.length ? `folders from the host: ${x.binds.join(", ")}` : null].filter(Boolean).join(" · "))),
      h("td", { class: "bar" }, bar(x.own, maxC)),
      h("td", { class: "num" }, bytes(x.writable)),
      h("td", { class: "num" }, x.logs < 0 ? h("span", { class: "muted", title: "Not a json-file log, or the log cannot be read" }, "–") : bytes(x.logs)),
      h("td", { class: "num", title: x.volumes.map(v => `${v.name}: ${v.size < 0 ? "?" : bytes(v.size)}`).join("\n") }, x.volumes.length ? `${bytes(x.volumeSize)} (${x.volumes.length})` : "–"),
      h("td", { class: "num" }, bytes(x.imageSize), x.imageShared ? h("div", { class: "cell-sub" }, "shared") : null)))
      : [h("tr", {}, h("td", { colspan: "6" }, empty("No containers")))]));

    const maxV = Math.max(0, ...d.volumes.map(v => v.size));
    volBody.replaceChildren(...(d.volumes.length ? d.volumes.map(v => h("tr", {},
      h("td", {}, h("div", { class: "cell-main" }, v.name, " ", v.refs ? null : badge("idle", "Unused")),
        h("div", { class: "cell-sub" }, v.users?.length ? v.users.join(", ") : v.project ? `from compose project ${v.project}` : "no container")),
      h("td", { class: "bar" }, v.size < 0 ? h("span", { class: "muted" }, "unknown") : bar(v.size, maxV))))
      : [h("tr", {}, h("td", { colspan: "2" }, empty("No volumes")))]));

    const maxIm = Math.max(0, ...d.images.map(i => i.size));
    imgBody.replaceChildren(...(d.images.length ? d.images.map(im => h("tr", {},
      h("td", {}, h("div", { class: "cell-main" }, imageName(im), " ", im.containers === 0 ? badge("idle", "Unused") : null),
        h("div", { class: "cell-sub" }, [im.tags?.length > 1 ? `${im.tags.length} tags` : null, im.containers > 0 ? `${im.containers} container${im.containers > 1 ? "s" : ""}` : null, im.shared > 0 ? `${bytes(im.shared)} shared with other images` : null].filter(Boolean).join(" · ") || "–")),
      h("td", { class: "bar" }, bar(im.size, maxIm))))
      : [h("tr", {}, h("td", { colspan: "2" }, empty("No images")))]));
  }

  async function scan() {
    folders.className = "muted";
    folders.textContent = "Scanning the host's disk…";
    let r;
    try { r = await node.get("/disk/folders"); } catch (e) {
      folders.textContent = e instanceof ApiError && e.status === 404 ? "Update this server's agent to scan its folders." : e.message;
      return;
    }
    const maxF = r.folders[0]?.size || 0;
    const row = (f, child) => h("tr", { class: child ? "sub-row" : "" },
      h("td", {}, h("div", { class: "cell-main" }, f.path, f.partial ? h("span", { class: "muted", title: "Some of it could not be read, so it may be larger" }, " · partly read") : null)),
      h("td", { class: "bar" }, bar(f.size, maxF)));
    const body = h("tbody", {});
    for (const f of r.folders.slice(0, 20)) {
      const kids = f.children || [];
      const tr = row(f, false);
      body.append(tr);
      if (kids.length) {
        const kidRows = kids.map(k => row(k, true));
        kidRows.forEach(k => { k.hidden = true; });
        const toggle = h("button", { class: "ghost sm", type: "button", "aria-expanded": "false" }, `${kids.length} inside`);
        toggle.onclick = () => {
          const open = toggle.getAttribute("aria-expanded") !== "true";
          toggle.setAttribute("aria-expanded", String(open));
          kidRows.forEach(k => { k.hidden = !open; });
        };
        tr.firstChild.firstChild.append(" ", toggle);
        body.append(...kidRows);
      }
    }
    const notes = [`Took ${r.seconds.toFixed(0)} s.`];
    if (r.skipped?.length) notes.push(`Left out ${r.skipped.join(", ")}: Docker's own data, broken down above.`);
    notes.push("Other disks mounted on the host are not counted.");
    if (r.timedOut) notes.unshift("The scan stopped after 2 minutes: the sizes are what it had read by then.");
    folders.className = "stack";
    folders.replaceChildren(h("div", { class: "table-wrap" }, h("table", { class: "compare" }, body)), h("div", { class: "muted small" }, notes.join(" ")));
  }

  async function cleanup() {
    let d;
    try { d = await node.get("/docker/storage"); data = d; render(); } catch (e) { fail(e); return; }
    const c = d.cleanup;
    const imgBox = h("input", { type: "checkbox", checked: c.images > 0, disabled: c.images === 0 });
    const cacheBox = h("input", { type: "checkbox", checked: c.buildCache > 0, disabled: c.buildCache === 0 });
    const volBoxes = c.volumes.map(v => [v, h("input", { type: "checkbox", checked: anonVol(v) })]);
    const allBtn = h("button", { class: "ghost sm", type: "button", onclick: () => {
      const on = !volBoxes.every(([, b]) => b.checked);
      volBoxes.forEach(([, b]) => { b.checked = on; });
      update();
    } }, "Select all");
    const go = h("button", { class: "danger solid", type: "button" }, "Clean up");
    const total = h("div", { class: "tile-value" });
    const out = h("div", {});
    const update = () => {
      const vols = volBoxes.filter(([, b]) => b.checked);
      const n = (imgBox.checked ? c.imagesSize : 0) + (cacheBox.checked ? c.buildCache : 0) + vols.reduce((s, [v]) => s + Math.max(v.size, 0), 0);
      total.textContent = `About ${bytes(n)}`;
      go.textContent = vols.length ? `Clean up and delete ${vols.length} volume${vols.length > 1 ? "s" : ""}` : "Clean up";
      go.disabled = !imgBox.checked && !cacheBox.checked && !vols.length;
      allBtn.textContent = volBoxes.every(([, b]) => b.checked) ? "Select none" : "Select all";
    };
    [imgBox, cacheBox, ...volBoxes.map(([, b]) => b)].forEach(b => b.addEventListener("change", update));

    const volSection = c.volumes.length ? h("div", { class: "stack" },
      h("div", { class: "row" }, h("h3", {}, `Unused volumes (${c.volumes.length})`), h("span", { class: "spacer" }), allBtn),
      h("div", { class: "callout critical" }, "A volume holds data, such as a database. No container uses these now, but a project you took down with docker compose down still needs its volumes when you start it again. Unnamed volumes are picked for you; pick named ones only when you know their data is not needed. Deleted volumes cannot be recovered."),
      volBoxes.map(([v, b]) => check(`${v.name} · ${v.size < 0 ? "size unknown" : bytes(v.size)}`, b,
        [v.project ? `compose project ${v.project}` : null, v.created ? `created ${v.created.slice(0, 10)}` : null].filter(Boolean).join(" · ") || null)))
      : h("div", { class: "muted" }, "No unused volumes.");

    const dr = drawer("Clean up server",
      h("div", { class: "muted" }, "Removes only what no container uses, stopped containers included. Running and stopped containers, and the images and volumes they use, are kept."),
      h("div", { class: "stack" },
        check(`Unused images (${c.images})`, imgBox, `Images no container is made from. Docker downloads or builds them again when needed. Up to ${bytes(c.imagesSize)}.`),
        check("Build cache", cacheBox, `Cache that no running build uses. The next build may be slower. ${bytes(c.buildCache)}.`)),
      volSection,
      h("div", { class: "stack" }, h("div", { class: "tile-label" }, "Frees"), total),
      out,
      h("div", { class: "form-actions" }, go));
    update();
    go.onclick = () => busy(go, async () => {
      const body = { images: imgBox.checked, buildCache: cacheBox.checked, volumes: volBoxes.filter(([, b]) => b.checked).map(([v]) => v.name) };
      try {
        const r = await node.post("/docker/cleanup", body);
        toast(`Freed ${bytes(r.reclaimed)}`);
        if (r.errors.length) {
          out.replaceChildren(h("div", { class: "callout warning" }, h("div", {}, "Some items were kept:"), h("ul", {}, r.errors.map(e => h("li", {}, e)))));
        } else dr.close();
      } catch (e) { fail(e); }
      load();
    });
  }

  load();
  return () => {};
}
