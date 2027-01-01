# Resilience audit profile

What a resilience audit of this module starts from. It is the input of the
owner's `resilience-audit` method, which several repositories share and which is
kept outside this one. The page describes structure, promises and decisions.
It never names an open finding.

go-bridgeui is a library that seven `go-*2mqtt` bridges build in: an HTTP server
with one page, and the package `diagreport`, which keeps diagnostic reports. It
has no process of its own. "State" is what it stores for the bridge, "events"
are what it promises the bridge to survive. The values on the page belong to the
bridge (`Backend`) and are not state of this module. "Not stated" means that
neither the documentation nor the code answers the question.

## What a user would lose

1. **The bridge itself**, when the page or a report stops or fills its process.
2. **A true picture of the device:** old values that look live.
3. **The report of a failure**, which is often followed by a restart.
4. **A learn recording**, for which somebody stood at the device.
5. **The page's own choices:** theme and selected device.

## State

| State | Where it is kept | Written when | Can it be recreated | Version mark | Code |
| --- | --- | --- | --- | --- | --- |
| Diagnostic reports | one file `<kind>-<16 hex digits>.json` each (0600) in `diagreport.Options.Dir`, which the bridge names | when the operation is finished: temporary file, then rename | no | `schema` in each file, `go-bridgeui.diagreport/v1` (`SchemaID`) | `Store.write`, `Store.read` in `diagreport/store.go` |
| Reports without a file | memory: all of them without `Dir`, else those the disk refused | as above | no | as above | `Store.keep` in `diagreport/store.go` |
| Running recordings and open reports | memory | until `Finish` or `StopRecording` | no | none | `diagreport/recordings.go`, `diagreport/recorder.go` |
| Recent log records | memory, rings of the `Capture` | with every log call | no | none | `diagreport/capture.go` |
| Head of the last report for MQTT | memory, one; then the broker, retained, through the bridge | with each kept report | no | none | `Heads` in `diagreport/heads.go` |
| Theme, selected device | the browser's `localStorage`: `bridgeui-theme`, `bridgeui-device` | with the choice | yes, by choosing again | none | `static/theme.js`, `static/app.js` |

## Supported upgrades

| From | To | Way back | Where it is promised |
| --- | --- | --- | --- |
| Reports of v0.5.0, the first release with reports, to v0.12.0 | the present release | the format is the same in all of them: `v1`, with the same JSON fields | not stated as a promise; read from the release tags |
| Reports of a later format | an older release | skipped with `diagreport.unreadable` in the log. Since v0.10.0 at most `Options.Keep` of them stay per kind; before that, all | the comment at `pruneUnreadable` in `diagreport/store.go` |
| An open page of the former release | the bridge after its update | a reload brings the new files (`ETag`, `no-cache`); a page that stays open says that the bridge was updated | `revalidating` in `server.go` |
| The Go API | v0.x: a breaking change is made in the seven bridges in step | the former version in `go.mod` | `CLAUDE.md`, "API stability" |

The first release of each bridge that could write such files uses v0.7.0:
go-keba2mqtt v0.7.0, go-mtec2mqtt v4.4.0, go-zendure2mqtt v0.19.0,
go-daikin2mqtt v0.21.0, go-unifi2mqtt v3.4.0, go-homeconnect2mqtt v0.23.0,
go-eebus2mqtt v0.1.0 (the `go.mod` of their tags).

## Decided by the owner

Decided on 2027-01-01. Where a table on this page says "not stated" on one of these
points, the documentation does not state it yet and this decision counts.

- **Upgrade:** from every release. Versions may be skipped. A step by hand is allowed
  where the documentation names it, for example a renamed option.
- **Way back:** only with a copy made before the update. An older release must not
  silently damage newer data. Ways back that are already documented stay valid.
- **Power cut, full disk, missing peer:** what was confirmed stays, files stay
  readable, and the service goes on without a person or a restart. A library
  must make this possible for its host.

