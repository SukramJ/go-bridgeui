// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-bridgeui Authors.

package diagreport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Known secrets and identifiers of the test bridge.
const (
	mqttPassword = "mqtt-S3cret-pw"
	devicePSK    = "cHNrLXNlY3JldC12YWx1ZQ"
	apiToken     = "eyJhbGciOiJIUzI1NiJ9.tok.en"
	haID         = "SIEMENS-HB676G5S6-68A40E123456"
	deviceIP     = "192.168.17.42"
	deviceMAC    = "68:a4:0e:12:34:56"
	siteName     = "Holiday Home Bergstrasse"
)

type fixture struct {
	console *bytes.Buffer
	level   *slog.LevelVar
	capture *Capture
	store   *Store
	log     *slog.Logger
}

func newFixture(t *testing.T, opts Options) *fixture {
	t.Helper()
	f := &fixture{console: &bytes.Buffer{}, level: &slog.LevelVar{}}
	f.level.Set(slog.LevelInfo)
	red := NewRedactor(mqttPassword, devicePSK)
	f.capture = NewCapture(slog.NewTextHandler(f.console, &slog.HandlerOptions{Level: f.level}), CaptureOptions{Redactor: red})
	f.log = slog.New(f.capture)
	opts.Capture = f.capture
	opts.Bridge = Bridge{Name: "testbridge", Version: "1.2.3", Repository: "SukramJ/go-testbridge"}
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.DiscardHandler)
	}
	s, err := Open(opts)
	if err != nil {
		t.Fatal(err)
	}
	f.store = s
	return f
}

// renderings returns every rendering of r.
func renderings(t *testing.T, r *Report) map[string]string {
	t.Helper()
	full, err := r.JSON(Full)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := r.JSON(Public)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := r.IssueURL(Bridge{Repository: "SukramJ/go-testbridge"})
	dec, _ := url.QueryUnescape(u)
	return map[string]string{
		"json-full": string(full), "json-public": string(pub),
		"md-full": r.Markdown(Full), "md-public": r.Markdown(Public),
		"issue": r.Issue(), "issue-url": dec,
	}
}

// recordConnection records a failing connection that logs, steps and
// quotes every secret and identifier in every way a bridge might.
func recordConnection(f *fixture, err error) *Report {
	rec := f.store.Begin(KindConnection, Begin{Subject: haID, Model: "Bosch HB676G5S6", Trigger: "offline"})
	rec.Identify("device", haID)
	rec.Identify("host", deviceIP)
	rec.Env("mqtt_password", mqttPassword)
	rec.Env("broker", "mqtt://user:"+mqttPassword+"@broker.lan:1883")
	rec.Env("site", siteName)
	ctx := rec.Context(context.Background())
	f.log.DebugContext(ctx, "dial", "host", deviceIP, "psk64", devicePSK, "mac", deviceMAC)
	f.log.Debug("handshake", "ha_id", haID, "token", apiToken, "detail", "Authorization: Bearer "+apiToken)
	f.log.Info("other device", "ha_id", "OTHER-DEVICE-0000000000")
	st := rec.Step("connect", Attr{Key: "host", Value: deviceIP})
	st.Attr("password", mqttPassword)
	st.End(fmt.Errorf("dial tcp %s:443 (mac %s, psk %s): %w", deviceIP, deviceMAC, devicePSK, err))
	rec.Message(Message{Direction: "out", Channel: "websocket", Method: "GET", Resource: "/ro/allMandatoryValues?ha=" + haID, Status: "timeout"})
	rec.Finding(Finding{Check: "tcp", Result: FindingFail, Detail: "no answer from " + deviceIP + " for " + siteName})
	rec.Section(Section{Source: "profile", Title: "Profile", Attrs: []Attr{{Key: "serial", Value: "68A40E123456"}, {Key: "model", Value: "HB676G5S6"}}, Text: "psk=" + devicePSK})
	return rec.Finish(err)
}

func TestSecretsInNoRendering(t *testing.T) {
	f := newFixture(t, Options{})
	f.capture.Redactor().AddSecret(apiToken)
	r := recordConnection(f, errors.New("i/o timeout"))
	for name, text := range renderings(t, r) {
		for _, secret := range []string{mqttPassword, devicePSK, apiToken} {
			if strings.Contains(text, secret) {
				t.Errorf("%s contains secret %q", name, secret)
			}
		}
	}
	if strings.Contains(f.console.String(), devicePSK) {
		t.Errorf("console got the debug record with the PSK: %s", f.console)
	}
	kept, err := f.store.Get(r.ID)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(kept)
	for _, secret := range []string{mqttPassword, devicePSK, apiToken} {
		if bytes.Contains(b, []byte(secret)) {
			t.Errorf("kept report contains %q", secret)
		}
	}
}

