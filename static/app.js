// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-bridgeui Authors.
//
// go-bridgeui dashboard logic. Plain ES module-free vanilla JS: load the
// layout + language, the writable items and the configuration once, then
// live-update from the SSE stream. No framework, no build step.
//
// The page is the bridge's data: GET api/ui names the data sections and the
// groups they show, every value arrives with its name and unit, every
// status/config tile with an i18n label. Built-in strings and the bridge's
// own labels come from one merged bundle, i18n/<lang>.json.
"use strict";

const THEME_KEY = "bridgeui-theme";
const DEVICE_KEY = "bridgeui-device";

let I18N = {};
let LANG = "en";
let LOCALE = "en-US";
let LAYOUT = { brand: "", product: "", icon: "", sections: [], system_groups: [] };
let groupSection = {}; // entry group -> section id
let tableSection = {}; // table id -> section id
let subSection = null; // id of the section that shows Entry.sub cards
let items = []; // writable items
let itemsByKey = {};
let latest = { health: {}, snapshot: { devices: [] } };
let selected = null; // selected device id

// ---------- i18n ----------
function t(key) {
  return key in I18N ? I18N[key] : key;
}

// tf looks up key and substitutes {name} placeholders from params.
function tf(key, params) {
  let s = t(key);
  // Replacement is passed as a function, not a string: params[k] may be
  // user-supplied (e.g. a value typed into the write form), and
  // String.replace() would otherwise interpret "$&", "$$", "$1" etc. in a
  // string replacement as special patterns.
  for (const k in params) s = s.replace("{" + k + "}", () => params[k]);
  return s;
}

async function loadI18n(lang) {
  LANG = lang === "de" ? "de" : "en";
  LOCALE = LANG === "de" ? "de-DE" : "en-US";
  document.documentElement.lang = LANG;
  try {
    I18N = await fetchJSON("i18n/" + LANG + ".json");
  } catch (e) {
    I18N = {}; // fall back to raw keys / English HTML defaults
  }
  applyStaticI18n();
}

// applyStaticI18n fills every element carrying a data-i18n / data-i18n-title
// attribute from the loaded bundle. Missing keys leave the HTML default.
function applyStaticI18n() {
  document.querySelectorAll("[data-i18n]").forEach((node) => {
    const key = node.dataset.i18n;
    if (key in I18N) node.textContent = I18N[key];
  });
  document.querySelectorAll("[data-i18n-title]").forEach((node) => {
    const key = node.dataset.i18nTitle;
    if (key in I18N) node.title = I18N[key];
  });
}

// ---------- bootstrap ----------
document.addEventListener("DOMContentLoaded", init);

async function init() {
  selected = storageGet(DEVICE_KEY);
  // Layout and language first, so every section exists and every string
  // is localised before the first frame. Relative URLs (no leading slash)
  // keep the SPA working behind the Home-Assistant ingress path prefix.
  let ui = null;
  try {
    ui = await fetchJSON("api/ui");
  } catch (e) {
    /* render the fixed sections only */
  }
  if (ui) applyLayout(ui.layout || {});
  await loadI18n((ui && ui.language) || "en");
  initNav();
  try {
    indexItems(await fetchJSON("api/items"));
  } catch (e) {
    toast(t("toast.itemsFail") + e.message, "err");
  }
  try {
    setGrid("config-grid", (await fetchJSON("api/config")).map(tileView));
  } catch (e) {
    /* non-critical */
  }
  connectSSE();
  initDiag();
}

// applyLayout brands the page and builds the data sections and their
// navigation entries.
function applyLayout(layout) {
  LAYOUT = Object.assign(LAYOUT, layout);
  document.title = LAYOUT.product ? LAYOUT.product + " · " + LAYOUT.brand : LAYOUT.brand;
  document.getElementById("brand-name").textContent = LAYOUT.brand;
  document.getElementById("brand-product").textContent = LAYOUT.product;
  document.getElementById("brand-icon").textContent = LAYOUT.icon;
  document.getElementById("favicon").href =
    "data:image/svg+xml," + encodeURIComponent(
      "<svg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 24 24'><text y='20' font-size='20'>" +
      LAYOUT.icon + "</text></svg>");

  const host = document.getElementById("data-sections");
  const navControl = document.getElementById("nav-control");
  groupSection = {};
  tableSection = {};
  subSection = null;
  for (const s of LAYOUT.sections || []) {
    for (const g of s.groups || []) groupSection[g] = s.id;
    for (const tb of s.tables || []) tableSection[tb] = s.id;
    if (s.subs && !subSection) subSection = s.id;

    const sec = el("section", "section");
    sec.id = "sec-" + s.id;
    const h2 = el("h2", "section-title", s.title);
    h2.dataset.i18n = s.title;
    sec.appendChild(h2);
    const stack = el("div", "group-stack");
    stack.id = "groups-" + s.id;
    sec.appendChild(stack);
    const tables = el("div", "group-stack");
    tables.id = "tables-" + s.id;
    sec.appendChild(tables);
    host.appendChild(sec);

    const a = el("a", "nav-item", s.nav || s.title);
    a.href = "#sec-" + s.id;
    a.dataset.target = sec.id;
    a.dataset.i18n = s.nav || s.title;
    navControl.before(a);
  }

  // Links to the bridge's own pages follow the fixed entries.
  const nav = document.getElementById("nav");
  for (const l of LAYOUT.links || []) {
    const a = el("a", "nav-item nav-link", l.title);
    a.href = l.href;
    a.dataset.i18n = l.title;
    nav.appendChild(a);
  }
}

function indexItems(list) {
  items = list || [];
  itemsByKey = {};
  for (const it of items) itemsByKey[it.key] = it;
}

// ---------- SSE ----------
const STREAM_RETRY_MS = 5000;
let streamLost = false; // the page shows values from before the loss

