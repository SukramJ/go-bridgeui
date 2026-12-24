// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-bridgeui Authors.

package diagreport

import (
	"encoding/json"
	"time"
)

// SchemaID names the report format and its version. A reader that finds
// another value does not know the format.
const SchemaID = "go-bridgeui.diagreport/v1"

// Kind is the operation a report records.
type Kind string

// The kinds. A new kind is a new constant and, where it needs one, a new
// body field, which breaks no reader.
const (
	// KindStartup is one start of the bridge: configuration, catalog,
	// MQTT, the first contact upstream, the first discovery.
	KindStartup Kind = "startup"
	// KindConnection is one subject's connection record: a failed first
	// contact, a transition to offline, or one cut on request.
	KindConnection Kind = "connection"
	// KindCommand is one set that failed or was refused, or a subject's
	// recent commands cut on request.
	KindCommand Kind = "command"
	// KindDiscovery is one discovery problem: containment, validation,
	// an oversize bundle, a failed resync.
	KindDiscovery Kind = "discovery"
	// KindDevice is a device profile ([Report.Device]): what a device
	// offers and what the bridge maps of it.
	KindDevice Kind = "device"
	// KindRecording is a learn recording ([Report.Recording]): what a
	// device reported while its user operated it.
	KindRecording Kind = "recording"
)

// Kinds lists the kinds in display order.
func Kinds() []Kind {
	return []Kind{KindStartup, KindConnection, KindCommand, KindDiscovery, KindDevice, KindRecording}
}

// Outcome is how an operation ended.
type Outcome string

// The outcomes.
const (
	OutcomeSucceeded Outcome = "succeeded"
	OutcomeFailed    Outcome = "failed"
	OutcomeCancelled Outcome = "cancelled"
)

// Variant is a rendering of a report.
type Variant string

// The variants.
const (
	// Full carries no secret and every identifier: for the bridge, its
	// operator and an assistant they trust.
	Full Variant = "full"
	// Public has every identifier replaced by a hash stable within the
	// report: what goes into an issue.
	Public Variant = "public"
)

// Responsibility is who acts on a diagnosis.
type Responsibility string

// The responsibilities.
const (
	// ResponsibilityNone: nothing to act on (a success, a cancellation).
	ResponsibilityNone Responsibility = "none"
	// ResponsibilityUser: the user's configuration or action.
	ResponsibilityUser Responsibility = "user"
	// ResponsibilityEnvironment: the network, the broker, the host.
	ResponsibilityEnvironment Responsibility = "environment"
	// ResponsibilityDevice: the device itself.
	ResponsibilityDevice Responsibility = "device"
	// ResponsibilityVendor: the vendor's cloud or firmware.
	ResponsibilityVendor Responsibility = "vendor"
	// ResponsibilityBridge: this software; the report belongs in an
	// issue.
	ResponsibilityBridge Responsibility = "bridge"
)

// Report is one recorded operation of a [Kind].
type Report struct {
	// Schema is [SchemaID].
	Schema string `json:"schema"`
	Kind   Kind   `json:"kind"`
	// Variant is the rendering this value is: [Full] as recorded,
	// [Public] after [Report.Public].
	Variant Variant `json:"variant"`
	ID      string  `json:"id"`
	Bridge  Bridge  `json:"bridge"`
	// Subject is the device or upstream the report is about (a haId, a
	// serial, a site); empty for a bridge-wide operation. It is an
	// identifier: the public variant hashes it.
	Subject string `json:"subject,omitempty"`
	// Model names the subject's product type ("Bosch DWK87FN60",
	// "KEBA P40"); it stays in the public variant.
	Model string `json:"model,omitempty"`
	// Trigger is why the report was cut: "start", "offline", "request",
	// "set", …
	Trigger string    `json:"trigger,omitempty"`
	Start   time.Time `json:"start"`
	End     time.Time `json:"end"`
	Outcome Outcome   `json:"outcome"`
	// Error is the operation's error text, empty on success.
	Error string `json:"error,omitempty"`
	// Environment is the bridge's surroundings as key/value pairs: the
	// sanitised configuration, the broker class, the clock.
	Environment []Attr      `json:"environment,omitempty"`
	Steps       []Step      `json:"steps"`
	Messages    []Message   `json:"messages,omitempty"`
	Log         []LogRecord `json:"log,omitempty"`
	Findings    []Finding   `json:"findings,omitempty"`
	Sections    []Section   `json:"sections,omitempty"`
	// Device is the body of a [KindDevice] report.
	Device *DeviceProfile `json:"device,omitempty"`
	// Recording is the body of a [KindRecording] report.
	Recording *Recording `json:"recording,omitempty"`
	Diagnosis Diagnosis  `json:"diagnosis"`
	// Compact reports that Messages and Log were dropped: a successful
	// operation is kept that way.
	Compact bool `json:"compact,omitempty"`
	// Truncated names each part the size cap shortened.
	Truncated []Truncation `json:"truncated,omitempty"`
	// Identifiers are the values the recorder named as identifying, with
	// their class: the public variant hashes them wherever they appear.
	// The public variant omits the list.
	Identifiers []Identifier `json:"identifiers,omitempty"`
	// Salt keys the public variant's hashes: one random value per
	// report, so a hash is stable within the report and unrelated across
	// reports. The public variant omits it.
	Salt []byte `json:"salt,omitempty"`
}

