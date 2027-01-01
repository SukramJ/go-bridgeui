// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-bridgeui Authors.

package diagreport

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// maxLogRecords bounds one recorder's log capture before the size cap, as
// does that cap in bytes ([Options.MaxBytes], at least twice
// [DefaultMaxBytes]); the oldest records beyond either go first.
const maxLogRecords = 20000

// Begin parameterises [Store.Begin].
type Begin struct {
	// Subject is the device or upstream the operation is about; log
	// records naming it reach the report.
	Subject string
	// Model is the subject's product type; it stays in the public
	// variant.
	Model string
	// Trigger is why the report is cut ("start", "offline", "request").
	Trigger string
	// Global makes every log record reach the report, whatever its
	// subject: for the start, which is about the whole bridge.
	Global bool
	// History starts the log capture this long before now, from the
	// capture's rings: the subject's, or the bridge-wide one for a global
	// or subject-less operation.
	History time.Duration
	// KeepLog keeps the log and messages of a successful operation: for
	// a report cut on request, whose point is its data.
	KeepLog bool
	// Environment are further key/value pairs of the surroundings, after
	// [Options.Environment]'s.
	Environment []Attr
}

// Recorder records one operation. Its methods are safe for concurrent
// use; after [Recorder.Finish] they do nothing.
type Recorder struct {
	s       *Store
	subject string
	global  bool
	keepLog bool

	mu      sync.Mutex
	r       *Report
	done    bool
	final   *Report
	ready   chan struct{} // closed once final is set
	dropped int
	log     logBuffer // r.Log and its size
	logMax  int       // the bound of log in bytes
}

// Begin starts recording an operation of kind.
func (s *Store) Begin(kind Kind, b Begin) *Recorder {
	now := s.now()
	salt := make([]byte, 16)
	_, _ = rand.Read(salt)
	r := &Report{
		Schema: SchemaID, Kind: kind, Variant: Full, ID: newID(kind), Bridge: s.bridge,
		Subject: b.Subject, Model: b.Model, Trigger: b.Trigger, Start: now, Steps: []Step{}, Salt: salt,
	}
	r.Environment = append(r.Environment, s.environment()...)
	r.Environment = append(r.Environment, b.Environment...)
	rec := &Recorder{s: s, subject: b.Subject, global: b.Global, keepLog: b.KeepLog, r: r, ready: make(chan struct{}), logMax: max(s.maxBytes, 2*DefaultMaxBytes)}
	if c := s.capture(); c != nil {
		if b.History > 0 {
			subject := b.Subject
			if b.Global {
				subject = ""
			}
			r.Log = c.c.history(subject, now.Add(-b.History))
			rec.log.recs = r.Log
			for _, l := range r.Log {
				rec.log.bytes += recordBytes(l)
			}
		}
		c.c.register(rec)
	}
	return rec
}

// newID is a fresh report id: the kind, a hyphen and 16 hex digits.
func newID(kind Kind) string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return string(kind) + "-" + hex.EncodeToString(b)
}

type recorderKey struct{}

// Context returns ctx carrying the recorder: a log record emitted with it
// (slog's *Context functions) reaches this report whatever its subject.
func (r *Recorder) Context(ctx context.Context) context.Context {
	return context.WithValue(ctx, recorderKey{}, r)
}

// FromContext returns the recorder ctx carries, nil when none: a deeper
// layer adds its steps and messages without being handed the recorder.
func FromContext(ctx context.Context) *Recorder {
	r, _ := ctx.Value(recorderKey{}).(*Recorder)
	return r
}

// ID is the report's id.
func (r *Recorder) ID() string {
	if r == nil {
		return ""
	}
	return r.r.ID
}

// edit runs fn on the report under the lock, unless finished. A nil
// recorder does nothing, so optional recording needs no checks.
func (r *Recorder) edit(fn func(*Report)) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.done {
		fn(r.r)
	}
}

// Identify names values that identify a home or a person (a haId, a
// serial, a host), with the class their public hash is prefixed with.
// The public variant hashes them wherever they appear, in free text too.
//
// A bridge names every name it knows of its home, in every report: the
// broker's host, the logins, the devices' names, serials, hosts and networks
// (SSID), and its own paths outside a container. A pattern finds only what
// has the form of an identifier ([Report.Public]); an SSID or a user name has
// none. Leave out a name every installation may have ("mqtt"): hashing it
// makes the log unreadable.
func (r *Recorder) Identify(class string, values ...string) {
	r.edit(func(rep *Report) {
		for _, v := range values {
			if v != "" {
				rep.Identifiers = append(rep.Identifiers, Identifier{Class: class, Value: v})
			}
		}
	})
}

// Env adds a key/value pair to the environment.
func (r *Recorder) Env(key, value string) {
	r.edit(func(rep *Report) { rep.Environment = append(rep.Environment, Attr{Key: key, Value: value}) })
}