function connectSSE() {
  const es = new EventSource("api/events");
  es.addEventListener("update", (ev) => {
    streamDot(true);
    streamLost = false;
    try {
      render(JSON.parse(ev.data));
    } catch (e) {
      /* ignore malformed frame */
    }
  });
  es.onerror = () => {
    streamDot(false);
    streamLost = true;
    renderHeader(latest.health, (latest.snapshot.devices || []).find((d) => d.id === selected));
    // EventSource reconnects by itself after a lost connection only. An HTTP
    // error closes it for good, such as the 502 of a proxy (Home Assistant's
    // Ingress) while the bridge restarts.
    if (es.readyState === EventSource.CLOSED) setTimeout(connectSSE, STREAM_RETRY_MS);
  };
}

// ---------- render ----------
function render(view) {
  latest = {
    health: view.health || {},
    snapshot: view.snapshot || { devices: [] },
  };
  const devices = latest.snapshot.devices || [];
  // Keep the choice while that device exists; otherwise prefer one that
  // has reported over one only known to be unreachable.
  if (!devices.some((d) => d.id === selected)) {
    const first = devices.find((d) => !isZeroTime(d.updated_at)) || devices[0];
    selected = first ? first.id : null;
  }
  const dev = devices.find((d) => d.id === selected) || null;

  renderHeader(latest.health, dev);
  renderChips(devices);
  renderHealth(latest.health);
  renderDevices(devices);
  renderProblems(latest.health.problems || []);
  renderGroups(dev);
  renderTables(dev);
  hideEmptySections();
  renderControls(dev);
  renderDiag();
  loadDiag(false);
  document.getElementById("footer-app").textContent = tf("footer.app", { brand: LAYOUT.brand });
  document.getElementById("last-update").textContent =
    t("footer.updated") + new Date().toLocaleTimeString(LOCALE);
}

function renderHeader(h, dev) {
  const sub = [];
  if (dev && dev.subtitle) sub.push(dev.subtitle);
  if (dev && !isZeroTime(dev.updated_at)) {
    sub.push(tf("group.age", { age: formatAge(ageSeconds(dev.updated_at)) }));
  }
  document.getElementById("device-title").textContent =
    (dev && (dev.title || dev.id)) || LAYOUT.product || LAYOUT.brand;
  document.getElementById("device-sub").textContent = sub.join("  ·  ");
  if (h.version) document.getElementById("version").textContent = "v" + h.version;

  const badge = document.getElementById("conn-badge");
  if (streamLost) {
    badge.className = "badge badge-warn";
    badge.textContent = t("status.lost");
    return;
  }
  const tones = { ok: "badge-ok", degraded: "badge-warn", starting: "badge-neutral" };
  badge.className = "badge " + (tones[h.status] || "badge-neutral");
  badge.textContent = h.status ? t("status." + h.status) : "—";
}

function renderChips(devices) {
  const host = document.getElementById("device-chips");
  host.hidden = devices.length < 2;
  host.innerHTML = "";
  if (host.hidden) return;
  for (const d of devices) {
    const chip = el("button", "chip" + (d.id === selected ? " active" : ""));
    chip.type = "button";
    chip.appendChild(el("span", "dot " + onlineTone(d.online)));
    chip.appendChild(document.createTextNode(d.title && d.title !== d.id ? d.title + " · " + d.id : d.id));
    chip.addEventListener("click", () => {
      selected = d.id;
      storageSet(DEVICE_KEY, d.id);
      render(latest);
    });
    host.appendChild(chip);
  }
}

function renderHealth(h) {
  const tiles = [
    { label: t("health.status"), value: h.status ? t("status." + h.status) : "—", tone: statusTone(h.status) },
    ...(h.tiles || []).map(tileView),
  ];
  if (h.started_at && !isZeroTime(h.started_at)) {
    tiles.push({ label: t("health.uptime"), value: formatUptime(h.uptime_seconds) });
  }
  setGrid("health-grid", tiles);
}

// renderDevices lists every device with its reachability and data age;
// only shown when the bridge serves more than one.
function renderDevices(devices) {
  const card = document.getElementById("devices-card");
  card.hidden = devices.length < 2;
  const host = document.getElementById("device-grid");
  host.innerHTML = "";
  if (card.hidden) return;
  for (const d of devices) {
    const tone = onlineTone(d.online);
    const item = el("div", "status-item" + (tone !== "neutral" ? " tone-" + tone : ""));
    item.appendChild(el("div", "label wrap", d.id));
    const state = d.online === undefined || d.online === null
      ? t("val.unknown")
      : d.online ? t("val.online") : t("val.offline");
    item.appendChild(el("div", "value", state));
    const age = !isZeroTime(d.updated_at)
      ? tf("group.age", { age: formatAge(ageSeconds(d.updated_at)) })
      : t("dev.noReport");
    const title = d.title && d.title !== d.id ? d.title : null;
    item.appendChild(el("div", "label wrap", [title, age].filter(Boolean).join(" · ")));
    host.appendChild(item);
  }
}

function renderProblems(problems) {
  const card = document.getElementById("problems-card");
  const list = document.getElementById("problem-list");
  card.hidden = !problems.length;
  list.innerHTML = "";
  for (const p of problems) {
    const li = el("li");
    const head = el("div", "p-head");
    head.appendChild(el("span", "p-event", t(p.event)));
    const when = new Date(p.at);
    head.appendChild(el("span", "muted", (p.device ? p.device + " · " : "") + when.toLocaleTimeString(LOCALE)));
    li.appendChild(head);
    if (p.detail) li.appendChild(el("span", "p-detail", p.detail));
    list.appendChild(li);
  }
}

