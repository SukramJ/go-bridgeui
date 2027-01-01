// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-bridgeui Authors.

package diagreport

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"
)

// Bounds of the learn recordings a [Store] runs.
const (
	// DefaultRecordingLimit ends a recording nobody stops.
	DefaultRecordingLimit = 15 * time.Minute
	// MaxRecordingLimit bounds a requested limit.
	MaxRecordingLimit = time.Hour
	// MaxRecordings is how many recordings run at once.
	MaxRecordings = 2
	// MaxMarkChars bounds a mark's text and note each.
	MaxMarkChars = 500
)

// The recording errors.
var (
	// ErrTooManyRecordings: [MaxRecordings] already run.
	ErrTooManyRecordings = errors.New("diagreport: too many recordings")
	// ErrNoRecording: no running recording has that id.
	ErrNoRecording = errors.New("diagreport: no such recording")
)

// Watch is a bridge's feed of one device for a learn recording: it starts
// feeding the device's value changes and events into rec
// ([Recorder.Change], [Recorder.Event]) and returns the current values, the
// read interval (zero when the device pushes every change) and a func that
// stops the feed. It may set the model ([Recorder.SetModel]). ctx ends when
// the recording ends, before stop is called. The report does not wait longer
// than five seconds for stop.
type Watch func(ctx context.Context, rec *Recorder) (baseline []Attr, interval time.Duration, stop func(), err error)

// ActiveRecording is a running recording's head.
type ActiveRecording struct {
	ID      string    `json:"id"`
	Subject string    `json:"subject"`
	Model   string    `json:"model,omitempty"`
	Start   time.Time `json:"start"`
	LimitMS int64     `json:"limit_ms"`
	Changes int       `json:"changes"`
	Marks   int       `json:"marks"`
}

type activeRecording struct {
	rec    *Recorder
	stop   func()
	cancel context.CancelFunc
	timer  *time.Timer
}

// StartRecording starts a learn recording of b.Subject through watch, ended
// by [Store.StopRecording] or after limit (zero means
// [DefaultRecordingLimit], at most [MaxRecordingLimit]). It returns the
// recording's id, which is also its report's. A watch that fails ends the
// recording at once, its report kept with the error; so does one that
// panics. The limit counts from here, also while watch starts. The recording
// outlives ctx (a request's): it keeps ctx's values, not its end.
func (s *Store) StartRecording(ctx context.Context, b Begin, limit time.Duration, watch Watch) (string, error) {
	limit = min(cmpOrDuration(limit, DefaultRecordingLimit), MaxRecordingLimit)
	s.recMu.Lock()
	if len(s.recs) >= MaxRecordings {
		s.recMu.Unlock()
		return "", ErrTooManyRecordings
	}
	b.KeepLog = true
	b.Trigger = cmpOr(b.Trigger, "request")
	rec := s.Begin(KindRecording, b)
	rec.Identify("device", b.Subject)
	rec.StartRecording(nil, limit, 0)
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	id := rec.ID()
	a := &activeRecording{rec: rec, cancel: cancel}
	a.timer = time.AfterFunc(limit, func() { _, _ = s.StopRecording(id, "limit") })
	s.recs[id] = a
	s.recMu.Unlock()

	var baseline []Attr
	var interval time.Duration
	var stop func()
	err := rec.guard(func() (err error) {
		baseline, interval, stop, err = watch(rec.Context(ctx), rec)
		return err
	})
	if err != nil {
		s.recMu.Lock()
		delete(s.recs, id)
		s.recMu.Unlock()
		a.timer.Stop()
		cancel()
		rec.StopRecording("failed")
		rec.Finish(err)
		return "", err
	}
	rec.edit(func(rep *Report) {
		rep.Recording.Baseline = baseline
		rep.Recording.IntervalMS = interval.Milliseconds()
	})
	s.recMu.Lock()
	if _, running := s.recs[id]; !running {
		// Stopped while the watch started: end the feed here.
		s.recMu.Unlock()
		return id, rec.guardStop(stop)
	}
	a.stop = stop
	s.recMu.Unlock()
	return id, nil
}