func TestSecretsCaughtByKeyAndPatternWithoutValues(t *testing.T) {
	var red *Redactor // no known values
	for _, tc := range []struct{ in, gone string }{
		{"login with password=hunter2x failed", "hunter2x"},
		{`{"api_key": "abcdef123456"}`, "abcdef123456"},
		{"Authorization: Bearer abc.def.ghi", "abc.def.ghi"},
		{"mqtt://bob:pa55word@broker:1883", "pa55word"},
	} {
		if got := red.Text(tc.in); strings.Contains(got, tc.gone) {
			t.Errorf("Text(%q) = %q", tc.in, got)
		}
	}
	for _, k := range []string{"password", "MQTT_PASSWORD", "cloud.refresh_token", "psk64", "client_secret", "x_api_key"} {
		if !red.SecretKey(k) {
			t.Errorf("SecretKey(%q) = false", k)
		}
	}
	for _, k := range []string{"key", "feature", "topic"} {
		if red.SecretKey(k) {
			t.Errorf("SecretKey(%q) = true", k)
		}
	}
	r := NewRedactor("ab", "  ") // too short: ignored
	r.AddSecretKey("PIN")
	if got := r.Text("ab cd"); got != "ab cd" {
		t.Errorf("short secret shredded text: %q", got)
	}
	if !r.SecretKey("device.pin") {
		t.Error("added secret key not recognised")
	}
}

func TestPublicHashesIdentifiers(t *testing.T) {
	f := newFixture(t, Options{})
	r := recordConnection(f, errors.New("i/o timeout"))
	full, _ := r.JSON(Full)
	pub, _ := r.JSON(Public)
	for _, id := range []string{haID, deviceIP, deviceMAC, siteName, "broker.lan", "68A40E123456"} {
		if !bytes.Contains(full, []byte(id)) {
			t.Errorf("full variant lacks %q", id)
		}
		if bytes.Contains(pub, []byte(id)) || strings.Contains(r.Issue(), id) {
			t.Errorf("public variant contains %q", id)
		}
	}
	for _, keep := range []string{"Bosch HB676G5S6", "HB676G5S6", "connect", "testbridge", "1.2.3", "ip-private-"} {
		if !bytes.Contains(pub, []byte(keep)) {
			t.Errorf("public variant lost %q", keep)
		}
	}
	p := r.Public()
	if p.Salt != nil || p.Identifiers != nil || p.Variant != Public {
		t.Errorf("public variant keeps salt/identifiers or wrong variant: %+v", p.Variant)
	}
	// Stable within the report: the subject's hash is the one in the
	// step's resource and in the log.
	if !strings.Contains(p.Messages[0].Resource, p.Subject) {
		t.Errorf("resource %q does not carry the subject hash %q", p.Messages[0].Resource, p.Subject)
	}
	again := r.Public()
	if again.Subject != p.Subject {
		t.Error("public variant not stable for the same report")
	}
	if pp := p.Public(); pp.Subject != p.Subject {
		t.Error("public of public changed")
	}
}

func TestPublicValueRules(t *testing.T) {
	r := &Report{Schema: SchemaID, Kind: KindDevice, Variant: Full, ID: "device-0123456789abcdef", Salt: []byte("salt")}
	r.Device = &DeviceProfile{
		Identity: []Attr{{Key: "brand", Value: "Bosch"}, {Key: "name", Value: "Kitchen hood"}, {Key: "firmware", Value: "1.4"}, {Key: "colour", Value: "steel"}},
		Capabilities: []Capability{
			{Key: "VentingLevel", Type: "enum", Values: []string{"FanOff", "FanStage01"}, Value: "FanStage01", Coverage: CoverageCurated},
			{Key: "Name", Type: "string", Value: "Kitchen hood", Coverage: CoverageUnknown},
			{Key: "Power", Type: "int", Value: "47", Coverage: CoverageGeneric},
		},
	}
	r.Recording = &Recording{Changes: []Change{
		{Key: "VentingLevel", From: "FanOff", To: "FanStage01"},
		{Key: "Name", From: "a-name", To: "b-name"},
		{Key: "Cooking.Hood.Program", From: "Venting", To: "Automatic"},
		{Key: "Network.SSID", From: "MyHomeWifi", To: "Other " + "10.1.2.3"},
	}}
	p := r.Public()
	id := map[string]string{}
	for _, a := range p.Device.Identity {
		id[a.Key] = a.Value
	}
	if id["brand"] != "Bosch" || id["firmware"] != "1.4" {
		t.Errorf("descriptive identity hashed: %v", id)
	}
	if id["name"] == "Kitchen hood" || id["colour"] == "steel" {
		t.Errorf("identifying identity kept: %v", id)
	}
	caps := p.Device.Capabilities
	if caps[0].Value != "FanStage01" || caps[2].Value != "47" || caps[1].Value == "Kitchen hood" {
		t.Errorf("capability values: %+v", caps)
	}
	ch := p.Recording.Changes
	if ch[0].To != "FanStage01" || ch[1].To == "b-name" || ch[2].To != "Automatic" || ch[3].From == "MyHomeWifi" || strings.Contains(ch[3].To, "10.1.2.3") {
		t.Errorf("recording changes: %+v", ch)
	}
}

