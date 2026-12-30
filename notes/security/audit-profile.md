# Security audit profile

What a security audit of this library starts from. It is the input of the
owner's `security-audit` method, which several repositories share and which is
kept outside this one. The page describes structure, assumptions and decisions.
It never names an open finding.
Report a vulnerability as [SECURITY.md](../../SECURITY.md) says; its scope is
not repeated here.

go-bridgeui is a library that puts an HTTP server and a web page into each
`go-*2mqtt` bridge. The bridge decides address, credentials and what a write does.

## What is worth protecting

1. **Control of the device behind a bridge**: inverter, battery, charging
   station, air conditioning, appliances.
2. **The secrets of the bridge** (MQTT and cloud credentials), which a diagnostic
   report must never contain.
3. **Personal data** in reports that are meant for a public issue.
4. **Availability of the bridge process.**

## Attackers

| Attacker | Has | In scope |
| --- | --- | --- |
| Device on the LAN | reaches the port where the operator bound it to the network | yes, the reference attacker |
| Web page in the operator's browser | requests with cached Basic credentials, framing, DNS rebinding | yes |
| Text from outside | names, values and errors from devices, clouds and MQTT that reach the page and the reports | yes |
| Reader of a published report | the public variant | yes |
| Local user on the host | files of the data directory | yes for permissions |
| Operator, the bridge's code | configuration, `Backend` | no, but a trap in the interface is a result |

## Entry points

| Entry point | Default | Protection | Code |
| --- | --- | --- | --- |
| Read routes `/api/*`, `/i18n/*`, page assets | standalone: page off, bound to loopback; Home Assistant add-on: page on, reached through Ingress | Basic authentication when a user or password is set | `routes`, `withAuth` in `server.go`, `api.go` |
| `POST /api/write` | with the page | the same, JSON and same-origin check, then the bridge's own decision when `Options.AuthorizeWrite` is set (it can only refuse), 4 KiB body, read deadline | `sameOriginJSON`, `withAuthorizeWrite` in `server.go`, `handleWrite` in `api.go` |
| Event stream `/api/events` | with the page | the same, write deadline per frame, bounded number of streams | `handleEvents` in `api.go` |
| Report and recording routes | with `Options.Reports` | the same as read and write routes, without `Options.AuthorizeWrite`; one device report at a time | `reports.go`, `diagreport/store.go` |
| Report request over MQTT | with a bridge that wires it | one at a time | `DeviceReports` in `reports.go` |
| Routes of the bridge | with `Options.Routes` | authentication; `SameOrigin` is the bridge's to apply | `Options` in `server.go` |
| Data rendered in the page | on | the page's own escaping, content security policy | `static/app.js`, `withSecurityHeaders` |
| Log capture and reports | with `diagreport` | redaction of secrets, hashed identifiers in the public variant | `diagreport/` |

## Outbound connections

None. The page links to GitHub for a prepared issue; the user sends it.

## Expected from libraries

| Module | Expectation |
| --- | --- |
| Go standard library only | `net/http` limits headers and recovers a panicking handler |

## Expected by consumers

- With a password set, no route answers without it.
- A foreign web page cannot trigger a write.
- A write that `Options.AuthorizeWrite` refuses does not reach the `Backend`.
- No secret handed to the redactor appears in any rendering of a report.

## Checks that already run

| Check | Covers | Does not cover |
| --- | --- | --- |
| `server_test.go`, `host_test.go`, `limits_test.go`, `warnings_test.go`, `reports_test.go`, `stream_test.go`, `authorize_test.go` | authentication, `Options.AuthorizeWrite`, Host check, same-origin check, deadlines, limit on open streams | a real browser |
| `TestSecretsInNoRendering` | known secrets in every rendering | secrets nobody registered |
| gosec through golangci-lint, CodeQL (Go), govulncheck | data flow in Go, advisories | `static/app.js` |

## Accepted by decision

| Decision | Where it is recorded |
| --- | --- |
| Without credentials the server is open; standalone bridges bind to loopback by default | `Options` in `server.go` |
| No `X-Frame-Options` and no `frame-ancestors`, because Home Assistant frames the page | `withSecurityHeaders` in `server.go` |
| Plain HTTP; a proxy provides TLS | `Run` in `server.go` |
| Failed logins are logged, at most once a minute, and not throttled: behind a proxy or Ingress many users share one address, and a lock would shut them out | README, `web.login_failed` |
| A user without a password is accepted and logged as a warning; refusing it would stop a bridge that runs today | README, `web.no_password` |

## Slices

The topic letters are those of the method's catalogue: A authentication, C
browsers, E parsers, F injection, G files, I secrets, J concurrency, K supply
chain.

| # | Slice | Files | Topics | Last audit |
| --- | --- | --- | --- | --- |
| 1 | Server and page | `server.go`, `api.go`, `reports.go`, `i18n.go`, `notify.go`, `model.go`, `static/` | A, C, E, F, J | 2026-12-30, `5a9dba7` |
| 2 | Diagnostic reports | `diagreport/` | F, G, I, J | 2026-12-30, `5a9dba7` |
| 3 | Delivery | `.github/`, `Makefile`, `script/` | K | 2026-12-30, `5a9dba7` |