// MarkRecording adds the user's mark to the running recording id. Text and
// note are trimmed and cut at [MaxMarkChars].
func (s *Store) MarkRecording(id, text, note string) error {
	s.recMu.Lock()
	a, ok := s.recs[id]
	s.recMu.Unlock()
	if !ok {
		return ErrNoRecording
	}
	a.rec.Mark(clip(text), clip(note))
	return nil
}

// StopRecording ends the running recording id with reason ("user",
// "limit", "offline", "shutdown") and returns its kept report.
func (s *Store) StopRecording(id, reason string) (*Report, error) {
	s.recMu.Lock()
	a, ok := s.recs[id]
	if !ok {
		s.recMu.Unlock()
		return nil, ErrNoRecording
	}
	delete(s.recs, id)
	ended, stop := make(chan struct{}), a.stop
	s.ends[id] = ended
	s.recMu.Unlock()
	defer func() {
		s.recMu.Lock()
		delete(s.ends, id)
		s.recMu.Unlock()
		close(ended)
	}()
	a.timer.Stop()
	if stop != nil {
		a.cancel() // the feed may wait for this before stop returns
	}
	err := a.rec.guardStop(stop)
	a.rec.StopRecording(reason)
	rep := a.rec.Finish(err)
	a.cancel() // last: a watch that still starts returns now, and its error is not the report's
	return rep, nil
}

// maxStackBytes bounds the stack a report shows of a panic: the callers next
// to it.
const maxStackBytes = 8 << 10

// guard calls fn, a bridge's, and turns a panic in it into an error, with the
// stack in the report: a bug in reading one device then costs that report and
// not the process.
func (r *Recorder) guard(fn func() error) (err error) {
	defer func() {
		if p := recover(); p != nil {
			stack := debug.Stack()
			r.Section(Section{Source: "bridge", Title: "Stack", Text: string(stack[:min(len(stack), maxStackBytes)])})
			err = fmt.Errorf("panic: %v", p)
		}
	}()
	return fn()
}

// stopLimit bounds the wait for a bridge's func that ends a feed. A var, not a
// const, so tests can shorten it.
var stopLimit = 5 * time.Second

// guardStop ends a feed; stop may be nil. What was recorded does not depend on
// it, so one that does not return is left behind after stopLimit.
func (r *Recorder) guardStop(stop func()) error {
	if stop == nil {
		return nil
	}
	done := make(chan error, 1)
	go func() { done <- r.guard(func() error { stop(); return nil }) }()
	limit := time.NewTimer(stopLimit)
	defer limit.Stop()
	select {
	case err := <-done:
		return err
	case <-limit.C:
		r.s.log.Warn("diagreport.feed_hangs", "id", r.ID(), "after", stopLimit)
		return nil
	}
}

// StopAll ends every running recording and returns when each one's report is
// kept, also of those that are ending already. [bridgeui.Server.Run] calls it
// when it stops.
func (s *Store) StopAll(reason string) {
	var wg sync.WaitGroup
	s.recMu.Lock()
	for _, ended := range s.ends {
		wg.Go(func() { <-ended })
	}
	for id := range s.recs {
		wg.Go(func() { _, _ = s.StopRecording(id, reason) })
	}
	s.recMu.Unlock()
	wg.Wait()
}

// Recordings returns the running recordings, oldest first.
func (s *Store) Recordings() []ActiveRecording {
	s.recMu.Lock()
	recs := make([]*Recorder, 0, len(s.recs))
	for _, a := range s.recs {
		recs = append(recs, a.rec)
	}
	s.recMu.Unlock()
	out := make([]ActiveRecording, 0, len(recs))
	for _, r := range recs {
		r.mu.Lock()
		rep := r.r
		ar := ActiveRecording{ID: rep.ID, Subject: rep.Subject, Model: rep.Model, Start: rep.Start}
		if rc := rep.Recording; rc != nil {
			ar.LimitMS, ar.Changes, ar.Marks = rc.LimitMS, len(rc.Changes), len(rc.Marks)
		}
		r.mu.Unlock()
		out = append(out, ar)
	}
	slices.SortFunc(out, func(a, b ActiveRecording) int { return a.Start.Compare(b.Start) })
	return out
}

func clip(s string) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > MaxMarkChars {
		s = string(r[:MaxMarkChars])
	}
	return s
}

func cmpOrDuration(a, b time.Duration) time.Duration {
	if a > 0 {
		return a
	}
	return b
}