func TestPublicScrubsAddressesInText(t *testing.T) {
	r := &Report{
		Schema: SchemaID, Kind: KindStartup, ID: "startup-0123456789abcdef", Variant: Full,
		Error: "dial fe80::1%eth0 and 10.0.0.7:1883 via https://cloud.example.com/v1/x?k=1 from aa-bb-cc-dd-ee-ff, digest 0123456789abcdef0123456789abcdef, count 123456789012",
	}
	p := r.Public()
	for _, gone := range []string{"fe80::1", "10.0.0.7", "cloud.example.com", "aa-bb-cc-dd-ee-ff", "0123456789abcdef0123456789abcdef"} {
		if strings.Contains(p.Error, gone) {
			t.Errorf("error keeps %q: %s", gone, p.Error)
		}
	}
	for _, keep := range []string{":1883", "https://", "123456789012", "ip-linklocal-", "ip-private-"} {
		if !strings.Contains(p.Error, keep) {
			t.Errorf("error lost %q: %s", keep, p.Error)
		}
	}
}

func TestCaptureRoutingAndConsoleLevel(t *testing.T) {
	f := newFixture(t, Options{})
	a := f.store.Begin(KindConnection, Begin{Subject: "dev-a", KeepLog: true})
	b := f.store.Begin(KindCommand, Begin{Subject: "dev-b", KeepLog: true})
	g := f.store.Begin(KindStartup, Begin{Global: true, KeepLog: true})
	f.log.Debug("for a", "device", "dev-a")
	f.log.Debug("for b by context", "device", "elsewhere")
	f.log.DebugContext(b.Context(context.Background()), "ctx b")
	f.log.With("sn", "dev-b").WithGroup("g").Info("grouped b", "x", 1)
	f.log.Debug("nobody")
	msgs := func(r *Report) []string {
		out := make([]string, 0, len(r.Log))
		for _, l := range r.Log {
			out = append(out, l.Message)
		}
		return out
	}
	ra, rb, rg := a.Finish(nil), b.Finish(nil), g.Finish(nil)
	if got := strings.Join(msgs(ra), ","); got != "for a" {
		t.Errorf("a got %q", got)
	}
	if got := strings.Join(msgs(rb), ","); got != "ctx b,grouped b" {
		t.Errorf("b got %q", got)
	}
	if len(rg.Log) != 5 {
		t.Errorf("global got %d records", len(rg.Log))
	}
	var grouped LogRecord
	for _, l := range rb.Log {
		if l.Message == "grouped b" {
			grouped = l
		}
	}
	if len(grouped.Attrs) != 2 || grouped.Attrs[1].Key != "g.x" {
		t.Errorf("grouped attrs: %+v", grouped.Attrs)
	}
	if strings.Contains(f.console.String(), "for a") || !strings.Contains(f.console.String(), "grouped b") {
		t.Errorf("console ignores its level: %s", f.console)
	}
	f.level.Set(slog.LevelDebug)
	f.log.Debug("now on console")
	if !strings.Contains(f.console.String(), "now on console") {
		t.Error("console level change not honoured")
	}
	if !f.capture.Enabled(context.Background(), slog.LevelDebug) || f.capture.Enabled(context.Background(), slog.LevelDebug-4) {
		t.Error("Enabled gate")
	}
	if got := f.capture.Records(2); len(got) != 2 || got[1].Message != "now on console" {
		t.Errorf("Records: %+v", got)
	}
	if f.capture.WithGroup("") != slog.Handler(f.capture) {
		t.Error("empty group must return the handler")
	}
}

func TestHistoryAndRingBounds(t *testing.T) {
	inner := slog.NewTextHandler(&bytes.Buffer{}, nil)
	c := NewCapture(inner, CaptureOptions{RingSize: 3, SubjectRingSize: 2, MaxSubjects: 1})
	s, err := Open(Options{Capture: c})
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(c)
	for i := range 4 {
		log.Debug(fmt.Sprint("a", i), "device", "A")
	}
	log.Debug("b0", "device", "B") // evicts A's ring
	if got := c.c.history("A", time.Time{}); got != nil {
		t.Errorf("evicted subject has history: %v", got)
	}
	r := s.Begin(KindConnection, Begin{Subject: "B", History: time.Hour, KeepLog: true}).Finish(errors.New("x"))
	if len(r.Log) != 1 || r.Log[0].Message != "b0" {
		t.Errorf("history: %+v", r.Log)
	}
	g := s.Begin(KindStartup, Begin{Global: true, History: time.Hour}).Finish(errors.New("x"))
	if len(g.Log) != 3 {
		t.Errorf("global ring bound: %d", len(g.Log))
	}
}

