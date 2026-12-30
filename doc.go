// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-bridgeui Authors.

// Package bridgeui is the embedded web dashboard of the go-*2mqtt bridges:
// one HTTP server and one single-page app, maintained once and embedded by
// every bridge.
//
// A bridge implements [Backend] as an adapter over its own state — devices
// with their values, the writable items, health and configuration tiles,
// one write path — describes its page with a [Layout], and adds its own
// labels as translations. The server does the rest: a small REST API, a
// Server-Sent-Events stream, HTTP Basic auth, a check of the host name when
// there are no credentials ([Options.AllowedHosts], [Options.TrustedProxies]),
// an optional list of the addresses that may connect ([Options.AllowedPeers]),
// a same-origin guard on every mutating route, an optional decision of the
// bridge on who may write ([Options.AuthorizeWrite]), hardening headers,
// deadlines for bodies and answers, and revalidated assets. The app is hand-written
// vanilla HTML/CSS/JS, embedded into the binary — no build step, no
// third-party dependency — and works behind Home Assistant Ingress because
// every URL it uses is relative.
//
// Routes:
//
//	GET  /api/health    Health
//	GET  /api/status    {health, snapshot}
//	GET  /api/snapshot  Snapshot
//	GET  /api/items     []Item
//	GET  /api/config    []Tile
//	GET  /api/ui        {language, layout}
//	GET  /api/events    SSE, "update" events carrying {health, snapshot}
//	POST /api/write     {device, key, value}, JSON and same-origin only;
//	                    403 when Options.AuthorizeWrite refuses
//	GET  /i18n/<lang>.json, /, /app.js, /theme.js, /app.css
//
// With [Options.Reports], the diagnostic reports; the last four routes, JSON
// and same-origin only, act with [Options.Onboarding]:
//
//	GET  /api/reports               report heads, running recordings
//	GET  /api/reports/{id}          one report with its issue text and link
//	GET  /api/reports/{id}/{file}   full.json, public.json, public.md
//	POST /api/reports               {kind, device}
//	POST /api/recordings            {device}
//	POST /api/recordings/{id}/mark  {text, note}
//	POST /api/recordings/{id}/stop
//
// A bridge adds its own routes behind the same auth and hardening with
// [Options.Routes], and guards a mutating one with [SameOrigin].
package bridgeui

// Version is the module's release, the fallback asset validator.
const Version = "0.11.0"