// Bridge names the software that recorded a report.
type Bridge struct {
	// Name is the bridge's name ("homeconnect2mqtt").
	Name    string `json:"name"`
	Version string `json:"version"`
	Commit  string `json:"commit,omitempty"`
	// Build names a build variant that changes behaviour ("tlspsk").
	Build string `json:"build,omitempty"`
	// Install is how the bridge runs: "addon", "container", "binary".
	Install   string `json:"install,omitempty"`
	GoVersion string `json:"go_version"`
	OS        string `json:"os"`
	Arch      string `json:"arch"`
	// Repository is where issues about the bridge go
	// ("SukramJ/go-homeconnect2mqtt"); empty offers no issue link.
	Repository string `json:"repository,omitempty"`
	// InstallOptions maps Install to the text of the option in the
	// installation dropdown of the repository's bug report form: GitHub
	// preselects an option only on its exact text. Nil means
	// [DefaultInstallOptions]; an Install without an entry leaves the
	// dropdown unset. It configures the issue link and is not part of a
	// report.
	InstallOptions map[string]string `json:"-"`
}

// DefaultInstallOptions are the installation options most bridges' bug
// report forms offer, keyed by [Bridge.Install].
var DefaultInstallOptions = map[string]string{
	"addon":     "Home Assistant add-on",
	"container": "Docker image",
	"binary":    "Binary / systemd (install.sh)",
}

// Attr is one key/value pair. The value is text: numbers, booleans and
// durations in their usual form.
type Attr struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// Identifier is a value that points at a home or a person, with the class
// its public hash is prefixed with ("device", "host", "serial").
type Identifier struct {
	Class string `json:"class"`
	Value string `json:"value"`
}

// StepResult is how a step ended.
type StepResult string

// The step results.
const (
	StepRunning   StepResult = "running"
	StepSucceeded StepResult = "succeeded"
	StepFailed    StepResult = "failed"
	StepSkipped   StepResult = "skipped"
)

// Step is one stage of an operation.
type Step struct {
	Name  string    `json:"name"`
	Start time.Time `json:"start"`
	// DurationMS is the step's duration in milliseconds.
	DurationMS int64      `json:"duration_ms"`
	Result     StepResult `json:"result"`
	Error      *StepError `json:"error,omitempty"`
	Attrs      []Attr     `json:"attrs,omitempty"`
}

// StepError is a step's typed error data.
type StepError struct {
	// Class is the error's type or sentinel name ("CodeResponseError",
	// "ErrUnauthorized").
	Class string `json:"class,omitempty"`
	// Status is a transport status: an HTTP status, an MQTT reason code,
	// a Modbus exception.
	Status string `json:"status,omitempty"`
	// Code is a vendor's own error code.
	Code    string `json:"code,omitempty"`
	Message string `json:"message"`
}

