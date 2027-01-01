// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-bridgeui Authors.
//
// A stand-in for the browser that runs static/app.js with a clock of its own,
// for page_test.go: page(api, store) with the answers of fetch by URL
// (undefined: the request fails) and the local storage.
"use strict";
const vm = require("vm"), fs = require("fs");
function page(api, store) {
  const nodes = {}, streams = [], timers = new Map(); let now = Date.now(), n = 0, docOn = {};
  const node = () => ({
    classList: { toggle() {}, add() {}, remove() {}, contains: () => false }, dataset: {}, style: {}, children: [], hidden: false,
    appendChild(c) { this.children.push(c); }, append() {}, before() {}, addEventListener() {}, setAttribute() {}, querySelector: () => null,
    querySelectorAll: () => [], replaceChildren() {}, remove() {}, textContent: "", className: "",
  });
  class EventSource {
    constructor() { this.on = {}; this.readyState = 1; streams.push(this); }
    addEventListener(k, f) { this.on[k] = f; }
    close() { this.readyState = 2; this.closed = true; }
  }
  EventSource.CLOSED = 2;
  const document = Object.assign(node(), {
    getElementById: (id) => (nodes[id] ||= node()), createElement: node, createTextNode: node, documentElement: node(), body: node(),
    addEventListener: (k, f) => { docOn[k] = f; },
  });
  class FakeDate extends Date { constructor(...a) { a.length ? super(...a) : super(now); } static now() { return now; } }
  const ctx = vm.createContext({
    document, EventSource, console, Date: FakeDate,
    setTimeout: (f, ms) => { timers.set(++n, { f, at: now + (ms || 0) }); return n; }, clearTimeout: (id) => timers.delete(id),
    fetch: async (u) => { const r = api(u); if (r === undefined) throw new Error("down"); return { ok: true, status: 200, json: async () => r }; },
    localStorage: { getItem: (k) => (store || {})[k] ?? null, setItem(k, v) { (store ||= {})[k] = v; } },
    matchMedia: () => ({ matches: false, addEventListener() {} }), navigator: {}, location: {},
  });
  ctx.IntersectionObserver = class { observe() {} disconnect() {} };
  ctx.window = ctx; ctx.parent = ctx; ctx.addEventListener = () => {};
  vm.runInContext(fs.readFileSync("static/app.js", "utf8"), ctx);
  const settle = async () => { for (let i = 0; i < 50; i++) await new Promise((r) => setImmediate(r)); };
  return {
    streams, nodes, settle, docOn,
    get: (x) => vm.runInContext(x, ctx),
    async tick(ms) { const end = now + ms; for (;;) { let next = null; for (const [id, t] of timers) if (t.at <= end && (!next || t.at < next[1].at)) next = [id, t]; if (!next) break; timers.delete(next[0]); now = Math.max(now, next[1].at); next[1].f(); await settle(); } now = end; },
    async frame(devices, more) { streams.at(-1).on.update({ data: JSON.stringify(Object.assign({ health: { status: "ok" }, snapshot: { devices } }, more)) }); await settle(); },
  };
}
module.exports = page;