## Dependencies

| Needs | If it is gone at start | If it goes while running | Code |
| --- | --- | --- | --- |
| The report directory | `Open` returns an error; what then happens is the bridge's choice | the report stays in memory with `diagreport.write_failed`; the next report tries the disk again | `Open`, `keep` in `diagreport/store.go` |
| The listen address | `Run` returns the error and does not try again | not stated | `Run` in `server.go` |
| The bridge's `Backend`, `Onboarding`, `Options` callbacks | required | a panic while a device is read or a recording is fed ends that report only; a panic in a handler is caught by `net/http`. So does one in the callbacks of `diagreport.Options`. Reading a device is given up after 2 min, the end of a feed after 5 s; another call that does not return holds its caller | `limitedProfile` in `reports.go`, `guard` in `diagreport/recordings.go` |
| The bridge (seen from the page) | what is missing is loaded with the next frame | "No connection", also after 20 s without a frame; the stream is opened again by the browser, or after 5 s when a proxy answered with an error | `connectSSE` in `static/app.js` |
| The publisher of report heads | the newest head waits | tried again after 30 s, until it works or a newer head replaces it | `Heads.Run` in `diagreport/heads.go` |

## Promises

| Event | What the documentation promises | Where |
| --- | --- | --- |
| Restart | the newest reports of each kind survive | `diagreport/doc.go`; `Options.Dir` |
| Restart during a recording or an open report | `Run` ends and keeps the recordings; another open report is lost | `diagreport/recordings.go` |
| Crash or power cut during a write | the next `Open` removes the temporary file | changelog 0.10.0; `Open` in `diagreport/store.go` |
| Power cut after a report was kept | the file is synced before an older one goes | changelog |
| Full or read-only disk | the report can be opened until newer ones replace it or the bridge restarts | changelog 0.7.1; `keep` in `diagreport/store.go` |
| A file that cannot be read | logged, skipped, never taken for a report | `Open` in `diagreport/store.go` |
| Backup and restore of the reports | not stated | |
| Two processes on one directory | not stated | |
| Start | `web.listening` is logged only after the address is bound | `Run` in `server.go` |
| Stop | `Run` ends when its context does; open streams end with it, other requests have 5 s, then they are cut | `Run` in `server.go` |
| A client that does not read or does not send | 30 s for an answer, 15 s for a frame of the stream, 10 s for a body | `writeDeadline`, `bodyTimeout` in `server.go`; `sseWriteTimeout` in `api.go` |
| The bridge restarts while the page is open | the page connects again within seconds and says "No connection" until then | changelog 0.7.2 |
| A clock that jumps | a new report stays; ages follow the bridge's clock | changelog |
| Months of running | tokens that replace each other do not pile up (`AddRotatingSecret`); else not stated | changelog 0.11.0 |

## Growth

| What grows with time or use | Limit | Code |
| --- | --- | --- |
| Reports on disk and in memory | 20 per kind, 2 MiB each: log, messages, recording and device profile are shortened to fit | `sortAndPrune` in `diagreport/store.go`, `capSize` in `diagreport/render.go` |
| Files that cannot be read | 20 per kind | `pruneUnreadable` in `diagreport/store.go` |
| Log rings | 2000 records or 2 MiB; per subject 500 or 512 KiB, 64 subjects | `diagreport/capture.go` |
| Log of an open report | 20,000 records or 4 MiB | `diagreport/recorder.go` |
| Messages, steps, changes, events and marks of an open report | 10,000 messages, changes and events each; steps and marks not stated. The size is cut when it is finished | `diagreport/recorder.go` |
| Recordings at once | 2, for 15 minutes, at most 1 hour | `diagreport/recordings.go` |
| Open reports of the bridge | not stated | `Store.Begin` in `diagreport/recorder.go` |
| Secrets the redactor knows | 64 rotating ones; the others for good | `diagreport/redact.go` |
| Open event streams | 64, then 503 | `maxStreams` in `api.go` |
| Recent problems | 20, or `ProblemLog.Size` | `notify.go` |
| Log lines for refused requests | one a minute per kind | `refusalLog` in `server.go` |