// Message is one exchange of an operation at header level: never a
// payload that may carry a secret.
type Message struct {
	At time.Time `json:"at"`
	// Direction is "out" (the bridge sent it) or "in".
	Direction string `json:"direction"`
	// Channel is the transport: "http", "websocket", "modbus", "mqtt".
	Channel string `json:"channel"`
	// Method is the verb or function: "GET", "POST", "read_holding".
	Method string `json:"method,omitempty"`
	// Resource is the path, topic or register range.
	Resource string `json:"resource,omitempty"`
	Status   string `json:"status,omitempty"`
	// DurationMS is the round trip of a response, in milliseconds.
	DurationMS int64  `json:"duration_ms,omitempty"`
	Size       int    `json:"size,omitempty"`
	Note       string `json:"note,omitempty"`
}

// LogRecord is one captured log record, attributes flattened (a group's
// attribute as "group.key").
type LogRecord struct {
	Time    time.Time `json:"time"`
	Level   string    `json:"level"`
	Message string    `json:"msg"`
	Attrs   []Attr    `json:"attrs,omitempty"`
}

// FindingResult is a probe's verdict.
type FindingResult string

// The finding results.
const (
	FindingOK   FindingResult = "ok"
	FindingWarn FindingResult = "warn"
	FindingFail FindingResult = "fail"
)

// Finding is one result of an active probe: a TCP connect, a DNS lookup,
// a TLS handshake, a Modbus unit scan.
type Finding struct {
	Check  string        `json:"check"`
	Result FindingResult `json:"result"`
	Detail string        `json:"detail,omitempty"`
	Attrs  []Attr        `json:"attrs,omitempty"`
}

// Section is a part of a report the bridge supplies in its own terms: a
// title, its source and content as key/value pairs and free text. The
// bridge leaves out its secrets; the public variant hashes the values by
// key as it does log attributes and scrubs the text.
type Section struct {
	Source string `json:"source"`
	Title  string `json:"title"`
	Attrs  []Attr `json:"attrs,omitempty"`
	Text   string `json:"text,omitempty"`
}

// Diagnosis is what a report's signals mean.
type Diagnosis struct {
	Code           Code           `json:"code"`
	Responsibility Responsibility `json:"responsibility"`
	// Summary is the English default text; a user interface translates
	// by Code.
	Summary string `json:"summary"`
	// Steps are what to try, in order.
	Steps []Guide `json:"steps,omitempty"`
	// Evidence are the signals the classifier read.
	Evidence []string `json:"evidence,omitempty"`
}

// Guide is one guided step: a stable id a user interface translates, and
// its English default text.
type Guide struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

// Truncation names a part the size cap shortened and how many entries it
// dropped.
type Truncation struct {
	Part    string `json:"part"`
	Dropped int    `json:"dropped"`
}

// Summary is a report's head: what a list of reports shows.
type Summary struct {
	ID             string         `json:"id"`
	Kind           Kind           `json:"kind"`
	Subject        string         `json:"subject,omitempty"`
	Model          string         `json:"model,omitempty"`
	Trigger        string         `json:"trigger,omitempty"`
	Start          time.Time      `json:"start"`
	End            time.Time      `json:"end"`
	Outcome        Outcome        `json:"outcome"`
	Code           Code           `json:"code"`
	Responsibility Responsibility `json:"responsibility"`
	Summary        string         `json:"summary"`
}

// Summary returns r's head.
func (r *Report) Summary() Summary {
	return Summary{
		ID: r.ID, Kind: r.Kind, Subject: r.Subject, Model: r.Model, Trigger: r.Trigger,
		Start: r.Start, End: r.End, Outcome: r.Outcome,
		Code: r.Diagnosis.Code, Responsibility: r.Diagnosis.Responsibility, Summary: r.Diagnosis.Summary,
	}
}

// clone is a deep copy of r.
func (r *Report) clone() *Report {
	b, err := json.Marshal(r)
	if err != nil {
		// A Report holds only JSON-safe values; this cannot fail.
		panic("diagreport: clone: " + err.Error())
	}
	var c Report
	if err := json.Unmarshal(b, &c); err != nil {
		panic("diagreport: clone: " + err.Error())
	}
	return &c
}
