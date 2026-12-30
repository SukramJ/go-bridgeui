// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-bridgeui Authors.

// Package diagreport is the diagnostic report of the go-*2mqtt bridges:
// one versioned record per operation (schema [SchemaID]), the diagnosis
// read from it, and its renderings — the full report a bridge keeps and
// its operator hands to an assistant, the public one fit for an issue
// tracker, and the issue text that carries the public one inline.
//
// The frame is the same for every [Kind] and every bridge: a head (id,
// kind, bridge build, subject, model, trigger, start, end, outcome), the
// environment, the steps with typed error data, the messages at header
// level, a log capture at debug level whatever the console's level, probe
// findings, the bridge's sections, the [Diagnosis], and for the two
// onboarding kinds a [DeviceProfile] (what a device offers and what the
// bridge maps of it) or a [Recording] (what a device reported while its
// user operated it).
//
// A bridge wires three pieces once at start:
//
//	red := diagreport.NewRedactor(cfg.MQTTPassword, cfg.WebPassword)
//	capture := diagreport.NewCapture(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: levelVar}), diagreport.CaptureOptions{Redactor: red})
//	slog.SetDefault(slog.New(capture))
//	store, err := diagreport.Open(diagreport.Options{Dir: dataDir, Bridge: build, Capture: capture, Catalog: codes, Classifiers: classify})
//
// and records an operation as
//
//	rec := store.Begin(diagreport.KindConnection, diagreport.Begin{Subject: haID, Model: model})
//	rec.Identify("device", haID, host)
//	st := rec.Step("handshake")
//	err := handshake(rec.Context(ctx))
//	st.End(err)
//	report := rec.Finish(err)
//
// The console keeps its own level (the wrapped handler's): a bridge's
// maintenance log level still governs stderr, while every debug record of
// an open operation reaches its report.
//
// [Classifier]s read a finished report and the operation's error into a
// stable [Code] from the [Catalog]: who is [Responsibility] for acting, the
// guided steps, the evidence. The package brings the codes every bridge
// shares ([CommonCatalog]: configuration, MQTT, discovery, the fallbacks)
// with English default texts; a user interface translates by code and
// step id.
//
// Secrets are kept out of a report, in every rendering. The [Redactor] works
// at the source: a log or step attribute whose key names a secret is
// replaced, every secret value it knows is scrubbed from every text and name,
// also in the forms JSON, a URL, HTML, quotes and base64 give it, and
// "password=…" or "Bearer …" in a text is cut. A secret it learns later is
// left out of older reports when [Store.Get] reads them. [Report.Public]
// additionally replaces every identifier that points at a home or a
// person by a hash stable within the report, so references stay readable:
// the identifiers the recorder named ([Recorder.Identify]), attribute values
// whose key names one (a host, a serial, an SSID, a coordinate), and in free text IP and
// MAC addresses, URLs, e-mail addresses, the user of a home directory and
// the host in a lookup, dial or certificate error. The model, firmware and
// the device's feature schema stay, and so does any other name in a free
// text: a bridge has to name its broker, logins, networks and devices with
// [Recorder.Identify].
//
// [Store] keeps the newest reports per kind in a directory, so a report
// survives the restart that often follows a failure; a successful
// operation is kept compact, without log and messages. A long log text is
// cut as it is captured ([Capture]), and a report is capped
// at [DefaultMaxBytes]; [Report.Issue] is capped at [IssueMaxChars], below
// GitHub's limit for an issue body. In Markdown the text of a device, a cloud
// or a user is shown as code, so that it is neither link, mention nor HTML.
//
// The package depends on the standard library only, like the rest of
// this module, and not on the dashboard server, so it can move to a module
// of its own later.
package diagreport
