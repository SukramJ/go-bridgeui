// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-bridgeui Authors.

package bridgeui

import (
	"os/exec"
	"strings"
	"testing"
)

// streamHarness runs app.js with a stand-in for the page and for EventSource,
// ends the stream with an HTTP error, as a proxy does while the bridge
// restarts, and then lets the next connection deliver a frame.
const streamHarness = `
const vm = require("vm"), fs = require("fs");
const nodes = {}, streams = [], timers = [];
const node = () => ({
  classList: { toggle() {}, add() {}, remove() {}, contains: () => false }, dataset: {}, style: {}, children: [],
  appendChild() {}, append() {}, addEventListener() {}, setAttribute() {}, querySelector: () => null,
  querySelectorAll: () => [], replaceChildren() {}, remove() {}, textContent: "", className: "",
});
class EventSource {
  constructor() { this.on = {}; this.readyState = 1; streams.push(this); }
  addEventListener(k, f) { this.on[k] = f; }
}
EventSource.CLOSED = 2;
const document = Object.assign(node(), {
  getElementById: (id) => (nodes[id] ||= node()), createElement: node, createTextNode: node, documentElement: node(), body: node(),
});
const ctx = vm.createContext({
  document, EventSource, console, setTimeout: (f) => timers.push(f), clearTimeout() {},
  fetch: () => new Promise(() => {}), localStorage: { getItem: () => null, setItem() {} },
  matchMedia: () => ({ matches: false, addEventListener() {} }), navigator: {}, location: {},
});
ctx.window = ctx; ctx.parent = ctx; ctx.addEventListener = () => {};
vm.runInContext(fs.readFileSync("static/app.js", "utf8"), ctx);
const badge = () => nodes["conn-badge"].textContent;
const frame = JSON.stringify({ health: { status: "ok" }, snapshot: { devices: [] } });
const say = (what) => console.log(what + ": streams " + streams.length + ", timers " + timers.length + ", badge " + badge());

ctx.connectSSE();
streams[0].on.update({ data: frame });
say("live");
streams[0].readyState = 0; // the browser is reconnecting by itself
streams[0].onerror();
say("dropped");
streams[0].on.update({ data: frame });
say("back");
streams[0].readyState = EventSource.CLOSED;
streams[0].onerror();
say("closed");
timers.shift()();
streams[1].on.update({ data: frame });
say("again");
`

// A stream that a proxy ended with an HTTP error is opened again, and the page
// does not call old values connected meanwhile.
func TestStreamReconnects(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("needs node")
	}
	out, err := exec.Command(node, "-e", streamHarness).CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	want := `live: streams 1, timers 0, badge status.ok
dropped: streams 1, timers 0, badge status.lost
back: streams 1, timers 0, badge status.ok
closed: streams 1, timers 1, badge status.lost
again: streams 2, timers 0, badge status.ok`
	if got := strings.TrimSpace(string(out)); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}
