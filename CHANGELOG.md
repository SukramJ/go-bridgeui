# Changelog

All notable changes to this project are documented in this file. The
format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

## [Unreleased]

## [0.13.0] - 2027-01-01

### Added

- `Server.Run` ends running learn recordings when it stops and keeps their
  reports. A recording under way when a bridge was updated or restarted was
  lost, with the notes the page had confirmed.
- `Options.RetryBind`: with the port taken, `Server.Run` logs the error and
  tries again until the port is free, instead of returning. A bridge then goes
  on without its page.
- An open page says when the bridge was updated, with a button that reloads it.
- `GET /api/status` and the event stream carry `now`, `page` and `rev`.

### Changed

- `diagreport.Open` no longer fails: a directory that cannot be used costs a
  warning, and every report tries it again. It returned an error, and the
  bridges then kept the reports of that run in memory.
- Reports that a full disk refused are written once it takes files again, and
  do not push older files out.
- Each report is synced to the disk before an older one is removed for it. A
  power cut could leave the newest one empty. `Recorder.Finish` takes as long as
  the disk needs for that.
- The event stream sends at most four frames a second, the last change always.
- `Backend.Items` and `Backend.Config` are called for every frame.
- Reading a device for a report is given up after two minutes, the end of a
  recording's feed after five seconds. Either one blocked the reports until a
  restart. The context of a `Watch` ends before its stop func is called.
- An open report keeps the newest 10,000 messages, changes and events each.
- The first failed publish of a report's head is a warning.

### Fixed

- The page returns to the chosen device when a bridge that restarted reports it
  again. It stayed on another one, and the next write went there.
- The page shows "No connection" after 20 s without a frame and connects anew.
  After a power cut of the bridge it showed old values as live, for as long as
  the browser took to notice.
- A device switched on after the page was opened gets its controls without a
  reload, and a page opened during a restart its layout and texts.
- A report made while the clock was behind, or beside one from a clock that was
  ahead, is no longer deleted at once.
- A panic in `Classifiers`, `Environment`, `Describe` or `OnReport` no longer
  ends the process or blocks the recordings.
- A write or a report in work when the server stops has the five seconds it was
  promised, and one that takes longer than 30 s is answered.
- A value that is NaN or infinite no longer stops the live view of all devices.
- Ages follow the bridge's clock, not the browser's.
- A frame that cannot be drawn is shown as a display error and logged in the
  browser's console.

## [0.12.0] - 2026-12-30

### Added

- `Options.AuthorizeWrite`: a bridge decides by the request whether it may write
  through the dashboard (`POST /api/write`). The server asks it after its own
  checks and before it reads the body. An error is a 403 with its text, and
  `web.write_refused` in the log, at most once a minute. Without it nothing
  changes. With it the `web.open` warning no longer says that whoever reaches
  the page can write.

## [0.11.0] - 2026-12-30

### Added

- `diagreport.Redactor.AddRotatingSecret`: values that replace each other while
  the bridge runs, such as session cookies and access tokens. The newest 64
  stay known (`diagreport.RotatingSecrets`), so a bridge that runs for months
  does not collect every token it ever had. `AddSecret` keeps its values for
  good, as before.

## [0.10.0] - 2026-12-30

### Added

- `SECURITY.md`: how to report a vulnerability privately, and the scope.
- `diagreport.CaptureOptions.RingBytes` and `SubjectRingBytes`: what the
  rings of recent log records hold in memory (default 2 MiB, and 512 KiB per
  subject). An open report keeps at most 4 MiB of log, or
  `Options.MaxBytes` when that is more.
- `Options.AllowedHosts`: the names the page is opened by.
- `Options.TrustedProxies`: the addresses of proxies that may name any host,
  such as Home Assistant's Ingress.
- `Options.AllowedPeers`: the addresses that may connect, so that an add-on
  can serve Home Assistant's Ingress only. Without it every address may.

### Changed

- Diagnostic reports keep long log texts cut: a message or an attribute value
  beyond 4 KiB ends in `… [cut, <n> bytes in all]`, a record beyond 64 KiB
  leaves out further attributes (`attrs_dropped` has their number), and
  invalid UTF-8 is replaced. A report's error, its evidence and the texts of
  its steps are cut alike. The console and any other wrapped handler still get
  every record unchanged. A bridge that logs a whole payload for a report now
  has its first 4 KiB there; a `Section` is not cut.
- The public variant of a report also hashes the host name in a lookup, dial
  or certificate error (and a host name with a dot then in the whole report),
  e-mail addresses, the user in a home directory, MAC addresses with dots or
  underscores, and addresses next to a colon or an underscore.