## Checks that already run

| Check | Covers | Does not cover |
| --- | --- | --- |
| `TestStorePersistsAndPrunes`, `TestOpenTidiesTheDirectory` | reports after a second `Open`, damaged and left-over files, the bound | files that a released version wrote |
| `TestStoreKeepsWhatTheDiskRefuses` | the directory goes and comes back | a disk that is full in the middle of a write |
| `TestRecordingsInStore`, `TestLimitEndsAHangingWatch`, `TestPanickingWatch` | limit, stop during the start, a hanging or panicking feed | a stop function that does not return; the end of the process |
| `TestHeadsPublishesNewestAndRetries` | a publish that fails once | a broker that is away for long |
| `TestRunShutdownUnblocksSSE`, `TestRunReturnsBindErrorWithoutLoggingListening` | stop with an open stream, an address in use | stop during a write or a report |
| `TestSSEStalledClientUnblocksViaWriteDeadline`, `TestWriteDeadlineDisconnectsStalledReaderOnNormalRoute`, `body_test.go` | clients that do not read or send | |
| `TestEventStreamsAreBounded` | the bound, and that an ended stream makes room | |
| `TestStreamReconnects` (skipped without `node`) | the page opens the stream again and shows the loss | a real browser; layout, controls and configuration after a restart or an update |
| `TestLogBuffersAreBoundedByBytes`, `TestAddRotatingSecretKeepsTheNewest` | the bounds of the log and of rotating secrets | |
| CI job `test` (`go test -race` on Linux) | data races in the tests above | |

No check runs the server for hours or counts what stays behind.

## Accepted by decision

| Limit | Where it is recorded |
| --- | --- |
| A report the disk refused, and that could not be written later, is gone with the process; the page does not mark it. Owner, 2027-01-01 | README, "Diagnostic reports" |
| Of report heads only the newest is published, and none at start | `Heads` in `diagreport/heads.go` |
| A device report over MQTT that arrives while one runs is dropped with a warning | `DeviceReports` in `reports.go` |
| No write time limit for the whole server, since it would end the event stream | `Run` in `server.go` |
| A failed bind ends `Run`, so that a wrong port is noticed; with `Options.RetryBind` it is logged as an error and tried again | `Run` in `server.go` |

## Slices

The topic letters are those of the method's catalogue: A upgrade, B backup and
restore, C interrupted and refused writes, D start and stop, E lost
dependencies, F long runs, G locks and callbacks, H load, I notice and repair.

| # | Slice (event, process) | Files | Catalogue topics | Last audit |
| --- | --- | --- | --- | --- |
| 1 | Upgrade, downgrade and restore of the report directory, by the bridge that opens it | `diagreport/store.go`, `diagreport/report.go`, `diagreport/device.go` | A, B, I | 2027-01-01, on bace4c8 |
| 2 | A report is written while the disk is full, the power goes or the clock is wrong | `diagreport/store.go`, `diagreport/recorder.go` | C, F, I | 2027-01-01, on bace4c8 |
| 3 | The bridge starts and stops, also with open streams, reports and recordings | `server.go`, `api.go`, `reports.go`, `diagreport/recordings.go` | D, G | 2027-01-01, on bace4c8 |
| 4 | The bridge restarts or is updated while the page is open in a browser | `static/`, `api.go`, `server.go` | A, E, I | 2027-01-01, on bace4c8 |
| 5 | Months of running, many clients, callbacks that wait | `api.go`, `notify.go`, `reports.go`, `diagreport/capture.go`, `diagreport/recorder.go`, `diagreport/redact.go`, `diagreport/heads.go` | F, G, H | 2027-01-01, on bace4c8 |
