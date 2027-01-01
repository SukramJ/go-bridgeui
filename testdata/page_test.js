// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-bridgeui Authors.
//
// What a page that stays open does when the bridge restarts, is updated or
// falls silent. Run by page_test.go from the module's root.
"use strict";
const assert = require("assert");
const page = require("./page.js");

const at = "2026-12-01T00:00:00Z";
const d = (id, ...keys) => ({ id, updated_at: at, entries: keys.map((key) => ({ key, value: 1 })), tables: [] });
const api = (more) => (u) => Object.assign({
  "api/ui": { language: "en", layout: { brand: "B", sections: [{ id: "now", title: "Now" }] } },
  "i18n/en.json": { "status.ok": "OK" }, "api/items": [], "api/config": [], "api/reports": { reports: [] },
}, more)[u];
const open = async (a, store) => {
  const p = page(a, store);
  await p.get("init()");
  await p.settle();
  return p;
};

const tests = {
  async "a device that reports later gets its controls"() {
    const more = {};
    const p = await open(api(more));
    await p.frame([d("A")], { rev: "1" });
    assert.equal(p.get("items.length"), 0);
    more["api/items"] = [{ key: "k", component: "switch", device: "A" }];
    await p.frame([d("A", "k")], { rev: "2" });
    assert.equal(p.get("items.length"), 1);
  },
  async "items that could not be loaded are asked for again"() {
    const more = { "api/items": undefined };
    const p = await open(api(more));
    await p.frame([d("A")], { rev: "1" });
    more["api/items"] = [{ key: "k", component: "switch" }];
    await p.frame([d("A")], { rev: "1" });
    assert.equal(p.get("items.length"), 1);
  },
  async "a page opened during a restart gets its layout and texts"() {
    let down = true;
    const p = await open((u) => (down ? undefined : api()(u)));
    down = false;
    await p.frame([d("A")], { rev: "1" });
    await p.frame([d("A")], { rev: "1" });
    assert.equal(p.get("LAYOUT.brand"), "B");
    assert.equal(p.get("t('status.ok')"), "OK");
    assert.equal(p.nodes["data-sections"].children.length, 1);
  },
  async "the chosen device comes back"() {
    const p = await open(api(), { "bridgeui-device": "B" });
    await p.frame([d("A"), d("B")]);
    assert.equal(p.get("selected"), "B");
    await p.frame([]);
    await p.frame([d("A")]);
    assert.equal(p.get("selected"), "A");
    await p.frame([d("A"), d("B")]);
    assert.equal(p.get("selected"), "B");
  },
  async "so does the one shown without a choice"() {
    const p = await open(api());
    await p.frame([d("A"), d("B")]);
    await p.frame([d("B")]);
    await p.frame([d("A"), d("B")]);
    assert.equal(p.get("selected"), "A");
  },
  async "but not while another one is operated"() {
    const p = await open(api(), { "bridgeui-device": "B" });
    await p.frame([d("A")]);
    await p.get('writeValue({ key: "k" }, 1)');
    await p.frame([d("A"), d("B")]);
    assert.equal(p.get("selected"), "A");
  },
  // A proxy that ends the stream with an HTTP error, as Home Assistant's Ingress
  // does while the bridge restarts, closes it for good; a lost connection the
  // browser restores itself.
  async "a stream closed for good is opened again"() {
    const p = await open(api());
    const badge = () => p.nodes["conn-badge"].textContent;
    await p.frame([d("A")]);
    p.streams[0].readyState = 0;
    p.streams[0].onerror();
    assert.equal(badge(), "status.lost");
    await p.frame([d("A")]);
    assert.equal(badge(), "OK");
    p.streams[0].readyState = 2;
    p.streams[0].onerror();
    assert.equal(badge(), "status.lost");
    assert.equal(p.streams.length, 1);
    await p.tick(5000);
    assert.equal(p.streams.length, 2);
    await p.frame([d("A")]);
    assert.equal(badge(), "OK");
    await p.tick(19000);
    assert.equal(p.streams.length, 2);
  },
  async "silence is a loss"() {
    const p = await open(api());
    for (let i = 0; i < 12; i++) {
      await p.frame([d("A")]);
      await p.tick(5000);
    }
    assert.equal(p.streams.length, 1);
    assert.equal(p.nodes["conn-badge"].textContent, "OK");
    await p.tick(20000);
    assert.equal(p.nodes["conn-badge"].textContent, "status.lost");
    assert.equal(p.streams.length, 2);
    assert.ok(p.streams[0].closed);
    await p.frame([d("A")]);
    assert.equal(p.nodes["conn-badge"].textContent, "OK");
  },
  async "an update is announced"() {
    const p = await open(api());
    await p.frame([d("A")], { page: "1" });
    assert.ok(p.nodes["update-note"].hidden);
    await p.frame([d("A")], { page: "2" });
    assert.equal(p.nodes["update-note"].hidden, false);
  },
  async "ages are by the bridge's clock"() {
    const p = await open(api());
    await p.frame([d("A")], { now: "2026-12-01T00:10:00Z" });
    assert.equal(Math.round(p.get(`ageSeconds("${at}")`)), 600);
  },
  async "a frame that cannot be drawn is no live page"() {
    const p = await open(api());
    console.error = () => {};
    await p.frame([d("A"), null]);
    assert.equal(p.nodes["conn-badge"].textContent, "status.broken");
    await p.frame([d("A")]);
    assert.equal(p.nodes["conn-badge"].textContent, "OK");
  },
};

(async () => {
  let failed = 0;
  for (const [name, run] of Object.entries(tests)) {
    try {
      await run();
    } catch (e) {
      failed++;
      console.log(name + ": " + e.message);
    }
  }
  process.exit(failed ? 1 : 0);
})();
