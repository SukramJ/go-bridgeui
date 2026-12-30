// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-bridgeui Authors.

package diagreport

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// A bridge's feed that panics ends its recording, not the process.
func TestPanickingWatch(t *testing.T) {
	f := newFixture(t, Options{})
	_, err := f.store.StartRecording(context.Background(), Begin{Subject: "pump"}, 0, func(context.Context, *Recorder) ([]Attr, time.Duration, func(), error) {
		panic("start")
	})
	if err == nil || !strings.Contains(err.Error(), "panic: start") || len(f.store.Recordings()) != 0 {
		t.Errorf("err %v, %d running", err, len(f.store.Recordings()))
	}
	list := f.store.List(KindRecording)
	if len(list) != 1 || list[0].Outcome != OutcomeFailed {
		t.Fatalf("reports: %+v", list)
	}
	r, _ := f.store.Get(list[0].ID)
	if len(r.Sections) != 1 || !strings.Contains(r.Sections[0].Text, "TestPanickingWatch") {
		t.Errorf("the report does not say where: %+v", r.Sections)
	}

	id, err := f.store.StartRecording(context.Background(), Begin{Subject: "pump"}, 0, func(context.Context, *Recorder) ([]Attr, time.Duration, func(), error) {
		return nil, 0, func() { panic("stop") }, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if r, err := f.store.StopRecording(id, "user"); err != nil || r.Outcome != OutcomeFailed || r.Error == "" {
		t.Errorf("panicking stop: %+v %v", r, err)
	}
}

// The limit also ends a recording whose feed does not start.
func TestLimitEndsAHangingWatch(t *testing.T) {
	f := newFixture(t, Options{})
	done := make(chan error, 1)
	go func() {
		_, err := f.store.StartRecording(context.Background(), Begin{Subject: "pump"}, 20*time.Millisecond, func(ctx context.Context, _ *Recorder) ([]Attr, time.Duration, func(), error) {
			<-ctx.Done()
			return nil, 0, nil, ctx.Err()
		})
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) || len(f.store.Recordings()) != 0 || len(f.store.List(KindRecording)) != 1 {
			t.Errorf("err %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Error("the recording never ended")
		f.store.StopAll("test")
	}
}
