// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-bridgeui Authors.

package diagreport

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"net"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// fixedFields are the fields of a report whose text is one of the package's
// or of the bridge's build, never a device's: no redaction visits them.
var fixedFields = map[string]bool{
	"Schema": true, "Kind": true, "Variant": true, "ID": true, "Bridge": true, "Outcome": true, "Salt": true,
	"Steps.Result": true, "Messages.Direction": true, "Messages.Channel": true, "Log.Level": true, "Findings.Result": true,
	"Device.Coverage": true, "Device.Capabilities.Coverage": true,
	"Diagnosis.Code": true, "Diagnosis.Responsibility": true, "Diagnosis.Summary": true, "Diagnosis.Steps": true,
	"Truncated.Part": true, "Identifiers.Class": true,
}

// fillStrings gives every slice below v one element and every string that is
// not one of fixedFields the text of its path and value.
func fillStrings(v reflect.Value, path, value string) {
	if fixedFields[path] {
		return
	}
	switch v.Kind() {
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		fillStrings(v.Elem(), path, value)
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		fillStrings(v.Index(0), path, value)
	case reflect.Struct:
		if v.Type() == reflect.TypeFor[time.Time]() {
			return
		}
		for i := range v.NumField() {
			fillStrings(v.Field(i), strings.TrimPrefix(path+"."+v.Type().Field(i).Name, "."), value)
		}
	case reflect.String:
		v.SetString(path + " " + value)
	default:
	}
}

// stringPaths returns the paths of the strings below v that contain value.
func stringPaths(v reflect.Value, path, value string) []string {
	var out []string
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			out = stringPaths(v.Elem(), path, value)
		}
	case reflect.Slice:
		for i := range v.Len() {
			out = append(out, stringPaths(v.Index(i), path, value)...)
		}
	case reflect.Struct:
		for i := range v.NumField() {
			if f := v.Type().Field(i); f.IsExported() {
				out = append(out, stringPaths(v.Field(i), strings.TrimPrefix(path+"."+f.Name, "."), value)...)
			}
		}
	case reflect.String:
		if strings.Contains(v.String(), value) {
			out = append(out, path)
		}
	default:
	}
	return out
}

func filledReport(value string) *Report {
	r := &Report{}
	fillStrings(reflect.ValueOf(r).Elem(), "", value)
	r.Schema, r.Kind, r.ID, r.Variant, r.Salt = SchemaID, KindDevice, "device-0123456789abcdef", Full, []byte("salt")
	return r
}

// Every text of a report is redacted, whichever field a bridge or a device
// put it into; a new field is either visited or named in fixedFields.
func TestEveryFieldIsRedacted(t *testing.T) {
	const secret = "Zq7-Wx9-Kj4"
	f := newFixture(t, Options{})
	f.capture.Redactor().AddSecret(secret)
	rec := f.store.Begin(KindDevice, Begin{KeepLog: true})
	filled := filledReport(secret)
	filled.Start, filled.ID = rec.r.Start, rec.r.ID
	rec.r = filled
	r := rec.Finish(errors.New("refused " + secret))
	if got := stringPaths(reflect.ValueOf(r).Elem(), "", secret); len(got) != 0 {
		t.Errorf("fields that keep a registered value: %v", got)
	}
	for name, text := range renderings(t, r) {
		if strings.Contains(text, secret) {
			t.Errorf("%s keeps a registered value", name)
		}
	}
}

// The public variant hashes a serial and an address in every field, the names
// of the schema included.
func TestPublicVisitsEveryField(t *testing.T) {
	for _, id := range []string{"SN-4711-0815-42", "02:00:5e:10:00:ab"} {
		r := filledReport(id)
		r.Identifiers = []Identifier{{Class: "serial", Value: "SN-4711-0815-42"}}
		if got := stringPaths(reflect.ValueOf(r.Public()).Elem(), "", id); len(got) != 0 {
			t.Errorf("fields that keep %s: %v", id, got)
		}
	}
}