// SetModel sets the subject's model once it is known.
func (r *Recorder) SetModel(model string) {
	r.edit(func(rep *Report) { rep.Model = model })
}

// Message adds an exchange at header level. A zero At is now.
func (r *Recorder) Message(m Message) {
	if m.At.IsZero() {
		m.At = time.Now()
	}
	r.edit(func(rep *Report) { rep.Messages = addBounded(rep, "messages", rep.Messages, m) })
}

// Finding adds a probe result.
func (r *Recorder) Finding(f Finding) {
	r.edit(func(rep *Report) { rep.Findings = append(rep.Findings, f) })
}

// Section adds a part in the bridge's own terms.
func (r *Recorder) Section(s Section) {
	r.edit(func(rep *Report) { rep.Sections = append(rep.Sections, s) })
}

// SetDevice sets the body of a [KindDevice] report.
func (r *Recorder) SetDevice(p DeviceProfile) {
	r.edit(func(rep *Report) { rep.Device = &p })
}

// StartRecording sets up the body of a [KindRecording] report with its
// baseline, its time limit and the read interval (zero when the device
// pushes every change).
func (r *Recorder) StartRecording(baseline []Attr, limit, interval time.Duration) {
	r.edit(func(rep *Report) {
		rep.Recording = &Recording{
			Baseline: baseline, Changes: []Change{}, Marks: []Mark{},
			LimitMS: limit.Milliseconds(), IntervalMS: interval.Milliseconds(),
		}
	})
}

// Change adds a value change to the recording; an unchanged value is
// ignored.
func (r *Recorder) Change(key, from, to string) {
	if from == to {
		return
	}
	at := time.Now()
	r.edit(func(rep *Report) {
		if rep.Recording != nil {
			rep.Recording.Changes = addBounded(rep, "recording.changes", rep.Recording.Changes, Change{At: at, Key: key, From: from, To: to})
		}
	})
}

// Event adds a non-value report of the device to the recording.
func (r *Recorder) Event(key, detail string) {
	at := time.Now()
	r.edit(func(rep *Report) {
		if rep.Recording != nil {
			rep.Recording.Events = addBounded(rep, "recording.events", rep.Recording.Events, Event{At: at, Key: key, Detail: detail})
		}
	})
}

// Mark adds the user's note to the recording.
func (r *Recorder) Mark(text, note string) {
	at := time.Now()
	r.edit(func(rep *Report) {
		if rep.Recording != nil {
			rep.Recording.Marks = append(rep.Recording.Marks, Mark{At: at, Text: text, Note: note})
		}
	})
}

// StopRecording notes why the recording ended ("user", "limit",
// "offline").
func (r *Recorder) StopRecording(reason string) {
	r.edit(func(rep *Report) {
		if rep.Recording != nil {
			rep.Recording.Stopped = reason
		}
	})
}

// addLog appends a captured record, dropping the oldest beyond the bound.
func (r *Recorder) addLog(rec LogRecord) {
	r.edit(func(rep *Report) {
		r.dropped += r.log.add(rec, maxLogRecords, r.logMax)
		rep.Log = r.log.recs
	})
}

// StepRecorder is one step of a recording operation.
type StepRecorder struct {
	r *Recorder
	i int
}

// Step starts a step.
func (r *Recorder) Step(name string, attrs ...Attr) *StepRecorder {
	st := &StepRecorder{r: r, i: -1}
	now := time.Now()
	r.edit(func(rep *Report) {
		rep.Steps = append(rep.Steps, Step{Name: name, Start: now, Result: StepRunning, Attrs: attrs})
		st.i = len(rep.Steps) - 1
	})
	return st
}

func (st *StepRecorder) edit(fn func(*Step)) {
	if st == nil || st.r == nil {
		return
	}
	st.r.edit(func(rep *Report) {
		if st.i >= 0 && st.i < len(rep.Steps) {
			fn(&rep.Steps[st.i])
		}
	})
}

// Attr adds a key/value pair to the step's data.
func (st *StepRecorder) Attr(key, value string) {
	st.edit(func(s *Step) { s.Attrs = append(s.Attrs, Attr{Key: key, Value: value}) })
}

// End ends the step: succeeded when err is nil, failed with err's data
// otherwise ([Options.Describe] adds a bridge's typed fields).
func (st *StepRecorder) End(err error) {
	if st == nil || st.r == nil {
		return
	}
	var se *StepError
	if err != nil {
		se = st.r.s.describe(err)
	}
	st.edit(func(s *Step) {
		s.DurationMS = time.Since(s.Start).Milliseconds()
		if se == nil {
			s.Result = StepSucceeded
			return
		}
		s.Result, s.Error = StepFailed, se
	})
}

