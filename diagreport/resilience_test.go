// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-bridgeui Authors.

package diagreport

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

var errTest = errors.New("no answer")

// A report just kept stays, whatever the clock says.
func TestANewReportStaysWithAWrongClock(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	type op struct {
		at  time.Duration
		err error
	}
	for name, tc := range map[string]struct {
		keep int
		kind Kind
		ops  []op
		last int // how many of the last reports stay
	}{
		"clock behind":             {2, KindCommand, []op{{0, errTest}, {time.Second, errTest}, {-time.Hour, errTest}}, 1},
		"one report of the future": {3, KindDevice, []op{{24 * time.Hour, nil}, {0, nil}, {time.Minute, nil}, {2 * time.Minute, errTest}}, 1},
		"all of the future":        {2, KindCommand, []op{{24 * time.Hour, errTest}, {24 * time.Hour, errTest}, {0, errTest}, {time.Minute, errTest}}, 2},
	} {
		t.Run(name, func(t *testing.T) {
			now := t0
			f := newFixture(t, Options{Dir: t.TempDir(), Keep: tc.keep, Now: func() time.Time { return now }})
			ids := make([]string, 0, len(tc.ops))
			for _, o := range tc.ops {
				now = t0.Add(o.at)
				ids = append(ids, f.store.Begin(tc.kind, Begin{Subject: "a"}).Finish(o.err).ID)
			}
			for _, id := range ids[len(ids)-tc.last:] {
				if _, err := f.store.Get(id); err != nil {
					t.Errorf("%s: %v", id, err)
				}
			}
			if n := len(f.store.List("")); n != tc.keep {
				t.Errorf("%d reports, want %d", n, tc.keep)
			}
		})
	}
}

// A report the disk refuses, which the restart loses, costs no file.
func TestARefusedReportCostsNoFile(t *testing.T) {
	dir := t.TempDir()
	f := newFixture(t, Options{Dir: dir, Keep: 2})
	want := map[string]bool{}
	for range 2 {
		want[f.store.Begin(KindCommand, Begin{}).Finish(errTest).ID] = true
	}
	for range 3 {
		rec := f.store.Begin(KindCommand, Begin{})
		if err := os.MkdirAll(filepath.Join(dir, rec.ID()+".json", "in the way"), 0o700); err != nil {
			t.Fatal(err)
		}
		if _, err := f.store.Get(rec.Finish(errTest).ID); err != nil {
			t.Errorf("the refused report: %v", err)
		}
	}
	after := newFixture(t, Options{Dir: dir, Keep: 2})
	for _, s := range after.store.List("") {
		delete(want, s.ID)
	}
	if len(want) != 0 {
		t.Errorf("gone after a restart: %v", want)
	}
}

// A bug in the bridge's code costs what it adds, not the report or the
// process.
func TestPanickingCallbacksCostOnlyTheirShare(t *testing.T) {
	for name, opts := range map[string]Options{
		"Classifiers": {Classifiers: []Classifier{func(*Report, error) (Code, []string, bool) { panic("bug") }}},
		"Environment": {Environment: func() []Attr { panic("bug") }},
		"Describe":    {Describe: func(error) *StepError { panic("bug") }},
		"OnReport":    {OnReport: func(Summary) { panic("bug") }},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, opts)
			rec := f.store.Begin(KindCommand, Begin{})
			rec.Step("send").End(errTest)
			rep := rec.Finish(errTest)
			if _, err := f.store.Get(rep.ID); err != nil || rep.Error != errTest.Error() || rep.Steps[0].Error.Message != errTest.Error() {
				t.Errorf("report %+v, %v", rep, err)
			}
			id, err := f.store.StartRecording(context.Background(), Begin{Subject: "a"}, 0,
				func(context.Context, *Recorder) ([]Attr, time.Duration, func(), error) { return nil, 0, nil, nil })
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.store.StopRecording(id, "user"); err != nil {
				t.Error(err)
			}
		})
	}
}

// The file is safe before an older one is removed for it. This pins the calls
// and their order; that a file survives a power cut it cannot show.
func TestAReportIsSyncedBeforeAnOlderOneGoes(t *testing.T) {
	dir := t.TempDir()
	f := newFixture(t, Options{Dir: dir, Keep: 1})
	old := f.store.Begin(KindCommand, Begin{}).Finish(errTest).ID + ".json"
	rec := f.store.Begin(KindCommand, Begin{})
	var calls []string
	f.store.syncFile = func(file *os.File) error {
		what := "file"
		if file.Name() == dir {
			what = "directory"
		}
		for _, name := range []string{old, rec.ID() + ".json"} {
			if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
				what += map[bool]string{true: " old", false: " new"}[name == old]
			}
		}
		calls = append(calls, what)
		return nil
	}
	rec.Finish(errTest)
	if want := []string{"file old", "directory old new"}; !slices.Equal(calls, want) {
		t.Errorf("synced %q, want %q", calls, want)
	}
	f.store.syncFile = func(*os.File) error { return errTest }
	refused := f.store.Begin(KindCommand, Begin{}).Finish(errTest).ID
	if _, err := os.Stat(filepath.Join(dir, refused+".json")); err == nil {
		t.Error("a report that could not be synced has its name")
	}
	if _, err := f.store.Get(refused); err != nil {
		t.Error(err)
	}
}