// renderGroups buckets the selected device's entries into the layout's
// sections: by group, and entries with a sub-unit by that sub-unit.
function renderGroups(dev) {
  const containers = { system: document.getElementById("system-groups") };
  for (const s of LAYOUT.sections || []) containers[s.id] = document.getElementById("groups-" + s.id);
  for (const c of Object.values(containers)) c.innerHTML = "";
  const entries = (dev && dev.entries) || [];

  const groups = {};
  const subs = {};
  for (const e of entries) {
    if (e.sub && subSection) (subs[e.sub] = subs[e.sub] || []).push(e);
    else (groups[e.group] = groups[e.group] || []).push(e);
  }

  // Section groups in layout order; then the system groups in their
  // order, then whatever no section claims.
  for (const s of LAYOUT.sections || []) {
    for (const g of s.groups || []) {
      if (g in groups) containers[s.id].appendChild(groupCard(groupLabel(g), groups[g], groupAge(dev, g)));
    }
  }
  const sysOrder = (LAYOUT.system_groups || []).filter((g) => g in groups && !(g in groupSection));
  for (const g of Object.keys(groups).sort()) {
    if (!(g in groupSection) && !sysOrder.includes(g)) sysOrder.push(g);
  }
  for (const g of sysOrder) containers.system.appendChild(groupCard(groupLabel(g), groups[g], groupAge(dev, g)));

  if (subSection) {
    const s = LAYOUT.sections.find((x) => x.id === subSection);
    for (const sub of Object.keys(subs).sort()) {
      containers[subSection].appendChild(
        groupCard(tf(s.sub_title || "{sub}", { sub }), subs[sub], groupAge(dev, subs[sub][0].group)));
    }
  }

}

// hideEmptySections hides an optional section the selected device has
// nothing for, and marks an empty mandatory one.
function hideEmptySections() {
  for (const s of LAYOUT.sections || []) {
    const groups = document.getElementById("groups-" + s.id);
    const empty = !groups.children.length && !document.getElementById("tables-" + s.id).children.length;
    const hide = empty && s.optional;
    showSection("sec-" + s.id, !hide);
    if (empty && !hide) groups.innerHTML = `<div class="card empty">${t("group.empty")}</div>`;
  }
}

function showSection(id, show) {
  document.getElementById(id).hidden = !show;
  const nav = document.querySelector('.nav-item[data-target="' + id + '"]');
  if (nav) nav.hidden = !show;
}

// ---------- tables ----------
// renderTables places the selected device's tables into their sections.
// A table's card is kept across updates and only its rows are redrawn, so
// a filter being typed keeps its focus while the values move.
const tableCards = {}; // container id + "/" + table id -> card parts
function renderTables(dev) {
  const seen = new Set();
  for (const tb of (dev && dev.tables) || []) {
    const host = tableSection[tb.id] ? "tables-" + tableSection[tb.id] : "system-tables";
    const id = host + "/" + tb.id;
    seen.add(id);
    let c = tableCards[id];
    if (!c) c = tableCards[id] = tableCard();
    const container = document.getElementById(host);
    // Keep layout order: the section's tables first, in its order.
    if (c.card.parentNode !== container) container.appendChild(c.card);
    fillTable(c, tb);
  }
  for (const id of Object.keys(tableCards)) {
    if (!seen.has(id)) {
      tableCards[id].card.remove();
      delete tableCards[id];
    }
  }
}

function tableCard() {
  const card = el("div", "card table-card");
  const head = el("div", "group-head");
  const title = el("h3");
  const count = el("span", "group-age");
  head.appendChild(title);
  head.appendChild(count);
  const filter = el("input", "table-filter");
  filter.type = "search";
  filter.placeholder = t("table.filter");
  head.appendChild(filter);
  card.appendChild(head);
  const wrap = el("div", "table-wrap");
  const table = el("table", "data-table");
  const thead = el("thead");
  const tbody = el("tbody");
  table.appendChild(thead);
  table.appendChild(tbody);
  wrap.appendChild(table);
  card.appendChild(wrap);
  const c = { card, title, count, filter, thead, tbody, last: null };
  filter.addEventListener("input", () => c.last && fillTable(c, c.last));
  return c;
}

// tableFilterMin is the row count from which a table offers a filter.
const tableFilterMin = 10;

function fillTable(c, tb) {
  c.last = tb;
  c.title.textContent = t(tb.title || tb.id);
  const cols = tb.columns || [];
  const rows = tb.rows || [];
  c.filter.hidden = rows.length < tableFilterMin;

  const sig = JSON.stringify(cols);
  if (c.thead.dataset.sig !== sig) {
    c.thead.dataset.sig = sig;
    c.thead.innerHTML = "";
    const tr = el("tr");
    for (const col of cols) {
      const th = el("th", col.align === "right" ? "num" : null, t(col.label));
      if (col.unit) th.appendChild(el("span", "unit", col.unit));
      tr.appendChild(th);
    }
    c.thead.appendChild(tr);
  }

  const q = c.filter.hidden ? "" : c.filter.value.trim().toLocaleLowerCase(LOCALE);
  c.tbody.innerHTML = "";
  let shown = 0;
  for (const r of rows) {
    const texts = cols.map((col, i) => cellText(col, (r.cells || [])[i]));
    if (q && !texts.some((x) => x.toLocaleLowerCase(LOCALE).includes(q))) continue;
    shown++;
    const tr = el("tr", r.tone ? "tone-" + r.tone : null);
    texts.forEach((x, i) => tr.appendChild(el("td", cols[i].align === "right" ? "num" : null, x)));
    c.tbody.appendChild(tr);
  }
  if (!rows.length) {
    const tr = el("tr");
    const td = el("td", "empty", t("group.empty"));
    td.colSpan = Math.max(1, cols.length);
    tr.appendChild(td);
    c.tbody.appendChild(tr);
  }
  c.count.textContent = shown === rows.length
    ? tf("table.rows", { n: rows.length })
    : tf("table.shown", { n: shown, total: rows.length });
}

function cellText(col, v) {
  if (v === null || v === undefined || v === "") return "–";
  switch (col.format) {
    case "duration":
      return formatUptime(v);
    case "age":
      return formatAge(v);
    case "bitrate":
      return formatBitrate(v);
    case "i18n":
      return t(String(v));
  }
  return fmtValue(v);
}

function formatBitrate(bps) {
  bps = Number(bps) || 0;
  const units = ["bit/s", "kbit/s", "Mbit/s", "Gbit/s"];
  let i = 0;
  while (bps >= 1000 && i < units.length - 1) {
    bps /= 1000;
    i++;
  }
  return bps.toLocaleString(LOCALE, { maximumFractionDigits: i ? 1 : 0 }) + " " + units[i];
}