// Fail ends the step as failed with explicit error data.
func (st *StepRecorder) Fail(e StepError) {
	st.edit(func(s *Step) {
		s.DurationMS = time.Since(s.Start).Milliseconds()
		s.Result, s.Error = StepFailed, &e
	})
}

// Skip ends the step as skipped, with why.
func (st *StepRecorder) Skip(reason string) {
	st.edit(func(s *Step) {
		s.Result = StepSkipped
		if reason != "" {
			s.Attrs = append(s.Attrs, Attr{Key: "reason", Value: reason})
		}
	})
}

// Finish ends the operation with err (nil on success), classifies it,
// redacts it, caps it, keeps it in the store and returns a copy of the
// kept report. The error and what the steps quote are cut as log texts are
// ([Capture]). A second call returns the same report again; a nil
// recorder returns nil.
func (r *Recorder) Finish(err error) *Report {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	if r.done {
		r.mu.Unlock()
		<-r.ready
		return r.final.clone()
	}
	r.done = true
	rep := r.r
	dropped := r.dropped
	r.mu.Unlock()
	if c := r.s.capture(); c != nil {
		c.c.unregister(r)
	}

	rep.End = r.s.now()
	rep.steadyTimes()
	switch {
	case err == nil:
		rep.Outcome = OutcomeSucceeded
	case errors.Is(err, context.Canceled):
		rep.Outcome = OutcomeCancelled
	default:
		rep.Outcome = OutcomeFailed
	}
	if err != nil {
		rep.Error = err.Error()
	}
	for i := range rep.Steps {
		s := &rep.Steps[i]
		if s.Result == StepRunning {
			s.DurationMS = rep.End.Sub(s.Start).Milliseconds()
			if err != nil {
				s.Result = StepFailed
			} else {
				s.Result = StepSucceeded
			}
		}
	}
	if dropped > 0 {
		rep.addTruncation("log", dropped)
	}
	// The log records belong to the capture's rings and to other recorders as
	// well, attributes and bodies perhaps to the bridge: work on a copy.
	rep = rep.clone()
	if rep.Device != nil {
		rep.Device.countCoverage()
	}
	r.s.redactor().boundTexts(rep)
	r.s.redactor().report(rep)
	r.s.classify(rep, err)
	for i, e := range rep.Diagnosis.Evidence {
		rep.Diagnosis.Evidence[i] = r.s.redactor().bounded(e, maxTextBytes)
	}
	r.s.redactor().report(rep)      // the evidence a classifier quoted
	rep.names(r.s.redactor().known) // after the classifiers, which know steps and checks by name
	if rep.Outcome == OutcomeSucceeded && !r.keepLog && rep.Kind != KindDevice && rep.Kind != KindRecording {
		rep.Log, rep.Messages, rep.Compact = nil, nil, true
	}
	capSize(rep, r.s.maxBytes)
	r.final = rep
	close(r.ready) // before keep, whose OnReport may ask for the report again
	r.s.keep(rep)
	return rep.clone()
}

// steadyTimes puts r's times on the clock of its start, by the monotonic
// clock: otherwise a clock that is set meanwhile falsifies the duration and
// the order of a recording. A time without a monotonic part, a device's own,
// stays.
func (r *Report) steadyTimes() {
	steady := func(t *time.Time) { *t = r.Start.Add(t.Sub(r.Start)) }
	steady(&r.End)
	for i := range r.Steps {
		steady(&r.Steps[i].Start)
	}
	for i := range r.Messages {
		steady(&r.Messages[i].At)
	}
	if rc := r.Recording; rc != nil {
		for i := range rc.Changes {
			steady(&rc.Changes[i].At)
		}
		for i := range rc.Events {
			steady(&rc.Events[i].At)
		}
		for i := range rc.Marks {
			steady(&rc.Marks[i].At)
		}
	}
}

// maxEntries bounds the messages, changes and events of an open report each,
// so that a value that never rests cannot fill the memory. The oldest go.
const maxEntries = 10_000

// addBounded appends v to a part of rep, within maxEntries.
func addBounded[T any](rep *Report, part string, list []T, v T) []T {
	if len(list) >= maxEntries {
		var zero T
		list[0] = zero // release what it holds
		list = list[1:]
		rep.addTruncation(part, 1)
	}
	return append(list, v)
}

// describeDefault is a step error's data without a bridge's help: the
// message and the innermost error's type.
func describeDefault(err error) *StepError {
	inner := err
	for {
		u := errors.Unwrap(inner)
		if u == nil {
			break
		}
		inner = u
	}
	class := fmt.Sprintf("%T", inner)
	if strings.HasPrefix(class, "*errors.") || strings.HasPrefix(class, "*fmt.") {
		class = ""
	}
	return &StepError{Class: strings.TrimPrefix(class, "*"), Message: err.Error()}
}
