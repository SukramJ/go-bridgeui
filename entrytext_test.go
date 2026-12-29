// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-bridgeui Authors.

package bridgeui

import (
	"os/exec"
	"strings"
	"testing"
)

// tileHarness renders data tiles with app.js and a stand-in for the page.
const tileHarness = `
const vm = require("vm"), fs = require("fs");
const node = () => ({
  classList: { toggle() {}, add() {}, remove() {}, contains: () => false }, dataset: {}, style: {}, children: [],
  appendChild(c) { this.children.push(c); }, append() {}, addEventListener() {}, setAttribute() {}, querySelector: () => null,
  querySelectorAll: () => [], replaceChildren() {}, remove() {}, textContent: "", className: "",
});
const document = Object.assign(node(), { getElementById: node, createElement: node, createTextNode: node, documentElement: node(), body: node() });
const ctx = vm.createContext({
  document, console, setTimeout() {}, clearTimeout() {}, EventSource: class { addEventListener() {} },
  fetch: () => new Promise(() => {}), localStorage: { getItem: () => null, setItem() {} },
  matchMedia: () => ({ matches: false, addEventListener() {} }), navigator: {}, location: {},
});
ctx.window = ctx; ctx.parent = ctx; ctx.addEventListener = () => {};
vm.runInContext(fs.readFileSync("static/app.js", "utf8"), ctx);
vm.runInContext('I18N = { "state.free": "Unlimited" }', ctx);
for (const e of [{ key: "s", value: "free", text: "state.free" }, { key: "s", value: "free" }]) {
  console.log(ctx.valueTile(e).children[1].textContent);
}
`

// A data tile shows Entry.Text, translated, instead of the value.
func TestEntryText(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("needs node")
	}
	out, err := exec.Command(node, "-e", tileHarness).CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got, want := strings.TrimSpace(string(out)), "Unlimited\nfree"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