func TestStepsOutcomeAndDiagnosis(t *testing.T) {
	codes := Catalog{"device-unreachable": {Responsibility: ResponsibilityEnvironment, Summary: "The device does not answer.", Steps: []Guide{{ID: "check-network", Text: "Check the network."}}}}
	unreachable := errors.New("unreachable")
	cls := func(r *Report, err error) (Code, []string, bool) {
		if errors.Is(err, unreachable) {
			return "device-unreachable", []string{"step connect failed"}, true
		}
		if errors.Is(err, os.ErrPermission) {
			return "not-in-catalog", nil, true
		}
		return "", nil, false
	}
	type httpErr struct{ error }
	f := newFixture(t, Options{Catalog: codes, Classifiers: []Classifier{cls}, Describe: func(err error) *StepError {
		var h httpErr
		if errors.As(err, &h) {
			return &StepError{Class: "httpErr", Status: "403"}
		}
		return nil
	}})

	rec := f.store.Begin(KindConnection, Begin{Subject: "x"})
	rec.Step("resolve").End(nil)
	rec.Step("probe").Skip("not needed")
	rec.Step("login").End(httpErr{errors.New("forbidden")})
	rec.Step("left open")
	rec.Step("explicit").Fail(StepError{Class: "Exception", Status: "0x02", Message: "illegal address"})
	r := rec.Finish(fmt.Errorf("connect: %w", unreachable))
	if r.Outcome != OutcomeFailed || r.Diagnosis.Code != "device-unreachable" || r.Diagnosis.Responsibility != ResponsibilityEnvironment {
		t.Fatalf("diagnosis: %+v", r.Diagnosis)
	}
	want := []StepResult{StepSucceeded, StepSkipped, StepFailed, StepFailed, StepFailed}
	for i, s := range r.Steps {
		if s.Result != want[i] {
			t.Errorf("step %d %s = %s", i, s.Name, s.Result)
		}
	}
	if e := r.Steps[2].Error; e == nil || e.Status != "403" || e.Message != "forbidden" {
		t.Errorf("described error: %+v", e)
	}
	if r2 := rec.Finish(nil); r2.ID != r.ID || r2.Outcome != OutcomeFailed {
		t.Error("second Finish must return the first report")
	}
	rec.Step("after finish").End(nil) // no effect, no panic
	rec.Env("k", "v")

	for _, tc := range []struct {
		err  error
		code Code
	}{
		{nil, CodeOK},
		{context.Canceled, CodeCancelled},
		{errors.New("boom"), CodeInternal},
		{os.ErrPermission, CodeInternal},
	} {
		r := f.store.Begin(KindCommand, Begin{}).Finish(tc.err)
		if r.Diagnosis.Code != tc.code {
			t.Errorf("err %v: code %s, want %s", tc.err, r.Diagnosis.Code, tc.code)
		}
	}
	var nilRec *Recorder
	nilRec.Identify("x", "y")
	if nilRec.Finish(nil) != nil || nilRec.ID() != "" {
		t.Error("nil recorder")
	}
	if FromContext(rec.Context(context.Background())) != rec || FromContext(context.Background()) != nil {
		t.Error("FromContext")
	}
	if got := describeDefault(fmt.Errorf("wrap: %w", &os.PathError{Op: "open", Path: "/x", Err: os.ErrNotExist})); got.Class != "" && got.Class != "fs.PathError" {
		t.Errorf("default class %q", got.Class)
	}
}

func TestCompactOnSuccess(t *testing.T) {
	f := newFixture(t, Options{})
	rec := f.store.Begin(KindConnection, Begin{Subject: "d"})
	f.log.Debug("x", "device", "d")
	rec.Message(Message{Direction: "out", Channel: "http"})
	r := rec.Finish(nil)
	if !r.Compact || r.Log != nil || r.Messages != nil {
		t.Errorf("successful report not compact: %+v", r)
	}
	if !strings.Contains(r.Markdown(Full), "not kept") {
		t.Error("compact note missing")
	}
}

func TestDeviceProfileAndCoverage(t *testing.T) {
	f := newFixture(t, Options{})
	for _, tc := range []struct {
		known bool
		caps  []Capability
		code  Code
	}{
		{false, []Capability{{Key: "a", Coverage: CoverageGeneric}}, CodeDeviceUnsupported},
		{true, []Capability{{Key: "a", Coverage: CoverageCurated}, {Key: "b", Coverage: CoverageUnknown}}, CodeDevicePartial},
		{true, []Capability{{Key: "a", Coverage: CoverageCurated}}, CodeOK},
	} {
		rec := f.store.Begin(KindDevice, Begin{Subject: "d", Model: "M1"})
		rec.SetDevice(DeviceProfile{Known: tc.known, Capabilities: tc.caps})
		r := rec.Finish(nil)
		if r.Diagnosis.Code != tc.code {
			t.Errorf("known=%v: code %s, want %s", tc.known, r.Diagnosis.Code, tc.code)
		}
	}
	rec := f.store.Begin(KindDevice, Begin{Subject: "d", Model: "M1"})
	rec.SetDevice(DeviceProfile{Known: true, Identity: []Attr{{Key: "model", Value: "M1"}}, Capabilities: []Capability{
		{Key: "z", Coverage: CoverageCurated, Mapping: "fan"},
		{Key: "a", Coverage: CoverageCurated},
		{Key: "u", Coverage: CoverageUnknown, Type: "enum", Values: []string{"X", "Y"}, Value: "X", Entities: []Entity{{Platform: "sensor", Category: "diagnostic"}}},
		{Key: "s", Coverage: CoverageSkipped, Reason: "write only"},
	}})
	r := rec.Finish(nil)
	keys := make([]string, 0, len(r.Device.Capabilities))
	for _, c := range r.Device.Capabilities {
		keys = append(keys, c.Key)
	}
	if strings.Join(keys, "") != "usaz" {
		t.Errorf("work list order %v", keys)
	}
	if r.Device.Coverage[CoverageCurated] != 2 || r.Device.Coverage[CoverageUnknown] != 1 {
		t.Errorf("coverage %v", r.Device.Coverage)
	}
	md := r.Markdown(Public)
	for _, want := range []string{"### Device", "unknown 1", "X, Y", "sensor/diagnostic", "write only"} {
		if !strings.Contains(md, want) {
			t.Errorf("markdown lacks %q:\n%s", want, md)
		}
	}
	if r.IssueForm() != IssueFormDevice || !strings.Contains(r.Title(), "(M1)") {
		t.Errorf("form %s title %s", r.IssueForm(), r.Title())
	}
}