function groupLabel(g) {
  const key = "group." + g;
  return key in I18N ? I18N[key] : prettify(g);
}

function groupAge(dev, g) {
  if (!dev) return null;
  const at = (dev.group_updated_at && dev.group_updated_at[g]) || dev.updated_at;
  return isZeroTime(at) ? null : ageSeconds(at);
}

function groupCard(label, entries, age) {
  const card = el("div", "card group-card");
  const head = el("div", "group-head");
  head.appendChild(el("h3", null, label));
  if (age !== null) {
    head.appendChild(el("span", "group-age", tf("group.age", { age: formatAge(age) })));
  }
  card.appendChild(head);

  const grid = el("div", "status-grid");
  const sorted = [...entries].sort((a, b) =>
    entryLabel(a).localeCompare(entryLabel(b), LOCALE));
  if (!sorted.length) grid.appendChild(el("div", "empty", "—"));
  for (const e of sorted) grid.appendChild(valueTile(e));
  card.appendChild(grid);
  return card;
}

function valueTile(e) {
  const item = el("div", "status-item" + (e.tone ? " tone-" + e.tone : ""));
  item.appendChild(el("div", "label", entryLabel(e)));
  const v = el("div", "value");
  v.textContent = e.text ? t(e.text) : displayValue(e.key, e.value);
  if (e.unit) {
    const u = el("span", "unit");
    u.textContent = e.unit;
    v.appendChild(u);
  }
  item.appendChild(v);
  return item;
}

function entryLabel(e) {
  return e.name ? t(e.name) : prettify(e.key);
}

// ---------- control (writable items) ----------
// renderControls lists the selected device's writable items. Rows are
// rebuilt only when the device or its item set changes, so a value typed
// into a field survives the live updates in between. A bridge with no
// writable item at all is read-only: it has no control section.
let controlSig = "";
function renderControls(dev) {
  showSection("sec-control", items.length > 0);
  const host = document.getElementById("control-list");
  const values = dev ? currentValues(dev) : {};
  const mine = dev ? items.filter((it) => !it.device || it.device === dev.id) : [];
  const sig = (dev ? dev.id : "") + "|" + mine.map((it) => it.key).join(",");
  if (sig !== controlSig) {
    controlSig = sig;
    host.innerHTML = "";
    if (!mine.length) {
      host.innerHTML = `<div class="empty">${t(dev ? "ctl.none" : "dev.none")}</div>`;
    }
    for (const it of mine) host.appendChild(controlRow(it));
  }
  updateControlValues(values);
}

// currentValues maps a device's entries (no sub-unit entries) by key.
function currentValues(dev) {
  const out = {};
  for (const e of dev.entries || []) {
    if (!e.sub) out[e.key] = e.value;
  }
  return out;
}

function controlRow(it) {
  const row = el("div", "control-row");

  const name = el("div", "c-name");
  name.appendChild(el("strong", null, it.name || it.key));
  const sub = [it.key];
  if (it.unit) sub.push(it.unit);
  if (it.min !== undefined && it.max !== undefined) sub.push(it.min + "–" + it.max);
  if (it.confirm) sub.push(t("ctl.confirmed"));
  name.appendChild(el("small", null, sub.join(" · ")));
  row.appendChild(name);

  const current = el("span", "c-current");
  current.dataset.key = it.key;
  current.textContent = it.component === "button" ? "" : "—";
  row.appendChild(current);

  const ctrls = el("div", "c-ctrls");
  // A button writes its fixed payload (unlock, start fast charging).
  if (it.component === "button") {
    const btn = el("button", "btn", t("btn.press"));
    btn.addEventListener("click", async () => {
      if (!confirmWrite(it, t("btn.press"))) return;
      btn.disabled = true;
      try {
        await writeValue(it, it.payload || "PRESS");
      } finally {
        btn.disabled = false;
      }
    });
    ctrls.appendChild(btn);
    row.appendChild(ctrls);
    return row;
  }
  // A switch renders as an immediate on/off toggle.
  if (it.component === "switch") {
    const toggle = el("input");
    toggle.type = "checkbox";
    toggle.className = "c-switch";
    toggle.dataset.key = it.key;
    toggle.addEventListener("change", async () => {
      const value = toggle.checked;
      if (!confirmWrite(it, t(value ? "val.on" : "val.off"))) {
        toggle.checked = !value;
        return;
      }
      await writeValue(it, value);
    });
    ctrls.appendChild(toggle);
    row.appendChild(ctrls);
    return row;
  }

  let input;
  if (it.options && it.options.length) {
    input = el("select");
    for (const o of it.options) {
      const opt = el("option", null, o.label);
      opt.value = o.value; // what the write path takes
      input.appendChild(opt);
    }
    input.dataset.key = it.key;
    input.className = "c-select";
    input.addEventListener("change", () => (input.dataset.touched = "1"));
  } else {
    input = el("input");
    input.type = "number";
    input.step = it.step !== undefined ? String(it.step) : "any";
    if (it.min !== undefined) input.min = String(it.min);
    if (it.max !== undefined) input.max = String(it.max);
    input.placeholder = it.unit ? tf("ctl.placeholderUnit", { unit: it.unit }) : t("ctl.placeholder");
  }

  const btn = el("button", "btn", t("btn.set"));
  btn.addEventListener("click", () => writeItem(it, input, btn));

  ctrls.appendChild(input);
  ctrls.appendChild(btn);
  row.appendChild(ctrls);
  return row;
}

function updateControlValues(values) {
  document.querySelectorAll(".c-switch[data-key]").forEach((cb) => {
    const k = cb.dataset.key;
    if (k in values) cb.checked = !!values[k];
  });
  // A select follows the device until the user picks something else.
  document.querySelectorAll(".c-select[data-key]").forEach((sel) => {
    const k = sel.dataset.key;
    if (!(k in values) || sel === document.activeElement || sel.dataset.touched) return;
    sel.value = String(values[k]);
  });
  document.querySelectorAll(".c-current[data-key]").forEach((sp) => {
    const k = sp.dataset.key;
    const it = itemsByKey[k];
    if (!(k in values) || (it && it.component === "button")) return;
    if (it && it.component === "switch") {
      sp.textContent = t("ctl.current") + t(values[k] ? "val.on" : "val.off");
      return;
    }
    sp.textContent = t("ctl.current") + displayValue(k, values[k]) + (it && it.unit ? " " + it.unit : "");
  });
}

