// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-bridgeui Authors.

package bridgeui

import (
	"os/exec"
	"strings"
	"testing"
)

// namesHarness renders one device whose texts are names every JavaScript
// object has, with a small stand-in for the page, and prints the texts shown.
const namesHarness = `
const vm = require("vm"), fs = require("fs");
const nodes = {};
class Node {
  constructor(text) {
    Object.assign(this, { children: [], dataset: {}, style: {}, own: text || "", hidden: false, className: "" });
    this.classList = { toggle() {} };
  }
  set textContent(v) { this.own = String(v); this.children = []; }
  get textContent() { return this.own + this.children.map((c) => c.textContent).join("|"); }
  set innerHTML(v) { this.own = v; this.children = []; }
  appendChild(c) { c.parentNode = this; this.children.push(c); return c; }
  before() {} addEventListener() {} setAttribute() {} remove() {}
}
const bundle = JSON.parse(fs.readFileSync("static/i18n/en.json", "utf8"));
const document = {
  getElementById: (id) => (nodes[id] ||= new Node()), createElement: () => new Node(), createTextNode: (s) => new Node(s),
  documentElement: new Node(), addEventListener() {}, querySelector: () => null, querySelectorAll: () => [],
};
const ctx = vm.createContext({
  document, console, setTimeout() {}, clearTimeout() {}, localStorage: { getItem: () => null, setItem() {} },
  fetch: async () => ({ ok: true, status: 200, json: async () => bundle }),
});
ctx.window = ctx;
vm.runInContext(fs.readFileSync("static/app.js", "utf8"), ctx);
(async () => {
  ctx.applyLayout({ sections: [{ id: "data", title: "Data", groups: ["now"], subs: true, sub_title: "Pack {sub}" }] });
  await ctx.loadI18n("en");
  ctx.indexItems([]);
  const names = ["constructor", "toString", "__proto__"];
  const entries = names.flatMap((n) => [
    { group: "now", key: n, value: 1, name: n },
    { group: n, key: "level", value: 2 },
    { group: "now", sub: n, key: "level", value: 3 },
  ]);
  const tables = names.map((n) => ({ id: n, columns: [{ label: n }], rows: [] }));
  ctx.render({ health: { status: "ok" }, snapshot: { devices: [{
    id: "d", updated_at: "2026-01-02T03:04:05Z", group_updated_at: { now: "2026-01-02T03:04:05Z" }, entries, tables,
  }] } });
  const title = (c) => c.children[0].children[0].textContent;
  const labels = (c) => c.children[1].children.map((x) => x.textContent).join(",");
  for (const id of ["groups-data", "system-groups"]) {
    for (const c of nodes[id].children) console.log(id + ": " + title(c) + ": " + labels(c));
  }
  console.log("tables: " + nodes["system-tables"].children.map(title).join(","));
})().catch((e) => { console.log(e.stack); process.exit(1); });
`

// A device, network or battery may be called like a built-in property of a
// JavaScript object; the page shows it as any other name.
func TestPageShowsAnyName(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("needs node")
	}
	out, err := exec.CommandContext(t.Context(), node, "-e", namesHarness).CombinedOutput() //nolint:gosec // G204: node from PATH, our own script
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	want := `groups-data: Now: __proto__|1,constructor|1,toString|1
groups-data: Pack __proto__: Level|3
groups-data: Pack constructor: Level|3
groups-data: Pack toString: Level|3
system-groups:  Proto : Level|2
system-groups: Constructor: Level|2
system-groups: ToString: Level|2
tables: constructor,toString,__proto__`
	if got := strings.TrimSpace(string(out)); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}
