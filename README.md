# go-bridgeui

[![ci](https://github.com/SukramJ/go-bridgeui/actions/workflows/ci.yml/badge.svg)](https://github.com/SukramJ/go-bridgeui/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](./LICENSE)

The embedded web dashboard of the `go-*2mqtt` bridges —
[go-mtec2mqtt](https://github.com/SukramJ/go-mtec2mqtt),
[go-zendure2mqtt](https://github.com/SukramJ/go-zendure2mqtt),
[go-keba2mqtt](https://github.com/SukramJ/go-keba2mqtt),
[go-daikin2mqtt](https://github.com/SukramJ/go-daikin2mqtt),
[go-unifi2mqtt](https://github.com/SukramJ/go-unifi2mqtt),
[go-homeconnect2mqtt](https://github.com/SukramJ/go-homeconnect2mqtt) and
[go-eebus2mqtt](https://github.com/SukramJ/go-eebus2mqtt). It is
maintained once and embedded by each bridge.

- One HTTP server: a REST API, a Server-Sent-Events stream, HTTP Basic
  auth, a check of the host name, a same-origin guard on the mutating routes, hardening headers, write
  deadlines, and revalidated assets.
- One single-page app: status & health, recent problems, live values,
  sub-unit cards (battery packs), configuration, and a control list for
  numbers, selects, switches and buttons, with confirmation where a bridge
  asks for it. Home Assistant's look in light and dark; inside HA's
  Ingress frame it follows HA's live theme. German and English. A device
  picker appears when a bridge serves several devices.
- Plain HTML/CSS/JS embedded with `go:embed`: no build step, no CDN, no
  third-party Go dependency. It works behind Home Assistant Ingress.

## Use

```go
import "github.com/SukramJ/go-bridgeui"

tr, _ := bridgeui.LoadTranslations(i18nFS, "i18n") // the bridge's own labels

srv := bridgeui.New(bridgeui.Options{
	Bind:     cfg.WebBind,
	User:     cfg.WebUser,
	Password: cfg.WebPassword,
	Realm:    "mtec2mqtt",
	Language: cfg.Language,
	Layout: bridgeui.Layout{
		Brand: "mtec2mqtt", Product: "M-TEC Energybutler", Icon: "⚡",
		Sections: []bridgeui.Section{
			{ID: "live", Title: "section.live", Groups: []string{"now_base", "now_grid"}},
			{ID: "energy", Title: "section.energy", Groups: []string{"day", "total"}},
			{ID: "evcc", Title: "section.evcc", Groups: []string{"evcc"}, Optional: true},
		},
		SystemGroups: []string{"config", "static"},
	},
	Translations: tr,
}, adapter) // adapter implements bridgeui.Backend

go srv.Run(ctx)
```

`Backend` is the whole contract:

| Method | Returns |
|---|---|
| `Snapshot()` | devices → entries (`group`, `sub`, `key`, `name`, `unit`, `value`, `tone`) |
| `Health()` | status (`ok`/`degraded`/`starting`), version, start time, tiles, problems |
| `Config()` | the sanitised configuration as tiles |
| `Items()` | writable items: number/select/switch/button, bounds, options, `confirm` |
| `Write(ctx, device, key, value)` | the bridge's ordinary command path, errors classed by `ErrUnknownDevice` / `ErrNotWritable` / `ErrInvalidValue` / `ErrNotReady` |
| `Changes()` | a coalesced change signal (`Notifier.Subscribe`) |

A device can carry `Tables` (columns + rows) beside its entries — lists
of like things, placed by `Section.Tables`. `Layout.Links` adds navigation
entries to pages the bridge serves itself. A bridge with no writable item
has no Control section.

A page of the bridge's own takes the dashboard's look, light, dark and Home
Assistant's theme from two files in its head: `app.css`, and `theme.js` as a
plain `<script src="theme.js"></script>` without `defer`.

A bridge with an API of its own registers it through `Options.Routes`. The
routes run behind the same auth and hardening. A mutating route is wrapped in
`bridgeui.SameOrigin`. `Options.HealthProbe` makes `/api/health` answer 503
while the status is not `ok`.

### Who may open the page

With `User` and `Password` set, the page asks for them, whatever name it is
opened by. Without them it answers requests for its IP address, `localhost`,
the name in `Bind` and the names in `Options.AllowedHosts`; every other name
gets a 403.

| The page is opened | set |
|---|---|
| by IP address or as `localhost` | nothing |
| by the name of a container or a computer (`http://bridge:8080`, `http://nas.local:8080`), monitoring included | the name in `AllowedHosts`, or credentials |
| through a reverse proxy | the name in the `Host` header the proxy sends in `AllowedHosts`, or credentials |
| through Home Assistant's Ingress | the Supervisor's address in `TrustedProxies` |

```go
AllowedHosts: []string{"nas.local"}, // names without a port
// Home Assistant's Ingress connects from this address.
TrustedProxies: []netip.Prefix{netip.MustParsePrefix("172.30.32.2/32")},
```

The log warns when the page is open to the network without credentials
(`web.open`), when a user has no password (`web.no_password`), and of failed
logins (`web.login_failed`, at most once a minute, with the address the
connection came from: behind a proxy, the proxy's).

A trusted proxy is recognised by the address it connects from. `X-Forwarded-*`
and `X-Ingress-Path` do not count. List a proxy there only when it signs its
users in and passes the browser's `Host` header on.

`Options.AllowedPeers` limits which addresses may connect at all, with and
without credentials. An add-on that serves only Ingress sets it to the
Supervisor's address, and adds `127.0.0.0/8` when a health check in the
container asks the page.

### Who may write

Whoever may open the page may write through it. A bridge whose writes need
more decides that itself with `Options.AuthorizeWrite`:

```go
AuthorizeWrite: func(r *http.Request) error {
	if !mayWrite(r) { // the bridge's own rule
		return errors.New("set a user and a password to change values")
	}
	return nil
},
```

The server asks it for `POST /api/write` after its own checks and before it
reads the body, so the function can refuse a request but not let one in that
the server refuses. An error is a 403. The page shows its text, and the log has
it as `web.write_refused`, at most once a minute. The page shows the controls to
every visitor. The report and recording routes and the bridge's own routes do
not ask the function.

Labels on tiles and section titles are i18n keys. The built-in bundles
(`static/i18n`) cover the page chrome. A bridge adds its own group, tile and
section labels through `Options.Translations`.

## API

| Route | |
|---|---|
| `GET /api/health` | health |
| `GET /api/status` | `{health, snapshot, now, page, rev}`: `now` is the bridge's clock, `page` changes with the version of the page, `rev` with the items and the configuration |
| `GET /api/snapshot` | snapshot |
| `GET /api/items` | writable items |
| `GET /api/config` | configuration tiles |
| `GET /api/ui` | `{language, layout}` |
| `GET /api/events` | SSE, `update` events carrying what `GET /api/status` answers, on every change (at most four a second) and every 5 s; 503 beyond 64 open streams |
| `POST /api/write` | `{"device", "key", "value"}`, `value` a string, number or boolean, `application/json`, same-origin only; 403 when `Options.AuthorizeWrite` refuses |
| `GET /i18n/<lang>.json` | built-in + bridge bundle |
| `GET /api/reports` | report heads, running recordings, issue repository (with `Options.Reports`) |
| `GET /api/reports/{id}` | `{report, issue, issue_url, issue_inline}` |
| `GET /api/reports/{id}/{file}` | download: `full.json`, `public.json`, `public.md` |
| `POST /api/reports` | `{"kind": "device", "device"}`: cut a device profile (with `Options.Onboarding`), same-origin JSON; 409 while another one is cut |
| `POST /api/recordings` | `{"device"}`: start a learn recording; `/{id}/mark` `{"text", "note"}`, `/{id}/stop` |

## Diagnostic reports

Package [`diagreport`](diagreport/doc.go) records one report per
operation — start, connection, command, discovery, a device profile, a
learn recording — with the operation's debug log whatever the console's
level, a diagnosis (code, who acts, what to try), and two variants: the
full one without secrets, and the public one with the identifiers
hashed, which goes into an issue inline (`Report.Issue`,
`Report.IssueURL`). In free text the public variant finds addresses, URLs,
e-mail addresses, home directories and the host in a lookup, dial or
certificate error by their form; every other name of the home (broker,
logins, SSIDs, device names) the bridge has to name with
`Recorder.Identify`, in every report.

```go
red := diagreport.NewRedactor(cfg.MQTTPassword, cfg.WebPassword)
capture := diagreport.NewCapture(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: levelVar}),
	diagreport.CaptureOptions{Redactor: red})
slog.SetDefault(slog.New(capture))
store, err := diagreport.Open(diagreport.Options{Dir: dataDir, Bridge: build, Capture: capture})

rec := store.Begin(diagreport.KindConnection, diagreport.Begin{Subject: id, Model: model, Trigger: "offline"})
rec.Identify("device", id, host)
rec.Identify("host", cfg.MQTTServer)
rec.Identify("name", cfg.MQTTLogin, cfg.WebUser)
st := rec.Step("handshake")
err = handshake(rec.Context(ctx))
st.End(err)
report := rec.Finish(err)
```

Over MQTT, with go-hamqtt's `publisher.Instance` (v0.45.0 or later):
`<name>/maintenance/set/report` cuts a device report, and the head of
each kept report is published retained at `<name>/maintenance/report`.

```go
heads := diagreport.NewHeads()          // Options.OnReport: heads.Offer
go heads.Run(ctx, func(ctx context.Context, b []byte) error {
	return instance.PublishMaintenance(ctx, b, "report")
})
reports := &bridgeui.DeviceReports{Store: store, Onboarding: onboarding}
// InstanceConfig.Commands:
//   "report": func(_ context.Context, v publisher.SetValue) { reports.Request(ctx, v.Text) }
// At the end, after the broker connection: reports.Wait()
```

What a bridge need not do itself:

- `Server.Run` ends running learn recordings when it stops and keeps their
  reports. A bridge that runs recordings without it calls `Store.StopAll`.
- `Open` always succeeds. Reports the directory does not take wait in memory,
  and are written after the next one it takes. What still waits is lost with
  the process.
- A panic in `Classifiers`, `Environment`, `Describe` or `OnReport` is logged
  (`diagreport.callback_panic`) and costs only what that func adds.
- Reading a device is given up after two minutes, the end of a feed after five
  seconds.

The page reads the items and the configuration again when they change, so
`Backend.Items` and `Backend.Config` are called for every frame and must be
quick.

## Security

[Who may open the page](#who-may-open-the-page) says what the page checks.
Report a vulnerability privately, see [SECURITY.md](SECURITY.md).

## Development

```sh
make setup   # pinned tooling + git hooks
make check   # vet + gofumpt + golangci-lint + JavaScript syntax + tests (-race)
```

MIT licensed; the default colours are the Home Assistant frontend's, see
[THIRD-PARTY-NOTICES.md](THIRD-PARTY-NOTICES.md) and
[docs/provenance.md](docs/provenance.md). See [AI_POLICY.md](AI_POLICY.md) for how AI tools are used here.