// writeItem is the input+button flow: validate, confirm, disable, write.
async function writeItem(it, input, btn) {
  const value = input.value;
  if (value === "" || value === null || value === undefined) {
    toast(t("toast.enterValue"), "err");
    return;
  }
  if (!confirmWrite(it, displayValue(it.key, value) + (it.unit ? " " + it.unit : ""))) return;
  btn.disabled = true;
  try {
    await writeValue(it, value);
  } finally {
    btn.disabled = false;
    delete input.dataset.touched;
  }
}

// confirmWrite asks before an item the bridge marks as needing it: it
// changes how the device operates or what it persists.
function confirmWrite(it, shown) {
  if (!it.confirm) return true;
  return window.confirm(tf("ctl.confirm", { name: it.name || it.key, value: shown, device: selected }));
}

// writeValue posts a single write for the selected device and toasts the result.
async function writeValue(it, value) {
  try {
    const res = await fetch("api/write", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ device: selected, key: it.key, value }),
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(data.error || res.statusText);
    toast(tf("toast.set", { key: it.name || it.key, value: displayValue(it.key, value) }), "ok");
  } catch (e) {
    toast(t("toast.errorPrefix") + e.message, "err");
  }
}

// ---------- diagnostics ----------
// The diagnostics section lists the bridge's reports (GET api/reports; a
// 404 means the bridge keeps none and the section stays hidden), opens one
// with its diagnosis and issue actions, and — when the bridge offers
// onboarding — cuts a device profile or runs a learn recording of the
// selected device.
let DIAG = null; // the last GET api/reports, null while unknown or off
let diagOpen = null; // the open report's view: {report, issue, issue_url, issue_inline}
let diagLoadedAt = 0;
let diagLoading = false;

function initDiag() {
  document.getElementById("diag-mark-text").placeholder = t("diag.markText");
  document.getElementById("diag-mark-note").placeholder = t("diag.markNote");
  document.getElementById("diag-profile").addEventListener("click", createProfile);
  document.getElementById("diag-record").addEventListener("click", startRecording);
  document.getElementById("diag-mark-add").addEventListener("click", addMark);
  document.getElementById("diag-mark-text").addEventListener("keydown", (ev) => {
    if (ev.key === "Enter") addMark();
  });
  document.getElementById("diag-record-stop").addEventListener("click", stopRecording);
  loadDiag(true);
}

// loadDiag refreshes the list, at most every five seconds unless forced.
async function loadDiag(force) {
  if (diagLoading || (!force && Date.now() - diagLoadedAt < 5000)) return;
  diagLoading = true;
  diagLoadedAt = Date.now();
  try {
    const res = await fetch("api/reports");
    if (res.status === 404) {
      DIAG = null;
    } else if (res.ok) {
      DIAG = await res.json();
    }
  } catch (e) {
    /* keep the last list */
  } finally {
    diagLoading = false;
  }
  renderDiag();
}

// diagText is a code's, step's or kind's translation, else the report's
// English default.
function diagText(prefix, id, fallback) {
  const key = prefix + id;
  return key in I18N ? I18N[key] : fallback || id;
}

// stepText is the text of one guided step of code: the one written for that
// code, where a step says something of its own there, else the step's.
function stepText(code, step) {
  return diagText("diag.step." + code + ".", step.id, diagText("diag.step.", step.id, step.text));
}

const RESPONSIBILITY_TONES = { none: "badge-ok", user: "badge-warn", environment: "badge-warn", device: "badge-warn", vendor: "badge-warn", bridge: "badge-err" };

function renderDiag() {
  const on = !!DIAG;
  document.getElementById("sec-diag").hidden = !on;
  document.getElementById("nav-diag").hidden = !on;
  if (!on) return;

  const rec = (DIAG.recordings || []).find((r) => r.subject === selected) || null;
  document.getElementById("diag-onboarding").hidden = !(DIAG.onboarding && selected);
  document.getElementById("diag-record").hidden = !!rec;
  document.getElementById("diag-recording").hidden = !rec;
  if (rec) {
    const left = Math.max(0, Math.round((new Date(rec.start).getTime() + rec.limit_ms - Date.now()) / 1000));
    document.getElementById("diag-rec-status").textContent =
      tf("diag.recStatus", { changes: rec.changes, marks: rec.marks, left: formatAge(left) });
  }

  const host = document.getElementById("diag-list");
  host.innerHTML = "";
  const reports = DIAG.reports || [];
  if (!reports.length) {
    host.appendChild(el("p", "muted", t("diag.none")));
    return;
  }
  const table = el("table", "data-table diag-table");
  const head = el("tr");
  for (const k of ["diag.colTime", "diag.colKind", "diag.colDevice", "diag.colDiagnosis", "diag.colWho"]) head.appendChild(el("th", null, t(k)));
  table.appendChild(el("thead")).appendChild(head);
  const body = el("tbody");
  for (const r of reports) {
    const tr = el("tr", r.outcome === "failed" ? "tone-warn" : null);
    tr.tabIndex = 0;
    tr.appendChild(el("td", null, new Date(r.start).toLocaleString(LOCALE)));
    tr.appendChild(el("td", null, diagText("diag.kind.", r.kind, r.kind)));
    tr.appendChild(el("td", null, [r.model, r.subject].filter(Boolean).join(" · ") || "—"));
    tr.appendChild(el("td", null, diagText("diag.code.", r.code, r.summary)));
    const who = el("td");
    who.appendChild(el("span", "badge " + (RESPONSIBILITY_TONES[r.responsibility] || "badge-neutral"), diagText("diag.who.", r.responsibility, r.responsibility)));
    tr.appendChild(who);
    tr.addEventListener("click", () => openReport(r.id));
    tr.addEventListener("keydown", (ev) => ev.key === "Enter" && openReport(r.id));
    body.appendChild(tr);
  }
  table.appendChild(body);
  host.appendChild(table);
}