// What the disk refused is written once it takes files again.
func TestRefusedReportsAreWrittenLater(t *testing.T) {
	for name, breakDir := range map[string]func(dir string) error{
		"at the start": func(dir string) error { return os.WriteFile(dir, nil, 0o600) },
		"removed":      func(string) error { return nil },
	} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "reports")
			if err := breakDir(dir); err != nil {
				t.Fatal(err)
			}
			f := newFixture(t, Options{Dir: dir})
			ids := []string{f.store.Begin(KindCommand, Begin{}).Finish(errTest).ID}
			if err := os.RemoveAll(dir); err != nil {
				t.Fatal(err)
			}
			ids = append(ids, f.store.Begin(KindCommand, Begin{}).Finish(errTest).ID)
			again := newFixture(t, Options{Dir: dir})
			if name == "removed" {
				ids = ids[1:]
			}
			for _, id := range ids {
				if _, err := again.store.Get(id); err != nil {
					t.Errorf("%s: %v", id, err)
				}
			}
		})
	}
}

// A feed that does not end keeps neither the recording nor a stop waiting.
func TestAHangingFeedDoesNotKeepTheReport(t *testing.T) {
	old := stopLimit
	stopLimit = 100 * time.Millisecond
	t.Cleanup(func() { stopLimit = old })
	f := newFixture(t, Options{})
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	start := func(hang bool) string {
		id, err := f.store.StartRecording(context.Background(), Begin{Subject: "a"}, 0,
			func(ctx context.Context, _ *Recorder) ([]Attr, time.Duration, func(), error) {
				return nil, 0, func() {
					<-ctx.Done() // ends before stop is called
					if hang {
						<-release
					}
				}, nil
			})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	ids := []string{start(true), start(false)}
	done := make(chan struct{})
	go func() { f.store.StopAll("shutdown"); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("StopAll waits for the feed")
	}
	for _, id := range ids {
		r, err := f.store.Get(id)
		if err != nil || r.Recording.Stopped != "shutdown" || r.Outcome != OutcomeSucceeded {
			t.Errorf("%s: %+v, %v", id, r, err)
		}
	}
}

// StopAll waits for a recording that ends at the same moment.
func TestStopAllWaitsForARecordingThatEnds(t *testing.T) {
	f := newFixture(t, Options{})
	in, release := make(chan struct{}), make(chan struct{})
	id, err := f.store.StartRecording(context.Background(), Begin{Subject: "a"}, 0,
		func(context.Context, *Recorder) ([]Attr, time.Duration, func(), error) {
			return nil, 0, func() { close(in); <-release }, nil
		})
	if err != nil {
		t.Fatal(err)
	}
	go func() { _, _ = f.store.StopRecording(id, "limit") }()
	<-in
	time.AfterFunc(50*time.Millisecond, func() { close(release) })
	f.store.StopAll("shutdown")
	if _, err := f.store.Get(id); err != nil {
		t.Error(err)
	}
}

func TestAnOpenReportIsBounded(t *testing.T) {
	f := newFixture(t, Options{MaxBytes: 64 << 20})
	rec := f.store.Begin(KindRecording, Begin{})
	rec.StartRecording(nil, time.Minute, 0)
	for range maxEntries + 5 {
		rec.Event("Alive", "")
		rec.Change("Level", "1", "2")
		rec.Message(Message{})
	}
	rec.Event("last", "")
	r := rec.Finish(nil)
	ev := r.Recording.Events
	if len(ev) != maxEntries || ev[len(ev)-1].Key != "last" || len(r.Recording.Changes) != maxEntries || len(r.Messages) != maxEntries {
		t.Errorf("%d events, %d changes, %d messages", len(ev), len(r.Recording.Changes), len(r.Messages))
	}
	got := map[string]int{}
	for _, tr := range r.Truncated {
		got[tr.Part] = tr.Dropped
	}
	if got["recording.events"] != 6 || got["recording.changes"] != 5 || got["messages"] != 5 {
		t.Errorf("truncated %v", got)
	}
}

// OnReport and every later caller get the report, not an empty one.
func TestFinishAgainDuringFinish(t *testing.T) {
	var rec *Recorder
	var inside string
	f := newFixture(t, Options{OnReport: func(Summary) { inside = rec.Finish(nil).ID }})
	rec = f.store.Begin(KindCommand, Begin{})
	if id := rec.Finish(errTest).ID; inside != id || !strings.HasPrefix(id, "command-") {
		t.Errorf("inside %q, want %q", inside, id)
	}
}