// A device's name that is also a word of the schema, or the model, leaves both
// readable.
func TestPublicKeepsTheSchemaReadable(t *testing.T) {
	r := &Report{
		Schema: SchemaID, Kind: KindDevice, Variant: Full, ID: "device-0123456789abcdef", Salt: []byte("salt"), Model: "KEBA P40 98.123.456",
		Identifiers: []Identifier{{Class: "device", Value: "Hood"}, {Class: "device", Value: "KEBA P40"}},
		Steps:       []Step{{Name: "read_hood", Attrs: []Attr{{Key: "product", Value: "KEBA P40 98.123.456"}}}},
		Device: &DeviceProfile{Capabilities: []Capability{
			{Key: "Cooking.Common.Option.Hood.VentingLevel", Name: "hood level", Range: "0..5/1", Values: []string{"FanOff", "HoodOn"}, Value: "HoodOn"},
		}},
	}
	p := r.Public()
	if p.Model != r.Model || p.Steps[0].Name != r.Steps[0].Name || !reflect.DeepEqual(p.Device.Capabilities[0].Values, r.Device.Capabilities[0].Values) ||
		p.Device.Capabilities[0].Key != r.Device.Capabilities[0].Key || p.Device.Capabilities[0].Name != "hood level" {
		t.Errorf("schema changed: %s %+v %+v", p.Model, p.Steps[0], p.Device.Capabilities[0])
	}
}

// A registered secret is found in the forms the encodings of a log give it.
func TestEncodedSecretsAreRedacted(t *testing.T) {
	const secret = `p"w<&%/ ü\+x`
	c := NewCapture(slog.DiscardHandler, CaptureOptions{Redactor: NewRedactor(secret)})
	log := slog.New(c)
	js, _ := json.Marshal(map[string]string{"v": secret})
	for name, v := range map[string]any{
		"raw": secret, "json": string(js), "quoted": fmt.Sprintf("%q", secret), "quoted json": fmt.Sprintf("%q", js),
		"query": url.QueryEscape(secret), "path": url.PathEscape(secret), "html": html.EscapeString(secret),
		"base64": "v=" + base64.StdEncoding.EncodeToString([]byte(secret)), "bytes": []byte("v=" + secret), "raw message": json.RawMessage(js),
		"binary": append([]byte{0xff, 0}, secret...),
	} {
		log.Info(name, "v", v)
	}
	for _, r := range c.Records(0) {
		if v := r.Attrs[0].Value; !strings.Contains(v, Redacted) {
			t.Errorf("%s: %q", r.Message, v)
		}
	}
	log.Info("ip", "v", net.IPv4(192, 0, 2, 1))
	if v := c.Records(1)[0].Attrs[0].Value; v != "192.0.2.1" {
		t.Errorf("a type with its own text: %q", v)
	}
}

// A quoted password is found under a prefixed or a camel-case name as well.
func TestPrefixedSecretNamesInText(t *testing.T) {
	var red *Redactor
	for _, s := range []string{"mqtt_password=hunter2x", `{"accessToken":"hunter2x"}`, "clientSecret: hunter2x"} {
		if got := red.Text(s); strings.Contains(got, "hunter2x") {
			t.Errorf("Text(%q) = %q", s, got)
		}
	}
	for _, s := range []string{"tokens: 5 left", "password rejected"} {
		if got := red.Text(s); got != s {
			t.Errorf("Text(%q) = %q", s, got)
		}
	}
}

// A secret registered after a report was kept is not in what the store and
// the capture hand out from then on.
func TestLateSecretIsRedactedOnReading(t *testing.T) {
	const late = "late-S3cret"
	for _, dir := range []string{"", t.TempDir()} {
		f := newFixture(t, Options{Dir: dir})
		f.log.Info("got "+late, "v", late)
		rec := f.store.Begin(KindConnection, Begin{Subject: "d", Model: "M " + late, History: time.Hour, Global: true})
		id := rec.Finish(errors.New("refused " + late)).ID
		f.capture.Redactor().AddSecret(late)
		r, err := f.store.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal([]any{r, f.capture.Records(0), f.store.List("")})
		if strings.Contains(string(b), late) || len(r.Log) != 1 {
			t.Errorf("dir %q: %s", dir, b)
		}
	}
}