func TestRecording(t *testing.T) {
	f := newFixture(t, Options{})
	rec := f.store.Begin(KindRecording, Begin{Subject: "hood", Model: "DWK87FN60"})
	rec.StartRecording([]Attr{{Key: "VentingLevel", Value: "FanOff"}}, 15*time.Minute, 0)
	rec.Mark("chose stage 3 on the hood", "motor faster, 47 W")
	rec.Change("VentingLevel", "FanOff", "FanStage03")
	rec.Change("VentingLevel", "FanStage03", "FanStage03") // unchanged: ignored
	rec.Event("ProgramStarted", "Venting")
	rec.StopRecording("user")
	r := rec.Finish(nil)
	if r.Diagnosis.Code != CodeRecorded || len(r.Recording.Changes) != 1 || r.Recording.Stopped != "user" {
		t.Fatalf("recording: %+v %+v", r.Diagnosis, r.Recording)
	}
	md := r.Markdown(Full)
	for _, want := range []string{"### Recording", "**▶** `chose stage 3", "`FanOff` → `FanStage03`", "event `ProgramStarted`", "push"} {
		if !strings.Contains(md, want) {
			t.Errorf("markdown lacks %q:\n%s", want, md)
		}
	}
	// Recording calls on a non-recording report do nothing.
	other := f.store.Begin(KindCommand, Begin{})
	other.Change("k", "a", "b")
	other.Mark("x", "")
	other.Event("e", "")
	other.StopRecording("user")
	if other.Finish(nil).Recording != nil {
		t.Error("recording body on a command report")
	}
}

func TestStorePersistsAndPrunes(t *testing.T) {
	dir := t.TempDir()
	var heads []Summary
	f := newFixture(t, Options{Dir: dir, Keep: 2, OnReport: func(s Summary) { heads = append(heads, s) }})
	clock := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	f.store.opts.Now = func() time.Time { clock = clock.Add(time.Second); return clock }
	ids := make([]string, 0, 3)
	for i := range 3 {
		ids = append(ids, f.store.Begin(KindCommand, Begin{Trigger: fmt.Sprint(i)}).Finish(errors.New("x")).ID)
	}
	f.store.Begin(KindStartup, Begin{}).Finish(nil)
	if len(heads) != 4 {
		t.Errorf("OnReport called %d times", len(heads))
	}
	if got := f.store.List(KindCommand); len(got) != 2 || got[0].ID != ids[2] || got[1].ID != ids[1] {
		t.Errorf("list: %+v", got)
	}
	if _, err := f.store.Get(ids[0]); !errors.Is(err, ErrNotFound) {
		t.Errorf("pruned report still there: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ids[0]+".json")); !os.IsNotExist(err) {
		t.Error("pruned file still on disk")
	}
	st, err := os.Stat(filepath.Join(dir, ids[2]+".json"))
	if err != nil || runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Errorf("file mode: %v %v", st, err)
	}
	// A junk file and a foreign one are skipped on reopen.
	_ = os.WriteFile(filepath.Join(dir, "command-ffffffffffffffff.json"), []byte("{"), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("x"), 0o600)
	s2, err := Open(Options{Dir: dir, Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	if got := s2.List(""); len(got) != 3 {
		t.Errorf("reopened list: %d", len(got))
	}
	r, err := s2.Get(ids[2])
	if err != nil || r.Trigger != "2" {
		t.Errorf("reopened get: %v %v", r, err)
	}
	for _, bad := range []string{"../etc/passwd", "command-zz", ""} {
		if _, err := s2.Get(bad); !errors.Is(err, ErrNotFound) {
			t.Errorf("Get(%q): %v", bad, err)
		}
	}
	if len(s2.Catalog()) < len(CommonCatalog()) {
		t.Error("catalog")
	}
}

// Beyond the bound the failed reports of a device or a recording go before those
// that hold data, oldest first, but never the newest, which was just asked for.
// Of the other kinds the oldest goes: there a failure is what a report is for.
func TestStorePrunesFailedDeviceReportsFirst(t *testing.T) {
	for kind, want := range map[Kind]string{KindDevice: "6 4 1", KindRecording: "6 4 1", KindCommand: "6 5 4"} {
		f := newFixture(t, Options{Dir: t.TempDir(), Keep: 3})
		clock := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
		f.store.opts.Now = func() time.Time { clock = clock.Add(time.Second); return clock }
		finish := func(trigger string, err error) {
			f.store.Begin(kind, Begin{Trigger: trigger}).Finish(err)
		}
		for i, failed := range []bool{false, false, true, true, false, true, true} {
			var err error
			if failed {
				err = errors.New("x")
			}
			finish(fmt.Sprint(i), err)
		}
		got := make([]string, 0, 3)
		for _, h := range f.store.List(kind) {
			got = append(got, h.Trigger)
		}
		if strings.Join(got, " ") != want {
			t.Errorf("%s: kept %v, want %s", kind, got, want)
		}
	}
}

// A report the disk refuses stays readable for as long as the list has it,
// and no longer: the bound per kind holds for the memory as for the files.
func TestStoreKeepsWhatTheDiskRefuses(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "reports")
	f := newFixture(t, Options{Dir: dir, Keep: 2})
	clock := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	f.store.opts.Now = func() time.Time { clock = clock.Add(time.Second); return clock }
	// Without its directory every write fails, on every platform.
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0, 4)
	for i := range 4 {
		ids = append(ids, f.store.Begin(KindCommand, Begin{Trigger: fmt.Sprint(i)}).Finish(errors.New("x")).ID)
	}
	listed := f.store.List(KindCommand)
	if len(listed) != 2 {
		t.Fatalf("list: %d reports, want 2", len(listed))
	}
	for _, h := range listed {
		r, err := f.store.Get(h.ID)
		if err != nil || r.ID != h.ID {
			t.Errorf("listed report %s: %v", h.ID, err)
			continue
		}
		r.Trigger = "changed"
		if again, _ := f.store.Get(h.ID); again.Trigger == "changed" {
			t.Error("Get returns shared state")
		}
	}
	for _, id := range ids[:2] {
		if _, err := f.store.Get(id); !errors.Is(err, ErrNotFound) {
			t.Errorf("dropped report %s: %v", id, err)
		}
	}
	if n := len(f.store.mem); n != 2 {
		t.Errorf("%d reports in memory, want 2", n)
	}

	// Once the disk takes files again, new reports go there and push the
	// ones in memory out.
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		f.store.Begin(KindCommand, Begin{}).Finish(errors.New("x"))
	}
	if n := len(f.store.mem); n != 0 {
		t.Errorf("%d reports in memory after the disk came back, want 0", n)
	}
	for _, h := range f.store.List(KindCommand) {
		if _, err := f.store.Get(h.ID); err != nil {
			t.Errorf("report on disk: %v", err)
		}
	}
}

