// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-bridgeui Authors.

package bridgeui

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"math"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SukramJ/go-bridgeui/diagreport"
)

// runServer runs a server on a free port and returns its URL and a func that
// stops it and waits.
func runServer(t *testing.T, opts Options, b Backend) (url string, stop func()) {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	opts.Bind = ln.Addr().String()
	_ = ln.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- New(opts, b).Run(ctx) }()
	stop = func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(15 * time.Second):
			t.Error("Run did not return")
		}
	}
	url = "http://" + opts.Bind
	for range 100 {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, url+"/api/health", http.NoBody)
		res, err := http.DefaultClient.Do(req)
		if err == nil {
			_ = res.Body.Close()
			return url, stop
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("no server")
	return "", nil
}

// A recording under way when the bridge stops is kept, with the marks the page
// confirmed.
func TestStopKeepsARunningRecording(t *testing.T) {
	dir := t.TempDir()
	st, err := diagreport.Open(diagreport.Options{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	url, stop := runServer(t, Options{Reports: st, Onboarding: &fakeOnboarding{}}, &fakeBackend{})
	code, out := postReportJSON(t, url+"/api/recordings", `{"device":"hood"}`)
	if code != http.StatusOK {
		t.Fatalf("start %d %v", code, out)
	}
	if code, out := postReportJSON(t, url+"/api/recordings/"+out["id"]+"/mark", `{"text":"turned it on"}`); code != http.StatusOK {
		t.Fatalf("mark %d %v", code, out)
	}
	stop()
	again, err := diagreport.Open(diagreport.Options{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	rep, err := again.Get(out["id"])
	if err != nil {
		t.Fatal(err)
	}
	if rc := rep.Recording; rc == nil || len(rc.Marks) != 1 || rc.Marks[0].Text != "turned it on" {
		t.Errorf("recording %+v", rep.Recording)
	}
}

// workingBackend writes for a while, unless its context ends first.
type workingBackend struct {
	fakeBackend
	in chan struct{}
}

func (b *workingBackend) Write(ctx context.Context, _, _, _ string) error {
	b.in <- struct{}{}
	select {
	case <-time.After(300 * time.Millisecond):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// A command in work when the server stops is carried out and answered.
func TestStopLetsAWriteFinish(t *testing.T) {
	b := &workingBackend{in: make(chan struct{}, 1)}
	url, stop := runServer(t, Options{}, b)
	code := make(chan int, 1)
	go func() {
		c, _ := postReportJSON(t, url+"/api/write", `{"device":"SN1","key":"k","value":1}`)
		code <- c
	}()
	<-b.in
	stop()
	if c := <-code; c != http.StatusOK {
		t.Errorf("status %d", c)
	}
}

// The answer to a call that took longer than the write deadline arrives.
func TestASlowWriteIsAnswered(t *testing.T) {
	old := writeDeadline
	writeDeadline = 100 * time.Millisecond
	t.Cleanup(func() { writeDeadline = old })
	ts := newTestServer(Options{}, &workingBackend{in: make(chan struct{}, 1)})
	t.Cleanup(ts.Close)
	if c, _ := postReportJSON(t, ts.URL+"/api/write", `{"device":"SN1","key":"k","value":1}`); c != http.StatusOK {
		t.Errorf("status %d", c)
	}
}

// stuckOnboarding never returns from reading a device.
type stuckOnboarding struct {
	fakeOnboarding
	release chan struct{}
}

func (o *stuckOnboarding) DeviceProfile(context.Context, string) (string, diagreport.DeviceProfile, error) {
	<-o.release
	return "", diagreport.DeviceProfile{}, nil
}

func TestAStuckDeviceDoesNotBlockTheReports(t *testing.T) {
	limit, grace := profileLimit, profileGrace
	profileLimit, profileGrace = 50*time.Millisecond, 50*time.Millisecond
	t.Cleanup(func() { profileLimit, profileGrace = limit, grace })
	ob := &stuckOnboarding{release: make(chan struct{})}
	t.Cleanup(func() { close(ob.release) })
	st, err := diagreport.Open(diagreport.Options{})
	if err != nil {
		t.Fatal(err)
	}
	reports := &DeviceReports{Store: st, Onboarding: ob}
	for range 2 {
		if !reports.Request(t.Context(), "hood") {
			t.Fatal("refused")
		}
		reports.Wait()
	}
	l := st.List(diagreport.KindDevice)
	if len(l) != 2 || l[0].Outcome != diagreport.OutcomeFailed {
		t.Errorf("reports %+v", l)
	}
	if _, err := DeviceReport(t.Context(), st, ob, "hood", "x"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v", err)
	}
}

// oddBackend has values JSON cannot hold, and items that change.
type oddBackend struct {
	fakeBackend
	entries []Entry
	more    atomic.Bool
}

func (b *oddBackend) Snapshot() Snapshot {
	return Snapshot{Devices: []Device{{
		ID: "SN1", Entries: b.entries,
		Tables: []Table{{Rows: []Row{{Cells: []any{math.Inf(1), 1}}}}},
	}}}
}

func (b *oddBackend) Items() []Item {
	if b.more.Load() {
		return append(b.fakeBackend.Items(), Item{Key: "later"})
	}
	return b.fakeBackend.Items()
}

// frames reads the stream of a server.
func frames(t *testing.T, url string) func() liveView {
	t.Helper()
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, url+"/api/events", http.NoBody)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = res.Body.Close() })
	r := bufio.NewReader(res.Body)
	return func() liveView {
		t.Helper()
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			if data, ok := strings.CutPrefix(line, "data: "); ok {
				var v liveView
				if err := json.Unmarshal([]byte(data), &v); err != nil {
					t.Fatal(err)
				}
				return v
			}
		}
	}
}

// One value that is no number costs that value, not the page.
func TestAValueThatIsNoNumberKeepsTheStream(t *testing.T) {
	b := &oddBackend{entries: []Entry{{Key: "a", Value: math.NaN()}, {Key: "b", Value: 2.5}}}
	ts := newTestServer(Options{}, b)
	t.Cleanup(ts.Close)
	d := frames(t, ts.URL)().Snapshot.Devices[0]
	if d.Entries[0].Value != "NaN" || d.Entries[1].Value != 2.5 || d.Tables[0].Rows[0].Cells[0] != "+Inf" {
		t.Errorf("device %+v", d)
	}
	if v, ok := b.entries[0].Value.(float64); !ok || !math.IsNaN(v) {
		t.Error("the backend's own entries were changed")
	}
}

// A frame tells when the items change, and which version of the page it is for.
func TestFramesNameWhatThePageHasToReadAgain(t *testing.T) {
	b := &oddBackend{}
	b.changes = make(chan struct{})
	ts := newTestServer(Options{}, b)
	t.Cleanup(ts.Close)
	next := frames(t, ts.URL)
	first := next()
	b.changes <- struct{}{}
	if same := next(); same.Rev != first.Rev || same.Page != first.Page || first.Rev == "" || first.Page == "" || first.Now.IsZero() {
		t.Errorf("frames %q %q, then %q %q", first.Rev, first.Page, same.Rev, same.Page)
	}
	b.more.Store(true)
	b.changes <- struct{}{}
	if next().Rev == first.Rev {
		t.Error("rev stays although the items changed")
	}
	other := newTestServer(Options{Layout: Layout{Brand: "other"}}, b)
	t.Cleanup(other.Close)
	if frames(t, other.URL)().Page == first.Page {
		t.Error("page stays although the layout changed")
	}
}

// Many changes make few frames, and the last one is not lost.
func TestManyChangesMakeFewFrames(t *testing.T) {
	b := &oddBackend{}
	b.changes = make(chan struct{})
	ts := newTestServer(Options{}, b)
	t.Cleanup(ts.Close)
	next := frames(t, ts.URL)
	first := next()
	start := time.Now()
	for range 200 {
		b.changes <- struct{}{}
	}
	b.more.Store(true)
	b.changes <- struct{}{}
	n := 1
	for next().Rev == first.Rev {
		n++
	}
	if most := int(time.Since(start)/minFrameGap) + 1; n > most {
		t.Errorf("%d frames in %s", n, time.Since(start))
	}
}