// Numbers that identify are hashed in the public variant, others stay.
func TestPublicHashesIdentifyingNumbers(t *testing.T) {
	r := &Report{
		Schema: SchemaID, Kind: KindDevice, Variant: Full, ID: "device-0123456789abcdef", Salt: []byte("salt"),
		Environment: []Attr{{Key: "latitude", Value: "48.1"}, {Key: "plant_id", Value: "7654321"}, {Key: "interval", Value: "7654"}},
		Device: &DeviceProfile{Capabilities: []Capability{
			{Key: "gateway.serialNumber", Value: "1234567"},
			{Key: "site.longitude", Value: "11.5"},
			{Key: "Setting.Name", Value: "3"},
			{Key: "Network", Value: "true"},
			{Key: "Temperature", Value: "48.1"},
			{Key: "Energy", Value: "9876543"},
		}},
		Recording: &Recording{Baseline: []Attr{{Key: "serial_number", Value: "1234567"}}, Changes: []Change{{Key: "lat", From: "48.1", To: "48.2"}}},
	}
	p := r.Public()
	caps := p.Device.Capabilities
	for name, tc := range map[string]struct {
		got, was string
		stays    bool
	}{
		"latitude":        {p.Environment[0].Value, "48.1", false},
		"plant":           {p.Environment[1].Value, "7654321", false},
		"interval":        {p.Environment[2].Value, "7654", true},
		"serial":          {caps[0].Value, "1234567", false},
		"longitude":       {caps[1].Value, "11.5", false},
		"small number":    {caps[2].Value, "3", true},
		"boolean":         {caps[3].Value, "true", true},
		"temperature":     {caps[4].Value, "48.1", true},
		"energy":          {caps[5].Value, "9876543", true},
		"baseline serial": {p.Recording.Baseline[0].Value, "1234567", false},
		"changed place":   {p.Recording.Changes[0].To, "48.2", false},
	} {
		if (tc.got == tc.was) != tc.stays {
			t.Errorf("%s: %q became %q", name, tc.was, tc.got)
		}
	}
}

// The subject and what is identified count towards the bound of a report.
func TestLongSubjectIsCut(t *testing.T) {
	f := newFixture(t, Options{})
	long := strings.Repeat("s", 5<<20)
	rec := f.store.Begin(KindDevice, Begin{Subject: long, Model: long})
	rec.Identify("device", long)
	r := rec.Finish(errors.New("unknown device: " + long))
	if b, _ := json.Marshal(r); len(b) > 64<<10 {
		t.Errorf("report of %d bytes", len(b))
	}
	if p := r.Public(); strings.Contains(p.Subject, "sss") {
		t.Errorf("subject %.80q", p.Subject)
	}
}

// Reports that share log records, and a profile the bridge keeps, finish side
// by side; the race detector watches.
func TestFinishSharesNothing(t *testing.T) {
	f := newFixture(t, Options{})
	red := f.capture.Redactor()
	profile := DeviceProfile{Identity: []Attr{{Key: "v", Value: "late-S3cret"}}, Capabilities: []Capability{{Key: "b"}, {Key: "a", Value: "late-S3cret"}}}
	recs := make([]*Recorder, 4)
	for i := range recs {
		recs[i] = f.store.Begin(KindDevice, Begin{Global: true, KeepLog: true})
		recs[i].SetDevice(profile)
	}
	f.log.Info("m", "v", "late-S3cret")
	red.AddSecret("late-S3cret")
	var wg sync.WaitGroup
	for _, rec := range recs {
		wg.Go(func() { rec.Finish(nil) })
		wg.Go(func() { _, _ = json.Marshal(f.capture.Records(0)) })
	}
	wg.Wait()
	if profile.Capabilities[0].Key != "b" || profile.Identity[0].Value != "late-S3cret" {
		t.Errorf("the bridge's profile changed: %+v", profile)
	}
}

// Values that extend each other, a thousand of them, neither stop the public
// variant nor the redactor, and the longest one is what is replaced.
func TestManyNestedValues(t *testing.T) {
	r := &Report{Schema: SchemaID, Kind: KindStartup, Variant: Full, ID: "startup-0123456789abcdef", Salt: []byte("salt")}
	secrets := make([]string, 0, 1200)
	for i := range 1200 {
		v := strings.Repeat("a", i+3)
		secrets = append(secrets, v)
		r.Log = append(r.Log, LogRecord{Message: "got " + strings.ToUpper(v), Attrs: []Attr{{Key: "payload", Value: v}}})
	}
	p := r.Public()
	for i := range p.Log {
		if want := "got " + p.Log[i].Attrs[0].Value; p.Log[i].Message != want || strings.Contains(want, "aaa") {
			t.Fatalf("record %d: %q, want %q", i, p.Log[i].Message, want)
		}
	}
	if got := NewRedactor(secrets...).Text("x " + secrets[1199] + " y"); got != "x "+Redacted+" y" {
		t.Errorf("Text = %q", got)
	}
}