func TestStoreInMemory(t *testing.T) {
	s, err := Open(Options{})
	if err != nil {
		t.Fatal(err)
	}
	r := s.Begin(KindStartup, Begin{}).Finish(nil)
	got, err := s.Get(r.ID)
	if err != nil || got.ID != r.ID {
		t.Fatalf("get: %v", err)
	}
	got.Model = "changed"
	if again, _ := s.Get(r.ID); again.Model == "changed" {
		t.Error("Get returns shared state")
	}
	if _, err := Open(Options{Dir: t.TempDir() + "/f\x00"}); err == nil {
		t.Error("invalid dir accepted")
	}
}

func TestSizeCap(t *testing.T) {
	f := newFixture(t, Options{MaxBytes: 20000})
	rec := f.store.Begin(KindRecording, Begin{Subject: "d", KeepLog: true})
	rec.StartRecording(nil, time.Minute, time.Second)
	for i := range 400 {
		f.log.Debug(strings.Repeat("x", 100), "device", "d", "i", i)
		rec.Message(Message{Direction: "in", Channel: "modbus", Resource: fmt.Sprint(i)})
		rec.Change(fmt.Sprint("k", i), "a", "b")
	}
	r := rec.Finish(nil)
	b, _ := json.Marshal(r)
	if len(b) > 20000 {
		t.Errorf("capped report is %d bytes", len(b))
	}
	parts := map[string]bool{}
	for _, tr := range r.Truncated {
		parts[tr.Part] = tr.Dropped > 0
	}
	if !parts["log"] || !parts["messages"] {
		t.Errorf("truncations: %+v", r.Truncated)
	}
	if !strings.Contains(r.Markdown(Full), "Shortened:") {
		t.Error("markdown does not name the cut")
	}
}

