// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-bridgeui Authors.

package diagreport

import (
	"context"
	"errors"
	"strconv"
)

// Code is a stable diagnosis code. A code once published keeps its
// meaning; a user interface translates it.
type Code string

// The codes every bridge shares ([CommonCatalog]).
const (
	// CodeOK: the operation succeeded.
	CodeOK Code = "ok"
	// CodeCancelled: the operation was cancelled (shutdown, the user).
	CodeCancelled Code = "cancelled"
	// CodeInternal: nothing classified the failure; it belongs in an
	// issue.
	CodeInternal Code = "internal"
	// CodeConfigInvalid: the configuration does not validate.
	CodeConfigInvalid Code = "config-invalid"
	// CodeMQTTAuthRefused: the broker refused the credentials.
	CodeMQTTAuthRefused Code = "mqtt-auth-refused"
	// CodeMQTTUnreachable: the broker could not be reached.
	CodeMQTTUnreachable Code = "mqtt-unreachable"
	// CodeMQTTTLS: the TLS setup to the broker failed (CA file,
	// handshake).
	CodeMQTTTLS Code = "mqtt-tls"
	// CodeDiscoveryContained: discovery withheld part of a device as
	// unpublishable.
	CodeDiscoveryContained Code = "discovery-contained"
	// CodeDiscoveryInvalid: a discovery bundle failed validation or was
	// too large.
	CodeDiscoveryInvalid Code = "discovery-invalid"
	// CodeCommandUnroutable: a set arrived on a topic or with a payload
	// the bridge cannot route.
	CodeCommandUnroutable Code = "command-unroutable"
	// CodeDeviceUnsupported: the device's model has no curated support;
	// its profile is what mapping it needs.
	CodeDeviceUnsupported Code = "device-unsupported"
	// CodeDevicePartial: the model is supported, and the device offers
	// capabilities the bridge does not curate.
	CodeDevicePartial Code = "device-partial"
	// CodeRecorded: a learn recording ended; it is data for an issue,
	// not a failure.
	CodeRecorded Code = "recorded"
)

// The guided step ids the common catalog uses.
const (
	GuideReportIssue      = "report-issue"
	GuideSendDeviceReport = "send-device-report"
	GuideCheckConfig      = "check-config"
	GuideCheckMQTTLogin   = "check-mqtt-credentials"
	GuideCheckBroker      = "check-broker-reachable"
	GuideCheckBrokerTLS   = "check-broker-tls"
	GuideRestartBridge    = "restart-bridge"
	GuideRecordDevice     = "record-device"
)

// Entry is one code of a catalog with its English default texts.
type Entry struct {
	Code           Code
	Responsibility Responsibility
	Summary        string
	Steps          []Guide
}

// Catalog maps codes to their entries. A bridge's catalog extends
// [CommonCatalog] and may override an entry of it.
type Catalog map[Code]Entry

