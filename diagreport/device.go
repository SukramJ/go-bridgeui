// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-bridgeui Authors.

package diagreport

import (
	"cmp"
	"slices"
	"time"
)

// DeviceProfile is the body of a [KindDevice] report: everything a device
// says it offers, its current values, and what the bridge makes of each —
// the work list for mapping a new or partly supported device.
type DeviceProfile struct {
	// Identity describes the device: brand, model, type, firmware,
	// profile version. Keys named [publicKeys] (model, brand, firmware,
	// …) stay in the public variant; serials and names are hashed.
	Identity []Attr `json:"identity,omitempty"`
	// Known reports that the bridge has curated support for the model.
	Known        bool         `json:"known"`
	Capabilities []Capability `json:"capabilities"`
	// Coverage counts the capabilities per [Coverage]; [Recorder.Finish]
	// fills it.
	Coverage map[Coverage]int `json:"coverage,omitempty"`
}

// Coverage is what the bridge makes of one capability.
type Coverage string

// The coverages.
const (
	// CoverageCurated: a catalog or mapping entry of the bridge covers
	// it ([Capability.Mapping] names it).
	CoverageCurated Coverage = "curated"
	// CoverageGeneric: the bridge's fallback maps it, without curation.
	CoverageGeneric Coverage = "generic"
	// CoverageSkipped: the bridge leaves it out on purpose
	// ([Capability.Reason] says why).
	CoverageSkipped Coverage = "skipped"
	// CoverageUnknown: the device reports it and the bridge has no idea
	// of it — a value code without a catalog entry, an unknown type.
	CoverageUnknown Coverage = "unknown"
)

// Coverages lists the coverages in display order.
func Coverages() []Coverage {
	return []Coverage{CoverageCurated, CoverageGeneric, CoverageSkipped, CoverageUnknown}
}

// Capability is one thing a device offers: a feature, a data point, a
// register, a property. Key, Name, Type, Access, Unit, Range and Values
// describe the product type's schema and stay in the public variant. The
// current Value stays there too, unless Key names an identifier (a name, a
// serial, a network, a place) and the value is neither a boolean, a short
// number nor one of Values.
type Capability struct {
	// Key is the device's own name or address for it
	// ("Cooking.Common.Option.Hood.VentingLevel", "0x1000").
	Key  string `json:"key"`
	Name string `json:"name,omitempty"`
	// Type is the value type as the device states it ("enum", "int",
	// "bool", "uint16").
	Type string `json:"type,omitempty"`
	// Access is "read", "write", "readwrite", "none", …
	Access string `json:"access,omitempty"`
	Unit   string `json:"unit,omitempty"`
	// Range is the stated range or step ("0..100/5").
	Range string `json:"range,omitempty"`
	// Values are the allowed values of an enumeration.
	Values []string `json:"values,omitempty"`
	// Value is the current value, empty when not read.
	Value    string   `json:"value,omitempty"`
	Coverage Coverage `json:"coverage"`
	// Mapping names the bridge's catalog entry for a curated capability,
	// or the fallback for a generic one.
	Mapping string `json:"mapping,omitempty"`
	// Reason says why a skipped capability is left out.
	Reason string `json:"reason,omitempty"`
	// Entities are what Home Assistant gets from it.
	Entities []Entity `json:"entities,omitempty"`
}

// Entity is one Home Assistant entity a capability becomes.
type Entity struct {
	// Platform is the HA platform ("sensor", "select").
	Platform string `json:"platform"`
	// ObjectID is the entity's object id; the public variant scrubs it of
	// identifiers.
	ObjectID string `json:"object_id,omitempty"`
	// Category is "", "config" or "diagnostic".
	Category string `json:"category,omitempty"`
	// DeviceClass is the HA device class, if any.
	DeviceClass string `json:"device_class,omitempty"`
}

// countCoverage fills p.Coverage and sorts the capabilities by coverage,
// then key, so the work list (unknown, skipped, generic) reads in order.
func (p *DeviceProfile) countCoverage() {
	p.Coverage = map[Coverage]int{}
	for i := range p.Capabilities {
		p.Coverage[p.Capabilities[i].Coverage]++
	}
	rank := map[Coverage]int{}
	for i, c := range Coverages() {
		rank[c] = i
	}
	slices.SortStableFunc(p.Capabilities, func(a, b Capability) int {
		return cmp.Or(cmp.Compare(rank[b.Coverage], rank[a.Coverage]), cmp.Compare(a.Key, b.Key))
	})
}

// Recording is the body of a [KindRecording] report: a learn recording.
// The bridge only reads while it runs: it writes nothing and probes
// nothing it does not already poll.
type Recording struct {
	// Baseline is every value when the recording started.
	Baseline []Attr `json:"baseline,omitempty"`
	// Changes are the values the device reported different from the one
	// before, in order.
	Changes []Change `json:"changes"`
	// Events are what the device reported that is no value: an event, a
	// program start, a notification.
	Events []Event `json:"events,omitempty"`
	// Marks are what the user noted while operating the device.
	Marks []Mark `json:"marks"`
	// IntervalMS is the bridge's read interval during the recording, zero
	// when the device pushes every change.
	IntervalMS int64 `json:"interval_ms,omitempty"`
	// LimitMS is the recording's time limit.
	LimitMS int64 `json:"limit_ms"`
	// Stopped is why the recording ended: "user", "limit", "offline",
	// "shutdown".
	Stopped string `json:"stopped,omitempty"`
}

// Change is one value change a device reported.
type Change struct {
	At   time.Time `json:"at"`
	Key  string    `json:"key"`
	From string    `json:"from"`
	To   string    `json:"to"`
}

// Event is one non-value report of a device.
type Event struct {
	At     time.Time `json:"at"`
	Key    string    `json:"key"`
	Detail string    `json:"detail,omitempty"`
}

// Mark is what the user noted at a point of a recording: what they did
// ("chose stage 3 on the hood") and what they observed that the bridge
// cannot see ("motor faster, 47 W").
type Mark struct {
	At   time.Time `json:"at"`
	Text string    `json:"text"`
	Note string    `json:"note,omitempty"`
}
