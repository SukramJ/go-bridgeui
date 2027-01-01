# CLAUDE.md — AI Assistant Guide for go-bridgeui

## Project Overview

**go-bridgeui** is the embedded web dashboard of the `go-*2mqtt` bridges
(go-mtec2mqtt, go-zendure2mqtt, go-keba2mqtt, go-daikin2mqtt,
go-unifi2mqtt, go-homeconnect2mqtt, go-eebus2mqtt): one HTTP server and one
vanilla single-page app, maintained once and embedded by every bridge. It
is a **library module**: no `main` package, no binaries, no Docker image.

A bridge implements `bridgeui.Backend` as an adapter over its own state,
describes its page with a `bridgeui.Layout`, adds its own labels as
translations, and calls `bridgeui.New(opts, backend).Run(ctx)`. The UI
started as go-mtec2mqtt's, was extended for several devices in
go-zendure2mqtt 0.13.0, and was extracted here.

## Key Characteristics

- **Language**: Go 1.27+ (see `go.mod`).
- **Module path**: `github.com/SukramJ/go-bridgeui`, package `bridgeui`.
- **License: MIT.** Every Go source file starts with:
  ```go
  // SPDX-License-Identifier: MIT
  // Copyright (C) 2026 The go-bridgeui Authors.
  ```
  (`AUTHORS`); a file with a portion of another project names it on the
  second line. [`docs/provenance.md`](docs/provenance.md) has the rules for
  heads and sources, `script/headercheck` checks them with the tests.
- **Zero third-party dependencies**, frontend included: hand-written
  HTML/CSS/JS under `static/`, embedded with `go:embed`, no build step, no
  CDN. Keep it that way.
- **Home Assistant Ingress**: every URL the SPA uses is relative, and the
  page is meant to be framed (no `X-Frame-Options`).

## The contract

- `model.go` is the API every bridge depends on: `Backend`, `Snapshot` →
  `Device` → `Entry`, `Item`/`Option`, `Health`/`Tile`/`Problem`,
  `Layout`/`Section`, the `Err*` write classes. JSON field names are what
  `static/app.js` reads — change both together.
- Layout: the status, control and system sections are fixed; a bridge's
  data sections sit between status and control. A group no section claims
  appears under System. `Section.Subs` makes one card per `Entry.Sub`
  (battery packs); `Section.Optional` hides an empty section.
- i18n: `static/i18n/{en,de}.json` are the built-in strings; a bridge's
  `Options.Translations` are merged over them and served at
  `/i18n/<lang>.json`. Tiles and section titles carry i18n keys.
  `TestBuiltInBundlesComplete` checks every literal key app.js/index.html
  use is in the built-in bundles.
- Writes: `POST /api/write {device,key,value}` → `Backend.Write`, which
  must take the bridge's ordinary command path (the same as an MQTT `set`)
  and class its errors with `ErrUnknownDevice`/`ErrNotWritable`/
  `ErrInvalidValue`/`ErrNotReady`. Everything else is a 502 without detail.
- Hardening (do not weaken): JSON + same-origin guard on every POST route,
  security headers, Basic auth with constant-time compare, the Host check
  without credentials (`AllowedHosts`, `TrustedProxies`; never by a
  forwarding header), `AllowedPeers` by the connection's address, `AuthorizeWrite` behind all of
  these and in front of the body (it can only refuse), a read
  deadline on every request with a body (outermost middleware), a bound on
  open event streams, plain values only in a write, per-request and
  per-SSE-frame write deadlines, `BaseContext` tied to Run's context,
  content-hash ETag + `no-cache` on assets.
- Diagnostic reports (`diagreport/`): secrets never enter a report in any
  rendering (`TestSecretsInNoRendering` pins it — extend it with every new
  field); the public variant hashes identifiers; codes are stable once
  released. The package must not import the server (it may move to a
  module of its own).
- Helpers: `Notifier` (coalesced change signals, `Backend.Changes`),
  `ProblemLog` (bounded recent problems), `LoadTranslations` (embedded
  JSON bundles).

## Repository Structure

```
doc.go           package doc, Version
model.go         the contract (Backend, Snapshot, Item, Health, Layout, errors)
server.go        Options, Server, routes, middleware (peer, host, auth, same-origin, headers, deadlines), ETag, Run
api.go           JSON handlers, write mapping, SSE stream
reports.go       diagnostics routes, Onboarding, DeviceReport, DeviceReports
i18n.go          bundle merge, /i18n handler, LoadTranslations
notify.go        Notifier, ProblemLog
testdata/        a stand-in for the browser and the cases of an open page (page_test.go)
static/          index.html, app.js, theme.js (light/dark, also for a bridge's own pages), app.css, i18n/{en,de}.json
diagreport/      diagnostic reports: frame, Capture (slog), Redactor, Public, Store, renderings, CommonCatalog
docs/provenance.md  where the files and facts come from; checked by script/headercheck
*_test.go        handler, hardening, SSE, i18n and helper tests
```

## Development Commands

```sh
make setup       # pinned gofumpt/goimports/golangci-lint/govulncheck, git hooks
make test        # go test -race -count=1 ./...
make check       # vet + fmt-check + lint + jscheck + test — the local gate; no hook runs it
make cover-check # per-package coverage gate (COVER_MIN, default 85; script/ is exempt)
make vuln        # govulncheck
```

## Code Conventions

- **Formatting**: `gofumpt` + `goimports -local github.com/SukramJ/go-bridgeui`.
- **Logging**: `log/slog` only.
- **Commit style**: Conventional Commits with a scope (`feat(ui): …`,
  `fix(server): …`, `chore(deps): …`).
- **Releases**: bump `Version` in `doc.go`, add a `## [x.y.z] - date`
  section to `CHANGELOG.md`, then tag the commit on `main` `vx.y.z`;
  `release-on-tag.yml` tests the tagged tree and publishes that section. Bridges pin the exact version.
- **API stability**: v0.x. A breaking change to the contract means
  updating the seven bridges in step.
- **Git hooks**: `make hooks` blocks direct commits on `main`/`master`.