func TestIssueTextAndURL(t *testing.T) {
	f := newFixture(t, Options{})
	small := f.store.Begin(KindStartup, Begin{}).Finish(errors.New("config: MQTT_HOST missing"))
	u, inline := small.IssueURL(Bridge{Repository: "SukramJ/go-testbridge"})
	if !inline || !strings.HasPrefix(u, "https://github.com/SukramJ/go-testbridge/issues/new?") || len(u) > IssueURLMaxChars {
		t.Errorf("small: inline=%v len=%d %s", inline, len(u), u)
	}
	q, _ := url.Parse(u)
	if q.Query().Get("template") != IssueFormBug || !strings.Contains(q.Query().Get(IssueField), "```json") {
		t.Errorf("query: %v", q.Query())
	}

	rec := f.store.Begin(KindDevice, Begin{Subject: "d", Model: "Big"})
	caps := make([]Capability, 0, 3000)
	for i := range 3000 {
		caps = append(caps, Capability{Key: fmt.Sprintf("Feature.%04d.%s", i, strings.Repeat("y", 30)), Type: "int", Value: "1", Coverage: CoverageGeneric})
	}
	rec.SetDevice(DeviceProfile{Known: true, Capabilities: caps})
	big := rec.Finish(nil)
	text := big.Issue()
	if len(text) > IssueMaxChars {
		t.Errorf("issue text %d chars", len(text))
	}
	if !strings.Contains(text, "Attach the public report file") {
		t.Error("oversize issue does not say to attach the file")
	}
	u, inline = big.IssueURL(Bridge{Repository: "SukramJ/go-testbridge"})
	if inline || len(u) > IssueURLMaxChars || !strings.Contains(u, "device_support.yml") {
		t.Errorf("big: inline=%v len=%d", inline, len(u))
	}

	mid := f.store.Begin(KindDevice, Begin{Subject: "d", Model: "Mid"})
	mid.SetDevice(DeviceProfile{Known: true, Capabilities: caps[:300]})
	for i := range 2000 {
		f.log.Debug(strings.Repeat("z", 80), "device", "d", "i", i)
	}
	m := mid.Finish(nil)
	text = m.Issue()
	if len(text) > IssueMaxChars || !strings.Contains(text, "```json") {
		t.Errorf("mid issue: %d chars, json=%v", len(text), strings.Contains(text, "```json"))
	}
}

func TestSummaryAndKinds(t *testing.T) {
	if len(Kinds()) != 6 || len(Coverages()) != 4 {
		t.Error("lists")
	}
	r := &Report{ID: "x", Kind: KindStartup, Diagnosis: Diagnosis{Code: CodeOK}}
	if s := r.Summary(); s.ID != "x" || s.Code != CodeOK {
		t.Errorf("summary %+v", s)
	}
}

func TestCatalogOverride(t *testing.T) {
	c := Catalog{CodeInternal: {Responsibility: ResponsibilityBridge, Summary: "custom"}}.merged()
	if c[CodeInternal].Summary != "custom" || c[CodeInternal].Code != CodeInternal {
		t.Errorf("override: %+v", c[CodeInternal])
	}
	for code, e := range CommonCatalog() {
		if e.Summary == "" || e.Responsibility == "" || e.Code != code {
			t.Errorf("entry %s incomplete", code)
		}
		for _, g := range e.Steps {
			if g.ID == "" || g.Text == "" {
				t.Errorf("entry %s has an incomplete step", code)
			}
		}
	}
}

func TestRecordingsInStore(t *testing.T) {
	f := newFixture(t, Options{})
	var fed *Recorder
	var stopped atomic.Int32
	watch := func(_ context.Context, rec *Recorder) ([]Attr, time.Duration, func(), error) {
		fed = rec
		return []Attr{{Key: "Power", Value: "0"}}, 2 * time.Second, func() { stopped.Add(1) }, nil
	}
	id, err := f.store.StartRecording(context.Background(), Begin{Subject: "pump"}, 50*time.Millisecond, watch)
	if err != nil {
		t.Fatal(err)
	}
	fed.Change("Power", "0", "47")
	if err := f.store.MarkRecording(id, "  "+strings.Repeat("ä", MaxMarkChars+10), "note"); err != nil {
		t.Fatal(err)
	}
	if got := f.store.Recordings(); len(got) != 1 || got[0].Changes != 1 || got[0].Marks != 1 || got[0].LimitMS != 50 {
		t.Errorf("running: %+v", got)
	}
	// The limit ends it: the timer's goroutine keeps the report.
	deadline := time.Now().Add(5 * time.Second)
	for len(f.store.List(KindRecording)) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	r, err := f.store.Get(id)
	if err != nil || r.Recording.Stopped != "limit" || r.Recording.IntervalMS != 2000 || len(r.Recording.Baseline) != 1 || stopped.Load() != 1 {
		t.Fatalf("limited recording: %+v %v stopped=%d", r, err, stopped.Load())
	}
	if n := len([]rune(r.Recording.Marks[0].Text)); n != MaxMarkChars {
		t.Errorf("mark not clipped: %d", n)
	}
	if err := f.store.MarkRecording(id, "x", ""); !errors.Is(err, ErrNoRecording) {
		t.Errorf("mark after end: %v", err)
	}
	if _, err := f.store.StopRecording(id, "user"); !errors.Is(err, ErrNoRecording) {
		t.Errorf("stop after end: %v", err)
	}

	// A failing watch keeps a failed report and runs nothing.
	if _, err := f.store.StartRecording(context.Background(), Begin{Subject: "pump"}, 0, func(context.Context, *Recorder) ([]Attr, time.Duration, func(), error) {
		return nil, 0, nil, errors.New("offline")
	}); err == nil || len(f.store.Recordings()) != 0 {
		t.Errorf("failed watch: %v", err)
	}
	if got := f.store.List(KindRecording); len(got) != 2 || got[0].Outcome != OutcomeFailed {
		t.Errorf("failed recording not kept: %+v", got)
	}

	// The bound, and StopAll.
	for range MaxRecordings {
		if _, err := f.store.StartRecording(context.Background(), Begin{Subject: "pump"}, time.Hour, watch); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.store.StartRecording(context.Background(), Begin{Subject: "pump"}, 0, watch); !errors.Is(err, ErrTooManyRecordings) {
		t.Errorf("bound: %v", err)
	}
	f.store.StopAll("shutdown")
	if len(f.store.Recordings()) != 0 {
		t.Error("StopAll left recordings")
	}

	// Stopped while the watch starts: the feed is stopped once it exists.
	var startedID string
	slowStops := 0
	_, err = f.store.StartRecording(context.Background(), Begin{Subject: "pump"}, 0, func(_ context.Context, rec *Recorder) ([]Attr, time.Duration, func(), error) {
		startedID = rec.ID()
		if _, err := f.store.StopRecording(startedID, "user"); err != nil {
			t.Error(err)
		}
		return nil, 0, func() { slowStops++ }, nil
	})
	if err != nil || slowStops != 1 {
		t.Errorf("stop during watch: %v stops=%d", err, slowStops)
	}
}

// TestHeadsPublishesNewestAndRetries: a head overtaken before its publish is
// never published, a failed publish is retried, and Offer never blocks.
func TestHeadsPublishesNewestAndRetries(t *testing.T) {
	h := NewHeads()
	h.Retry = time.Millisecond
	h.Logger = slog.New(slog.DiscardHandler)
	h.Offer(Summary{ID: "a"})
	h.Offer(Summary{ID: "b"}) // replaces a: never blocks
	got := make(chan string, 4)
	fails := 1
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- h.Run(ctx, func(_ context.Context, body []byte) error {
			var s Summary
			if err := json.Unmarshal(body, &s); err != nil {
				t.Error(err)
			}
			if fails > 0 {
				fails--
				return errors.New("broker away")
			}
			got <- s.ID
			return nil
		})
	}()
	if id := <-got; id != "b" {
		t.Errorf("published %q, want b", id)
	}
	h.Offer(Summary{ID: "c"})
	if id := <-got; id != "c" {
		t.Errorf("published %q, want c", id)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("Run = %v", err)
	}
}