async function openReport(id) {
  try {
    diagOpen = await fetchJSON("api/reports/" + encodeURIComponent(id));
  } catch (e) {
    toast(t("toast.errorPrefix") + e.message, "err");
    return;
  }
  renderReport();
}

function renderReport() {
  const card = document.getElementById("diag-detail");
  card.innerHTML = "";
  card.hidden = !diagOpen;
  if (!diagOpen) return;
  const r = diagOpen.report;
  const d = r.diagnosis || {};

  const head = el("div", "group-head");
  head.appendChild(el("h3", null, [diagText("diag.kind.", r.kind, r.kind), r.model, r.subject].filter(Boolean).join(" · ")));
  const close = el("button", "ghost-btn", "✕");
  close.type = "button";
  close.title = t("diag.close");
  close.addEventListener("click", () => {
    diagOpen = null;
    renderReport();
  });
  head.appendChild(close);
  card.appendChild(head);

  const summary = el("p", "diag-summary");
  summary.appendChild(el("span", "badge " + (RESPONSIBILITY_TONES[d.responsibility] || "badge-neutral"), diagText("diag.who.", d.responsibility, d.responsibility)));
  summary.appendChild(document.createTextNode(" " + diagText("diag.code.", d.code, d.summary)));
  card.appendChild(summary);
  card.appendChild(el("p", "muted", tf("diag.meta", { code: d.code, time: new Date(r.start).toLocaleString(LOCALE), outcome: r.outcome })));

  if ((d.steps || []).length) {
    card.appendChild(el("h4", null, t("diag.stepsTitle")));
    const ol = el("ol", "diag-steps");
    for (const g of d.steps) ol.appendChild(el("li", null, stepText(d.code, g)));
    card.appendChild(ol);
  }
  if ((d.evidence || []).length || r.error) {
    card.appendChild(el("h4", null, t("diag.evidenceTitle")));
    const ul = el("ul", "diag-evidence");
    for (const e of d.evidence || []) ul.appendChild(el("li", null, e));
    if (r.error) ul.appendChild(el("li", null, r.error));
    card.appendChild(ul);
  }

  const actions = el("div", "diag-actions");
  if (diagOpen.issue_url) {
    const open = el("button", "btn", t("diag.openIssue"));
    open.type = "button";
    // Copy in the click, before anything awaits: a browser grants the
    // clipboard only to the gesture itself.
    open.addEventListener("click", () => {
      if (!diagOpen.issue_inline) copyText(diagOpen.issue, "diag.issuePaste");
      window.open(diagOpen.issue_url, "_blank", "noopener");
    });
    actions.appendChild(open);
  }
  const copy = el("button", diagOpen.issue_url ? "ghost-btn" : "btn", t("diag.copyIssue"));
  copy.type = "button";
  copy.addEventListener("click", () => copyText(diagOpen.issue, "diag.copied"));
  actions.appendChild(copy);
  for (const [file, label] of [["public.json", "diag.downloadPublic"], ["full.json", "diag.downloadFull"]]) {
    const a = el("a", "ghost-btn", t(label));
    a.href = "api/reports/" + encodeURIComponent(r.id) + "/" + file;
    a.setAttribute("download", r.id + "-" + file);
    actions.appendChild(a);
  }
  card.appendChild(actions);
  card.appendChild(el("p", "muted hint", t(diagOpen.issue_url && !diagOpen.issue_inline ? "diag.pasteHint" : "diag.fullHint")));
  card.scrollIntoView({ behavior: "smooth", block: "nearest" });
}

function copyText(text, okKey) {
  if (!navigator.clipboard) {
    toast(t("diag.copyFailed"), "err");
    return;
  }
  navigator.clipboard.writeText(text).then(
    () => toast(t(okKey), "ok"),
    () => toast(t("diag.copyFailed"), "err"),
  );
}

async function postJSON(url, body) {
  const res = await fetch(url, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body || {}),
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(data.error || res.statusText);
  return data;
}

async function createProfile() {
  const btn = document.getElementById("diag-profile");
  btn.disabled = true;
  try {
    const { id } = await postJSON("api/reports", { kind: "device", device: selected });
    await loadDiag(true);
    await openReport(id);
  } catch (e) {
    toast(t("toast.errorPrefix") + e.message, "err");
  } finally {
    btn.disabled = false;
  }
}

function activeRecording() {
  return ((DIAG && DIAG.recordings) || []).find((r) => r.subject === selected) || null;
}

async function startRecording() {
  try {
    await postJSON("api/recordings", { device: selected });
    toast(t("diag.recording"), "ok");
  } catch (e) {
    toast(t("toast.errorPrefix") + e.message, "err");
  }
  await loadDiag(true);
}

async function addMark() {
  const rec = activeRecording();
  const text = document.getElementById("diag-mark-text");
  const note = document.getElementById("diag-mark-note");
  if (!rec || !text.value.trim()) {
    toast(t("diag.markEmpty"), "err");
    return;
  }
  try {
    await postJSON("api/recordings/" + encodeURIComponent(rec.id) + "/mark", { text: text.value, note: note.value });
    text.value = "";
    note.value = "";
    toast(t("diag.marked"), "ok");
  } catch (e) {
    toast(t("toast.errorPrefix") + e.message, "err");
  }
  await loadDiag(true);
}

async function stopRecording() {
  const rec = activeRecording();
  if (!rec) return;
  try {
    const { id } = await postJSON("api/recordings/" + encodeURIComponent(rec.id) + "/stop");
    await loadDiag(true);
    await openReport(id);
  } catch (e) {
    toast(t("toast.errorPrefix") + e.message, "err");
    await loadDiag(true);
  }
}

// ---------- small helpers ----------
// tileView renders a status/config tile from the API: label and value text
// localised, value formatted.
function tileView(tile) {
  const value = tile.text ? t(tile.text) : fmtValue(tile.value);
  return { label: t(tile.label), value: tile.sub ? value + "  ·  " + tile.sub : value, tone: tile.tone || null };
}

