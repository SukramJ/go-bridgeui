// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-bridgeui Authors.

package bridgeui

import (
	"os/exec"
	"strings"
	"testing"
)

// themeHarness runs theme.js alone, as a bridge's own page does, and prints the
// mode, the background it set, whether Home Assistant is seen, and what a click
// on the button leaves.
const themeHarness = `
const vm = require("vm"), fs = require("fs");
const src = fs.readFileSync("static/theme.js", "utf8");
function run(name, { ha, dark, saved, button = true }) {
  const props = {}, ready = [], clicks = [], stored = { "bridgeui-theme": saved };
  const root = { dataset: {}, style: { setProperty: (k, v) => (props[k] = v), removeProperty: (k) => delete props[k] } };
  const ctx = vm.createContext({
    MutationObserver: class { observe() {} },
    document: {
      documentElement: root,
      addEventListener: (k, f) => k === "DOMContentLoaded" && ready.push(f),
      getElementById: () => (button ? { addEventListener: (k, f) => clicks.push(f) } : null),
    },
    localStorage: { getItem: (k) => stored[k] || null, setItem: (k, v) => (stored[k] = v) },
    matchMedia: () => ({ matches: !!dark, addEventListener() {} }),
    location: { pathname: ha ? "/api/hassio_ingress/token/pairing.html" : "/pairing.html" },
    addEventListener() {},
  });
  ctx.window = ctx.self = ctx.top = ctx.parent = ctx;
  if (ha) {
    ctx.top = ctx.parent = {
      document: { documentElement: {}, querySelector: () => null },
      getComputedStyle: () => ({ getPropertyValue: (k) => ha[k] || "" }),
    };
  }
  vm.runInContext(src, ctx);
  const first = root.dataset.theme;
  ready.forEach((f) => f());
  clicks.forEach((f) => f());
  console.log([name, first, props["--bg"] || "-", root.dataset.embed || "-", root.dataset.theme, stored["bridgeui-theme"] || "-"].join(" "));
}
run("ha-dark", { ha: { "--primary-background-color": "#111111" } });
run("ha-light", { ha: { "--primary-background-color": "#fafafa" }, dark: true });
run("system-dark", { dark: true });
run("system-light", {});
run("saved", { dark: true, saved: "light" });
run("no-button", { dark: true, button: false });
`

// A page that loads theme.js has its mode before the document is ready: Home
// Assistant's when framed, else the viewer's choice, else the system's.
func TestThemeScript(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	out, err := exec.Command(node, "-e", themeHarness).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	want := strings.Join([]string{
		"ha-dark dark #111111 ha dark -",
		"ha-light light #fafafa ha light -",
		"system-dark dark - - light light",
		"system-light light - - dark dark",
		"saved light - - dark dark",
		"no-button dark - - dark -",
	}, "\n")
	if got := strings.TrimSpace(string(out)); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

// The dashboard loads it in the head and without defer, so that the first frame
// has its colours.
func TestIndexLoadsThemeInHead(t *testing.T) {
	b, err := staticFS.ReadFile("static/index.html")
	if err != nil {
		t.Fatal(err)
	}
	head, _, _ := strings.Cut(string(b), "</head>")
	if !strings.Contains(head, `<script src="theme.js"></script>`) {
		t.Error("index.html does not load theme.js in its head")
	}
}