// CommonCatalog returns the codes every bridge shares.
func CommonCatalog() Catalog {
	issue := Guide{ID: GuideReportIssue, Text: "Open an issue and include this report."}
	c := Catalog{}
	for _, e := range []Entry{
		{Code: CodeOK, Responsibility: ResponsibilityNone, Summary: "The operation succeeded."},
		{Code: CodeCancelled, Responsibility: ResponsibilityNone, Summary: "The operation was cancelled."},
		{Code: CodeInternal, Responsibility: ResponsibilityBridge, Summary: "The bridge failed in a way it does not recognise.", Steps: []Guide{
			{ID: GuideRestartBridge, Text: "Restart the bridge and try again."},
			issue,
		}},
		{Code: CodeConfigInvalid, Responsibility: ResponsibilityUser, Summary: "The configuration is not valid.", Steps: []Guide{
			{ID: GuideCheckConfig, Text: "Correct the options the report names and restart the bridge."},
		}},
		{Code: CodeMQTTAuthRefused, Responsibility: ResponsibilityUser, Summary: "The MQTT broker refused the user name or password.", Steps: []Guide{
			{ID: GuideCheckMQTTLogin, Text: "Check the MQTT user and password, and that the user may publish and subscribe on the bridge's topics."},
		}},
		{Code: CodeMQTTUnreachable, Responsibility: ResponsibilityEnvironment, Summary: "The MQTT broker could not be reached.", Steps: []Guide{
			{ID: GuideCheckBroker, Text: "Check the broker's address and port, that it runs, and that no firewall blocks the bridge."},
		}},
		{Code: CodeMQTTTLS, Responsibility: ResponsibilityUser, Summary: "The TLS connection to the MQTT broker failed.", Steps: []Guide{
			{ID: GuideCheckBrokerTLS, Text: "Check the CA file and that the broker's certificate matches its host name."},
		}},
		{Code: CodeDiscoveryContained, Responsibility: ResponsibilityBridge, Summary: "Home Assistant discovery withheld part of a device.", Steps: []Guide{issue}},
		{Code: CodeDiscoveryInvalid, Responsibility: ResponsibilityBridge, Summary: "A Home Assistant discovery message was not valid.", Steps: []Guide{issue}},
		{Code: CodeCommandUnroutable, Responsibility: ResponsibilityUser, Summary: "A command arrived that the bridge cannot route.", Steps: []Guide{
			{ID: GuideCheckConfig, Text: "Check the topic and payload of the automation or script that sent it."},
		}},
		{Code: CodeDeviceUnsupported, Responsibility: ResponsibilityBridge, Summary: "This device model is not supported yet.", Steps: []Guide{
			{ID: GuideSendDeviceReport, Text: "Open a device support request with this report."},
			{ID: GuideRecordDevice, Text: "Optionally record the device while you operate it, and add the recording."},
		}},
		{Code: CodeDevicePartial, Responsibility: ResponsibilityBridge, Summary: "The device offers features the bridge does not map yet.", Steps: []Guide{
			{ID: GuideSendDeviceReport, Text: "Open a device support request with this report."},
			{ID: GuideRecordDevice, Text: "Optionally record the device while you operate it, and add the recording."},
		}},
		{Code: CodeRecorded, Responsibility: ResponsibilityNone, Summary: "The recording is complete.", Steps: []Guide{
			{ID: GuideSendDeviceReport, Text: "Add it to a device support request."},
		}},
	} {
		c[e.Code] = e
	}
	return c
}

// merged is c over [CommonCatalog].
func (c Catalog) merged() Catalog {
	m := CommonCatalog()
	for k, e := range c {
		e.Code = k
		m[k] = e
	}
	return m
}

// Classifier reads a finished report and the operation's error, nil on
// success, into a code and the evidence for it. It returns false when it
// does not recognise the case, and the next classifier is asked.
type Classifier func(r *Report, err error) (code Code, evidence []string, ok bool)

// classify runs the classifiers, then the built-in rules, and fills
// r.Diagnosis from the catalog.
func (s *Store) classify(r *Report, err error) {
	code, evidence, catalog := Code(""), []string(nil), s.catalog
	for _, c := range s.opts.Classifiers {
		var k Code
		var ev []string
		var ok bool
		s.guarded("Classifiers", func() { k, ev, ok = c(r, err) })
		if ok {
			code, evidence = k, ev
			break
		}
	}
	if code == "" {
		code, evidence = builtIn(r, err)
	}
	e, ok := catalog[code]
	if !ok {
		evidence = append(evidence, "code "+string(code)+" is not in the catalog")
		e = catalog[CodeInternal]
		code = CodeInternal
	}
	r.Diagnosis = Diagnosis{
		Code: code, Responsibility: e.Responsibility, Summary: e.Summary,
		Steps: append([]Guide(nil), e.Steps...), Evidence: evidence,
	}
}

// builtIn is the fallback classification: cancellation, the onboarding
// kinds, success, else internal.
func builtIn(r *Report, err error) (code Code, evidence []string) {
	switch {
	case err != nil && (errors.Is(err, context.Canceled) || r.Outcome == OutcomeCancelled):
		return CodeCancelled, nil
	case r.Kind == KindRecording && r.Recording != nil:
		return CodeRecorded, nil
	case r.Kind == KindDevice && r.Device != nil && err == nil:
		if !r.Device.Known {
			return CodeDeviceUnsupported, []string{"model has no curated support"}
		}
		if n := r.Device.Coverage[CoverageGeneric] + r.Device.Coverage[CoverageUnknown]; n > 0 {
			return CodeDevicePartial, []string{"capabilities not curated: " + strconv.Itoa(n)}
		}
		return CodeOK, nil
	case err == nil:
		return CodeOK, nil
	}
	return CodeInternal, []string{err.Error()}
}