// displayValue renders a value, showing a select's option value as its label.
function displayValue(key, v) {
  const it = itemsByKey[key];
  if (it && it.options && v !== null && v !== undefined) {
    const o = it.options.find((o) => o.value === String(v));
    if (o) return o.label;
  }
  return fmtValue(v);
}

function fmtValue(v) {
  if (v === null || v === undefined || v === "") return "–";
  if (typeof v === "boolean") return v ? t("val.yes") : t("val.no");
  if (typeof v === "number") {
    if (Number.isInteger(v)) return v.toLocaleString(LOCALE);
    return v.toLocaleString(LOCALE, { maximumFractionDigits: 2 });
  }
  return String(v);
}

function statusTone(s) {
  return { ok: "ok", degraded: "warn" }[s] || null;
}

function onlineTone(online) {
  if (online === undefined || online === null) return "neutral";
  return online ? "ok" : "err";
}

function setGrid(id, tiles) {
  const host = document.getElementById(id);
  host.innerHTML = "";
  for (const it of tiles) {
    const item = el("div", "status-item" + (it.tone ? " tone-" + it.tone : ""));
    item.appendChild(el("div", "label", it.label));
    item.appendChild(el("div", "value", it.value));
    host.appendChild(item);
  }
}

function isZeroTime(iso) {
  return !iso || iso.startsWith("0001-01-01");
}

function ageSeconds(iso) {
  return Math.max(0, (Date.now() - new Date(iso).getTime()) / 1000);
}

function formatUptime(sec) {
  sec = Number(sec) || 0;
  const d = Math.floor(sec / 86400);
  const h = Math.floor((sec % 86400) / 3600);
  const m = Math.floor((sec % 3600) / 60);
  if (d) return `${d} d ${h} h`;
  if (h) return `${h} h ${m} min`;
  if (m) return `${m} min`;
  return `${Math.floor(sec)} s`;
}

function formatAge(sec) {
  sec = Math.max(0, Math.floor(Number(sec) || 0));
  if (sec < 60) return sec + " s";
  if (sec < 3600) return Math.floor(sec / 60) + " min";
  return Math.floor(sec / 3600) + " h";
}

function prettify(key) {
  return String(key)
    .replace(/^.*\//, "")
    .replace(/[_\-]+/g, " ")
    .replace(/\b\w/g, (c) => c.toUpperCase());
}

function el(tag, cls, text) {
  const e = document.createElement(tag);
  if (cls) e.className = cls;
  if (text !== undefined && text !== null) e.textContent = text;
  return e;
}

async function fetchJSON(url) {
  const res = await fetch(url);
  if (!res.ok) throw new Error(res.status + " " + res.statusText);
  return res.json();
}

// storageGet / storageSet keep per-viewer conveniences; a browser without
// storage (private window, blocked site data) simply forgets them.
function storageGet(key) {
  try {
    return localStorage.getItem(key);
  } catch (e) {
    return null;
  }
}

function storageSet(key, value) {
  try {
    localStorage.setItem(key, value);
  } catch (e) {
    /* not persisted */
  }
}

let toastTimer = null;
function toast(msg, kind) {
  const box = document.getElementById("toast");
  box.textContent = msg;
  box.className = "toast " + (kind || "ok");
  box.hidden = false;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => (box.hidden = true), 3500);
}

function streamDot(live) {
  document.getElementById("stream-dot").classList.toggle("live", !!live);
}

// ---------- nav ----------
function initNav() {
  const navItems = [...document.querySelectorAll(".nav-item")];
  const sections = navItems
    .map((i) => document.getElementById(i.dataset.target))
    .filter(Boolean);
  const obs = new IntersectionObserver(
    (entries) => {
      for (const e of entries) {
        if (e.isIntersecting) {
          navItems.forEach((i) =>
            i.classList.toggle("active", i.dataset.target === e.target.id));
        }
      }
    },
    { rootMargin: "-40% 0px -55% 0px" }
  );
  sections.forEach((s) => obs.observe(s));
}

// ---------- theme ----------
// Standalone the page carries Home Assistant's default light and dark
// palettes (app.css) and follows the viewer's saved choice, else the
// system preference. Inside Home Assistant's Ingress frame it mirrors HA's
// live theme instead: HA's CSS variables are read off the parent document
// and copied onto the page's own tokens, light/dark follows HA's
// background, and the toggle is hidden — HA owns that choice.

// The path the Supervisor serves an add-on's Ingress under
// (/api/hassio_ingress/<token>/…).
const HA_INGRESS_SEGMENT = "/api/hassio_ingress/";

// HA_TOKENS maps each of the page's tokens onto the Home Assistant
// variables it mirrors; the first non-empty one wins. A token HA does not
// provide keeps the app.css default for the derived light/dark mode.
const HA_TOKENS = [
  ["--bg", ["--primary-background-color"]],
  ["--bg-elev", ["--card-background-color", "--ha-card-background"]],
  ["--card", ["--card-background-color", "--ha-card-background"]],
  ["--text", ["--primary-text-color"]],
  ["--text-soft", ["--secondary-text-color"]],
  ["--card-border", ["--divider-color"]],
  ["--sidebar", ["--sidebar-background-color"]],
  ["--input-bg", ["--input-fill-color", "--secondary-background-color"]],
  ["--primary", ["--primary-color"]],
  ["--on-primary", ["--text-primary-color"]],
  ["--ok", ["--success-color"]],
  ["--warn", ["--warning-color"]],
  ["--err", ["--error-color"]],
  ["--radius-card", ["--ha-card-border-radius"]],
  ["--card-shadow", ["--ha-card-box-shadow"]],
  ["--font", ["--ha-font-family-body", "--primary-font-family", "--paper-font-body1_-_font-family"]],
];

function initTheme() {
  try {
    if (startHATheme()) return;
  } catch (e) {
    /* not provably Home Assistant — standalone */
  }
  initStandaloneTheme();
}

