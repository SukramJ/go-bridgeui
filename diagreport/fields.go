// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-bridgeui Authors.

package diagreport

// names replaces by s's result every text of r that names something rather
// than tells it: the model, the trigger, steps, checks, error classes and
// codes, attribute keys and a device's schema. With what [publicizer.texts]
// and the subject cover, and the fields whose text is the package's or the
// build's, these are all; TestEveryFieldIsRedacted holds the two to it.
func (r *Report) names(s func(string) string) {
	each := func(ps ...*string) {
		for _, p := range ps {
			*p = s(*p)
		}
	}
	keys := func(as []Attr) {
		for i := range as {
			each(&as[i].Key)
		}
	}
	each(&r.Model, &r.Trigger)
	keys(r.Environment)
	for i := range r.Steps {
		st := &r.Steps[i]
		each(&st.Name)
		keys(st.Attrs)
		if e := st.Error; e != nil {
			each(&e.Class, &e.Status, &e.Code)
		}
	}
	for i := range r.Messages {
		each(&r.Messages[i].Method, &r.Messages[i].Status)
	}
	for i := range r.Log {
		keys(r.Log[i].Attrs)
	}
	for i := range r.Findings {
		each(&r.Findings[i].Check)
		keys(r.Findings[i].Attrs)
	}
	for i := range r.Sections {
		each(&r.Sections[i].Source)
		keys(r.Sections[i].Attrs)
	}
	if d := r.Device; d != nil {
		keys(d.Identity)
		for i := range d.Capabilities {
			c := &d.Capabilities[i]
			each(&c.Key, &c.Name, &c.Type, &c.Access, &c.Unit, &c.Range)
			for j := range c.Values {
				each(&c.Values[j])
			}
			for j := range c.Entities {
				e := &c.Entities[j]
				each(&e.Platform, &e.Category, &e.DeviceClass)
			}
		}
	}
	if rc := r.Recording; rc != nil {
		each(&rc.Stopped)
		keys(rc.Baseline)
		for i := range rc.Changes {
			each(&rc.Changes[i].Key)
		}
		for i := range rc.Events {
			each(&rc.Events[i].Key)
		}
	}
}