func TestIssueURLPrefill(t *testing.T) {
	f := newFixture(t, Options{})
	bug := f.store.Begin(KindStartup, Begin{Model: "KEBA P40"}).Finish(errors.New("config: MQTT_HOST missing"))
	bug.Bridge.Commit, bug.Bridge.Install = "abc1234", "binary"
	query := func(r *Report, to Bridge) url.Values {
		t.Helper()
		u, _ := r.IssueURL(to)
		p, err := url.Parse(u)
		if err != nil {
			t.Fatal(err)
		}
		return p.Query()
	}

	q := query(bug, Bridge{Repository: "SukramJ/go-testbridge"})
	if q.Get(IssueFieldVersion) != "1.2.3 (abc1234)" || q.Get(IssueFieldInstallation) != "Binary / systemd (install.sh)" || q.Has(IssueFieldModel) {
		t.Errorf("bug, default options: %v", q)
	}
	q = query(bug, Bridge{Repository: "SukramJ/go-testbridge", InstallOptions: map[string]string{"binary": "Binary (release archive)"}})
	if q.Get(IssueFieldInstallation) != "Binary (release archive)" {
		t.Errorf("bug, own options: %v", q)
	}
	bug.Bridge.Install = "nix"
	if q = query(bug, Bridge{Repository: "SukramJ/go-testbridge"}); q.Has(IssueFieldInstallation) {
		t.Errorf("unknown install preselects %q", q.Get(IssueFieldInstallation))
	}

	rec := f.store.Begin(KindDevice, Begin{Subject: "d", Model: "KEBA P40"})
	rec.SetDevice(DeviceProfile{Known: true})
	dev := rec.Finish(nil)
	dev.Bridge.Install = "addon"
	q = query(dev, Bridge{Repository: "SukramJ/go-testbridge"})
	if q.Get("template") != IssueFormDevice || q.Get(IssueFieldModel) != "KEBA P40" || q.Get(IssueFieldVersion) != "1.2.3" || q.Has(IssueFieldInstallation) {
		t.Errorf("device: %v", q)
	}

	// The fields stay in the URL when the text does not fit.
	caps := make([]Capability, 0, 3000)
	for i := range 3000 {
		caps = append(caps, Capability{Key: fmt.Sprintf("Feature.%04d.%s", i, strings.Repeat("y", 30)), Type: "int", Value: "1", Coverage: CoverageGeneric})
	}
	rec = f.store.Begin(KindDevice, Begin{Subject: "d", Model: "Big"})
	rec.SetDevice(DeviceProfile{Known: true, Capabilities: caps})
	big := rec.Finish(nil)
	u, inline := big.IssueURL(Bridge{Repository: "SukramJ/go-testbridge"})
	p, _ := url.Parse(u)
	if inline || p.Query().Get(IssueFieldModel) != "Big" || p.Query().Get(IssueFieldVersion) != "1.2.3" || p.Query().Has(IssueField) {
		t.Errorf("big: inline=%v %v", inline, p.Query())
	}
}