function initStandaloneTheme() {
  const root = document.documentElement;
  let media = null;
  try {
    media = window.matchMedia("(prefers-color-scheme: dark)");
  } catch (e) {
    /* no media queries — light */
  }
  const system = () => (media && media.matches ? "dark" : "light");
  const saved = () => {
    const v = storageGet(THEME_KEY);
    return v === "light" || v === "dark" ? v : null;
  };
  root.dataset.theme = saved() || system();
  if (media) {
    try {
      // Follow a system switch until the viewer picks a mode.
      media.addEventListener("change", () => {
        if (!saved()) root.dataset.theme = system();
      });
    } catch (e) {
      /* older engine without MediaQueryList events */
    }
  }
  const toggle = document.getElementById("theme-toggle");
  if (toggle) {
    toggle.addEventListener("click", () => {
      const cur = root.dataset.theme === "light" ? "dark" : "light";
      root.dataset.theme = cur;
      storageSet(THEME_KEY, cur);
    });
  }
}

// The theme bridge works as that of the sister project go-fabric-ui
// (ui/src/lib/theme/ha-bridge.ts): the same detection, the same copy of the
// CSS variables.

// haParentRoot returns Home Assistant's document element when the page is
// framed by HA, detected positively: framed, with a readable same-origin
// parent, and either served under the Ingress path or that parent being
// HA's frontend (<home-assistant>). A cross-origin or unknown framing host
// gives null.
function haParentRoot() {
  try {
    if (window.self === window.top) return null;
    const doc = window.parent.document; // throws when cross-origin
    const ingress = window.location.pathname.includes(HA_INGRESS_SEGMENT);
    if (ingress || doc.querySelector("home-assistant") !== null) return doc.documentElement;
  } catch (e) {
    /* cross-origin or unreadable parent */
  }
  return null;
}

// startHATheme mirrors HA's theme and keeps it in step; false (and nothing
// changed) when the page is not in HA or the first read fails.
function startHATheme() {
  const parentRoot = haParentRoot();
  if (!parentRoot) return false;
  const parentWin = window.parent;
  if (!applyHATheme(parentWin, parentRoot)) return false;
  document.documentElement.dataset.embed = "ha";
  const reapply = () => applyHATheme(parentWin, parentRoot);
  try {
    // HA writes a theme switch onto its root element's inline style; its
    // class is watched as well.
    new MutationObserver(reapply).observe(parentRoot, {
      attributes: true,
      attributeFilter: ["style", "class"],
    });
  } catch (e) {
    /* focus and visibility below still catch a change */
  }
  window.addEventListener("focus", reapply);
  document.addEventListener("visibilitychange", reapply);
  return true;
}

// applyHATheme copies HA's current variables onto the page's tokens and
// derives light/dark from HA's background. On any failure the last good
// values stay and false is returned.
function applyHATheme(parentWin, parentRoot) {
  try {
    const cs = parentWin.getComputedStyle(parentRoot);
    const read = (name) => cs.getPropertyValue(name).trim();
    const style = document.documentElement.style;
    let mode = null;
    const rgb = parseColor(read("--primary-background-color") || cs.backgroundColor);
    if (rgb) mode = isDark(rgb) ? "dark" : "light";
    const values = HA_TOKENS.map(([token, vars]) => {
      let value = "";
      for (const v of vars) {
        value = read(v);
        if (value) break;
      }
      return [token, value];
    });
    // Write only after every read succeeded, so a parent that turns
    // unreadable mid-way leaves no half-applied theme.
    if (mode) {
      document.documentElement.dataset.theme = mode;
      style.colorScheme = mode;
    }
    for (const [token, value] of values) {
      if (value) style.setProperty(token, value);
      else style.removeProperty(token); // HA dropped it: back to the default
    }
    return true;
  } catch (e) {
    return false;
  }
}

// isDark reports whether light text reads better than dark text on the
// background: below a relative luminance of about 0.18 white text has the
// higher WCAG contrast.
function isDark([r, g, b]) {
  const lin = (c) => {
    c /= 255;
    return c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4;
  };
  return 0.2126 * lin(r) + 0.7152 * lin(g) + 0.0722 * lin(b) < 0.179;
}

// parseColor turns a CSS colour into [r, g, b], or null for a transparent
// or unparsable one. Hex and rgb()/rgba() are read directly; anything else
// (a named colour, hsl()) goes through a canvas, which normalises it.
function parseColor(value) {
  if (!value) return null;
  let rgb = parseRGB(value);
  if (rgb === undefined) {
    try {
      const ctx = document.createElement("canvas").getContext("2d");
      ctx.fillStyle = "#010203"; // a sentinel an invalid value leaves in place
      ctx.fillStyle = value;
      rgb = ctx.fillStyle === "#010203" && value.trim() !== "#010203" ? null : parseRGB(ctx.fillStyle);
    } catch (e) {
      rgb = null;
    }
  }
  return rgb || null;
}

// parseRGB reads #rgb, #rgba, #rrggbb, #rrggbbaa and rgb()/rgba() in comma
// or space syntax. undefined means "not one of those", null "transparent".
function parseRGB(value) {
  const v = value.trim().toLowerCase();
  let m = /^#([0-9a-f]{3,4}|[0-9a-f]{6}|[0-9a-f]{8})$/.exec(v);
  if (m) {
    let h = m[1];
    if (h.length <= 4) h = [...h].map((c) => c + c).join("");
    const n = (i) => parseInt(h.slice(i, i + 2), 16);
    if (h.length === 8 && n(6) === 0) return null;
    return [n(0), n(2), n(4)];
  }
  m = /^rgba?\(\s*([\d.]+%?)[\s,]+([\d.]+%?)[\s,]+([\d.]+%?)(?:\s*[,/]\s*([\d.]+%?))?\s*\)$/.exec(v);
  if (m) {
    const ch = (s) => (s.endsWith("%") ? (parseFloat(s) * 255) / 100 : parseFloat(s));
    if (m[4] !== undefined && parseFloat(m[4]) === 0) return null;
    return [ch(m[1]), ch(m[2]), ch(m[3])];
  }
  return undefined;
}

// The script sits at the end of <body>: run the theme before the first
// paint rather than on DOMContentLoaded, so the page never flashes the
// wrong mode.
initTheme();