- The public variant of a report also hashes numbers whose key names an
  identifier: a serial, an account or a plant of digits only (from five digits
  on in a device's values), and coordinates and postal codes. In the names in a
  report (model, steps, attribute keys, a device's schema) it hashes addresses,
  URLs, long keys and identified values with at least six digits; the name of a
  device stays there, because it may be a word of the schema.
- A secret given to `Redactor.AddSecret` is also found as JSON, `%q`, a URL,
  HTML and base64 write it, in every name and key of a report, and in `[]byte`
  log values, which a report now shows as text. A password that is an ordinary
  word therefore also disappears from step names and keys. `password=…` and the
  like are cut after a prefix as well (`mqtt_password=…`, `accessToken: …`).
- A secret registered late is left out of what `Store.Get`, `Store.List` and
  `Capture.Records` return. The files of older reports keep it.
- The Markdown of a report and the prepared issue show every text of a device, a
  cloud or a user as code and without control characters; the title and the model
  in the issue link are those of the public variant.
- `POST /api/reports` cuts one device report at a time and answers 409 while
  another one runs.
- The time limit of a recording counts from the request, also while the bridge's
  `Watch` starts.
- The subject, the model and the identifiers of a report are cut at 4 KiB, like
  other texts.
- The documentation says which names a bridge has to give to
  `Recorder.Identify` because no pattern can find them: its broker, logins,
  networks (SSID) and device names.
- **A bridge may have to act on this.** Without credentials the page answers
  requests for an IP address, `localhost`, the name in `Options.Bind` and the
  names in `Options.AllowedHosts`; a request for another name gets a 403 that
  says so. Opened by a container's or a computer's name, or through a reverse
  proxy without credentials, the page needs that name in `AllowedHosts`;
  through Home Assistant's Ingress it needs the Supervisor's address in
  `TrustedProxies`. With credentials nothing changes.
- A mutating route refuses a request whose `Origin` names no host (`null`).
- A request that announces a body has 10 seconds to deliver it on every
  route, a bridge's own ones included, and also when the answer does not need
  the body. The event stream and requests without a body have no such limit.
- `POST /api/write` takes a string, a number or a boolean as `value`. A
  request without one, and one with `null`, a list or an object, gets a 400;
  they reached the bridge as an empty string or as Go text. An empty string is
  still a value.
- At most 64 event streams are open at the same time; one more gets a 503, and
  the page tries again.
- `Server.Run` returns an error when `Options.Bind` is empty. It listened on a
  random port of every interface.
- New warnings in the log: `web.open` when the page listens on more than
  loopback without credentials and without `Options.AllowedPeers`,
  `web.no_password` when a user has no password, and `web.login_failed` with
  the address a failed login came from, at most once a minute.
- Beyond `diagreport.Options.Keep`, a failed device report or recording goes
  before those that hold data. The newest report always stays, and of the other
  kinds the oldest goes as before.

### Fixed

- A panic in `Onboarding.DeviceProfile` or `Watch`, or in the function that
  stops a watch, ends that report as failed, with the stack in it, instead of the
  process, and leaves no recording running.
- Reports that finish at the same time no longer write to shared log records, and
  `Recorder.Finish` no longer changes a profile or attributes the bridge handed
  over.
- The public variant and `Redactor.AddSecret` take any number of values that
  begin alike.
- `diagreport.Open` removes the temporary files an interrupted write left, and
  keeps at most `Options.Keep` files per kind that it cannot read.
- A device, network or battery called like a built-in property of a JavaScript
  object (`constructor`, `toString`) stopped the page from updating.
- The public variant of a report turned `::` in ordinary text such as
  `foo::bar` into the hash of an address.

## [0.9.0] - 2026-12-30

### Added

- `theme.js`: light and dark, and Home Assistant's theme, for the pages a
  bridge serves itself. A page that uses `app.css` loads it in its head;
  without it the page has no colours and is unreadable in dark mode. The
  dashboard uses the same file.
- `.btn-danger` for a button that refuses or removes something.

### Changed

- A button or link reached by keyboard shows a focus ring.
- State colours as text, the active navigation entry and the neutral badge have
  more contrast, at least 4.5:1 in Home Assistant's light and dark theme.

## [0.8.0] - 2026-12-29

### Added

- `Entry.Text`: an i18n key (or text) that a data tile shows instead of its
  value, as `Tile.Text` does for the status tiles.

### Fixed

- A long value without a space ran over the edge of its tile; it now wraps.

## [0.7.2] - 2026-12-29

### Fixed

- An open dashboard stayed on its old values for good after a restart of the
  bridge behind a proxy such as Home Assistant's Ingress, and still said
  "Connected". It now connects again within seconds, and says "No connection"
  until it has.

## [0.7.1] - 2026-12-24

### Changed

- The heads of the files name "The go-bridgeui Authors" (`AUTHORS`);
  `docs/provenance.md` has the rules and `script/headercheck` checks them.
- `THIRD-PARTY-NOTICES.md` and `licenses/`: `static/app.css` has the default
  colours of the Home Assistant frontend (Apache-2.0).
- Comments and pages: statements about Home Assistant, GitHub, the bridges
  and this module checked against their sources, and corrected.

### Fixed

- A diagnostic report that could not be written to disk (full or read-only)
  was in the list but could not be opened. It now opens, until newer reports
  replace it or the bridge restarts.
- The Diagnostics page showed the wrong advice for a command the bridge
  cannot route (it said to correct the options and restart) and for a finished
  recording (it did not say to add it to a request). A bundle can
  now give a step its own text for one code, `diag.step.<code>.<step id>`,
  which wins over `diag.step.<step id>`.
- The start line `web.listening` said `auth=false` when only a password was
  set, although the dashboard asked for it.

## [0.7.0] - 2026-12-20

### Added

- "Open issue" also prefills the form's `version` (the version and commit
  of the bridge that cut the report), the bug report's `installation`
  dropdown and the device-support form's `model`, also when the report
  text is too large for the URL. `Bridge.InstallOptions` maps
  `Bridge.Install` to the bridge's own dropdown texts (GitHub preselects
  an option only on its exact text); nil means `DefaultInstallOptions`
  (`Home Assistant add-on`, `Docker image`,
  `Binary / systemd (install.sh)`).

### Changed

- Breaking: `Report.IssueURL` takes the issue target as a `Bridge`
  (repository and install options) instead of the repository name.

## [0.6.0] - 2026-12-19

### Added

- `DeviceReport` cuts and keeps a `device` report outside the dashboard
  route (the dashboard's "create report" uses it too), and
  `DeviceReports` runs it for a bridge's `<name>/maintenance/set/report`:
  in the background under the bridge's context, one at a time, trigger
  `mqtt`; a request while one runs is dropped with a warning.
- `diagreport.Heads` forwards each kept report's head to a publisher
  that may block, such as the retained `<name>/maintenance/report`: set
  `Offer` as `Options.OnReport` and run `Run`. Only the newest head is
  kept, a failed publish is retried after `Retry` (30 s), and nothing is
  published at start, so a notifying automation does not fire on every
  restart.

### Changed

- The head of the last report is published at
  `<name>/maintenance/report`, not at
  `<name>/diagnostics/last`, which would have been a function outside
  mqtt-smarthome 2.0 that the bridges' migration sweeps do not know.

## [0.5.0] - 2026-12-18

### Added

- Package `diagreport`: per-operation diagnostic reports for the bridges.
  A report (schema
  `go-bridgeui.diagreport/v1`) records one operation — start, connection,
  command, discovery — with its steps and typed error data, its messages
  at header level and the debug log of exactly that operation, whatever
  the console's level, and classifies it into a stable code with who acts
  and what to try. Two onboarding kinds help integrate new devices: a
  device profile (what a device offers and what the bridge maps of it:
  curated, generic, skipped, unknown) and a learn recording (what a device
  reported while its user operated it, with the user's marks).
  - `Capture` wraps a bridge's `slog.Handler`: debug records reach the
    reports, the console keeps its own level.
  - `Redactor` removes secrets at the source (secret keys, the known
    secret values, `password=…`, `Bearer …`, a URL's user info); no
    rendering carries one.
  - `Report.Public` hashes every identifier (named ones, addresses, MACs,
    host names, serials, URLs), stable within a report; model, firmware
    and the feature schema stay.
  - `Store` keeps the newest 20 reports per kind in a directory (0600),
    successful ones compact, each capped at 2 MiB.
  - `Report.Issue` renders the issue text with the public report inline
    (at most 60 000 characters); `Report.IssueURL` prefills the bridge's
    issue form, the text included when it fits a URL.
  - `CommonCatalog`: the codes every bridge shares (configuration, MQTT,
    discovery, device support, the fallbacks) with English default texts.
  - Learn recordings run in the store (`Store.StartRecording`,
    `MarkRecording`, `StopRecording`): at most two at once, ended after 15
    minutes unless stopped; the bridge only feeds what it already reads.
- Dashboard: a **Diagnostics** section, shown when `Options.Reports` is
  set. It lists the reports and opens one with its diagnosis, what to try
  and the evidence, translated (en, de). The actions are "Open issue"
  (the bridge's form, prefilled; a report too large for the URL is
  copied for pasting), "Copy issue text" and both downloads. With
  `Options.Onboarding` it adds "Create device profile" and a learn
  recording with notes for the selected device. Routes: `GET /api/reports`,
  `GET /api/reports/{id}`, `GET /api/reports/{id}/{full.json|public.json|public.md}`,
  and, same-origin JSON only, `POST /api/reports`,
  `POST /api/recordings`, `POST /api/recordings/{id}/mark` and
  `POST /api/recordings/{id}/stop`.

## [0.4.1] - 2026-12-13

### Changed

- Go 1.27.5 (`go.mod` and the workflows).

## [0.4.0] - 2026-10-27

### Changed

- The dashboard looks like Home Assistant instead of its own navy theme:
  HA's default light and dark palettes, flat cards with a divider border
  and a 12px radius, Roboto. Without a saved choice it follows the
  system's light/dark preference; the toggle and the saved choice work as
  before.
- Inside Home Assistant's Ingress frame the dashboard mirrors HA's live
  theme — background, cards, text, divider, sidebar, inputs, primary and
  state colours, card radius and shadow, font — and follows HA's light/dark
  and every theme switch. The light/dark toggle is hidden there; HA owns
  that choice. Framing is detected positively (the Ingress path, or a
  readable parent that is HA's frontend); any other host, or a
  cross-origin one, gets the standalone look.
- Every colour in the stylesheet is now a token, so a custom HA theme
  reaches status chips, tables, inputs, buttons, navigation and toasts.
  State colours used as text are mixed toward the text colour so they stay
  readable in both modes; toasts are tinted cards instead of solid colour.

## [0.3.0] - 2026-10-26

### Added

- Tables: `Device.Tables` carries lists of like things — a site's access
  points, its clients — with typed columns (`Column.Format`: `duration`,
  `age`, `bitrate`, `i18n`; `Align: "right"`) and toned rows.
  `Section.Tables` places them; unclaimed tables go under System. From ten
  rows on a table offers a filter, which keeps its focus across live
  updates.
- `Layout.Links`: navigation entries to pages a bridge serves itself
  through `Options.Routes` (a schedule editor, a login).

### Changed

- An entry's name and a problem's event are looked up as i18n keys, like
  tile labels; text that is no key shows as before.
- The main column no longer grows past the viewport with a wide table;
  the table scrolls instead.
- A bridge without any writable item is read-only: the Control section and
  its navigation entry are hidden.

## [0.2.0] - 2026-10-26

### Added

- `Options.Routes`: a bridge registers its own routes on the server's
  mux, behind the same Basic auth, hardening headers and write deadline —
  for a documented API of its own beside the dashboard's.
- `SameOrigin`: the JSON + same-origin guard of `POST /api/write`,
  exported for a bridge's own mutating routes.
- `Options.HealthProbe`: `GET /api/health` answers 503 unless the status
  is `ok`, so it serves as a readiness probe.

## [0.1.0] - 2026-10-26

### Added

- First release: the embedded dashboard of the go-*2mqtt bridges, extracted
  from go-mtec2mqtt and go-zendure2mqtt 0.13.0 so every bridge serves the
  same UI.
- `Backend`, the contract a bridge implements as an adapter: devices with
  their values (`Snapshot` → `Device` → `Entry`), writable `Item`s,
  `Health` and configuration `Tile`s, one `Write` path classed by
  `ErrUnknownDevice` / `ErrNotWritable` / `ErrInvalidValue` /
  `ErrNotReady`, and `Changes` for the live stream.
- `Layout`: brand, icon and the bridge's data sections between the fixed
  Status, Control and System sections; per-sub-unit cards (battery packs)
  and sections hidden while empty.
- `Server`: `/api/health|status|snapshot|items|config|ui`, the SSE stream
  `/api/events`, `POST /api/write`, merged i18n bundles, HTTP Basic auth,
  the same-origin/JSON guard on writes, hardening headers, write deadlines
  and content-hash ETags on the assets.
- The single-page app: sidebar navigation, light/dark theme, German and
  English, a device picker for bridges with several devices, the problem
  log, control rows for numbers, selects, switches and buttons, and a
  confirmation for items marked `Confirm`.
- `Notifier`, `ProblemLog` and `LoadTranslations` helpers.
