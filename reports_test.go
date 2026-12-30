// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-bridgeui Authors.

package bridgeui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SukramJ/go-bridgeui/diagreport"
)

// fakeOnboarding serves device "hood" and refuses any other.
type fakeOnboarding struct {
	mu        sync.Mutex
	stopped   bool
	rec       *diagreport.Recorder
	failWatch error
}

func (f *fakeOnboarding) DeviceProfile(_ context.Context, device string) (string, diagreport.DeviceProfile, error) {
	if device != "hood" {
		return "", diagreport.DeviceProfile{}, ErrUnknownDevice
	}
	return "DWK87FN60", diagreport.DeviceProfile{Known: true, Capabilities: []diagreport.Capability{
		{Key: "VentingLevel", Type: "enum", Values: []string{"FanOff", "FanStage01"}, Coverage: diagreport.CoverageCurated},
		{Key: "Boost", Type: "bool", Coverage: diagreport.CoverageUnknown},
	}}, nil
}

func (f *fakeOnboarding) Watch(_ context.Context, device string, rec *diagreport.Recorder) ([]diagreport.Attr, time.Duration, func(), error) {
	if device != "hood" {
		return nil, 0, nil, ErrUnknownDevice
	}
	if f.failWatch != nil {
		return nil, 0, nil, f.failWatch
	}
	rec.SetModel("DWK87FN60")
	f.mu.Lock()
	f.rec = rec
	f.mu.Unlock()
	return []diagreport.Attr{{Key: "VentingLevel", Value: "FanOff"}}, 0, func() {
		f.mu.Lock()
		f.stopped = true
		f.mu.Unlock()
	}, nil
}

func newReportServer(t *testing.T, ob Onboarding) (*httptest.Server, *diagreport.Store) {
	t.Helper()
	st, err := diagreport.Open(diagreport.Options{Bridge: diagreport.Bridge{Name: "test", Version: "1", Repository: "SukramJ/go-test2mqtt"}})
	if err != nil {
		t.Fatal(err)
	}
	ts := newTestServer(Options{Reports: st, Onboarding: ob}, &fakeBackend{})
	t.Cleanup(ts.Close)
	return ts, st
}

func postReportJSON(t *testing.T, url, body string) (code int, out map[string]string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	_ = json.NewDecoder(res.Body).Decode(&out)
	return res.StatusCode, out
}

func getReportJSON(t *testing.T, url string, v any) int {
	t.Helper()
	res, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	if v != nil {
		_ = json.NewDecoder(res.Body).Decode(v)
	}
	return res.StatusCode
}

func TestReportRoutesOffWithoutStore(t *testing.T) {
	ts := newTestServer(Options{}, &fakeBackend{})
	defer ts.Close()
	if code := getReportJSON(t, ts.URL+"/api/reports", nil); code != http.StatusNotFound {
		t.Errorf("GET /api/reports without a store: %d", code)
	}
}

func TestReportListDetailAndFiles(t *testing.T) {
	ts, st := newReportServer(t, nil)
	rec := st.Begin(diagreport.KindConnection, diagreport.Begin{Subject: "SN123456789", Model: "P40", Trigger: "offline"})
	rec.Identify("serial", "SN123456789")
	rep := rec.Finish(errors.New("dial tcp 192.168.1.20:502: i/o timeout"))

	var list reportsView
	if code := getReportJSON(t, ts.URL+"/api/reports", &list); code != http.StatusOK {
		t.Fatalf("list: %d", code)
	}
	if list.Repository != "SukramJ/go-test2mqtt" || list.Onboarding || len(list.Reports) != 1 || list.Reports[0].ID != rep.ID {
		t.Errorf("list: %+v", list)
	}

	var v reportView
	if code := getReportJSON(t, ts.URL+"/api/reports/"+rep.ID, &v); code != http.StatusOK {
		t.Fatalf("detail: %d", code)
	}
	if v.Report.ID != rep.ID || v.Report.Subject != "SN123456789" || !strings.Contains(v.IssueURL, "github.com/SukramJ/go-test2mqtt/issues/new") || !v.IssueInline {
		t.Errorf("detail: %+v", v)
	}
	if strings.Contains(v.Issue, "SN123456789") || strings.Contains(v.Issue, "192.168.1.20") {
		t.Error("issue text carries identifiers")
	}

	for file, want := range map[string]string{"full.json": "SN123456789", "public.json": `"variant": "public"`, "public.md": "## Diagnostic report"} {
		res, err := http.Get(ts.URL + "/api/reports/" + rep.ID + "/" + file)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if res.StatusCode != http.StatusOK || !strings.Contains(string(b), want) {
			t.Errorf("%s: %d %s", file, res.StatusCode, b)
		}
		if cd := res.Header.Get("Content-Disposition"); cd != `attachment; filename="`+rep.ID+"-"+file+`"` {
			t.Errorf("%s disposition %q", file, cd)
		}
		if file != "full.json" && strings.Contains(string(b), "SN123456789") {
			t.Errorf("%s carries the serial", file)
		}
	}
	for _, path := range []string{"/api/reports/" + rep.ID + "/secret.txt", "/api/reports/connection-ffffffffffffffff", "/api/reports/..%2f..%2fetc"} {
		if code := getReportJSON(t, ts.URL+path, nil); code != http.StatusNotFound {
			t.Errorf("%s: %d", path, code)
		}
	}
}

func TestReportCreateDeviceProfile(t *testing.T) {
	ob := &fakeOnboarding{}
	ts, st := newReportServer(t, ob)
	code, out := postReportJSON(t, ts.URL+"/api/reports", `{"kind":"device","device":"hood"}`)
	if code != http.StatusOK || out["id"] == "" {
		t.Fatalf("create: %d %v", code, out)
	}
	r, err := st.Get(out["id"])
	if err != nil || r.Kind != diagreport.KindDevice || r.Model != "DWK87FN60" || r.Device == nil || r.Diagnosis.Code != diagreport.CodeDevicePartial {
		t.Fatalf("profile report: %+v %v", r, err)
	}
	if code, _ := postReportJSON(t, ts.URL+"/api/reports", `{"kind":"device","device":"other"}`); code != http.StatusNotFound {
		t.Errorf("unknown device: %d", code)
	}
	if code, _ := postReportJSON(t, ts.URL+"/api/reports", `{"kind":"startup"}`); code != http.StatusBadRequest {
		t.Errorf("other kind: %d", code)
	}
	if code, _ := postReportJSON(t, ts.URL+"/api/reports", `{`); code != http.StatusBadRequest {
		t.Errorf("bad JSON: %d", code)
	}

	noOb, _ := newReportServer(t, nil)
	if code, _ := postReportJSON(t, noOb.URL+"/api/reports", `{"kind":"device","device":"hood"}`); code != http.StatusNotFound {
		t.Errorf("without onboarding: %d", code)
	}
	if code, _ := postReportJSON(t, noOb.URL+"/api/recordings", `{"device":"hood"}`); code != http.StatusNotFound {
		t.Errorf("recording without onboarding: %d", code)
	}
}

func TestRecordingLifecycle(t *testing.T) {
	ob := &fakeOnboarding{}
	ts, _ := newReportServer(t, ob)
	code, out := postReportJSON(t, ts.URL+"/api/recordings", `{"device":"hood"}`)
	if code != http.StatusOK {
		t.Fatalf("start: %d %v", code, out)
	}
	id := out["id"]
	ob.mu.Lock()
	ob.rec.Change("VentingLevel", "FanOff", "FanStage01")
	ob.mu.Unlock()
	if code, _ := postReportJSON(t, ts.URL+"/api/recordings/"+id+"/mark", `{"text":"stage 1 on the hood","note":"fan audible"}`); code != http.StatusOK {
		t.Errorf("mark: %d", code)
	}
	if code, _ := postReportJSON(t, ts.URL+"/api/recordings/"+id+"/mark", `{"text":""}`); code != http.StatusBadRequest {
		t.Errorf("empty mark: %d", code)
	}
	var list reportsView
	getReportJSON(t, ts.URL+"/api/reports", &list)
	if len(list.Recordings) != 1 || list.Recordings[0].Changes != 1 || list.Recordings[0].Marks != 1 || list.Recordings[0].Model != "DWK87FN60" {
		t.Errorf("running: %+v", list.Recordings)
	}
	code, out = postReportJSON(t, ts.URL+"/api/recordings/"+id+"/stop", `{}`)
	if code != http.StatusOK || out["id"] != id {
		t.Fatalf("stop: %d %v", code, out)
	}
	ob.mu.Lock()
	stopped := ob.stopped
	ob.mu.Unlock()
	if !stopped {
		t.Error("feed not stopped")
	}
	var v reportView
	getReportJSON(t, ts.URL+"/api/reports/"+id, &v)
	if v.Report.Recording == nil || v.Report.Recording.Stopped != "user" || len(v.Report.Recording.Marks) != 1 || !strings.Contains(v.IssueURL, "device_support.yml") {
		t.Errorf("recording report: %+v", v.Report.Recording)
	}
	for _, path := range []string{"/mark", "/stop"} {
		if code, _ := postReportJSON(t, ts.URL+"/api/recordings/"+id+path, `{"text":"x"}`); code != http.StatusNotFound {
			t.Errorf("%s after stop: %d", path, code)
		}
	}
	if code, _ := postReportJSON(t, ts.URL+"/api/recordings", `{"device":"nope"}`); code != http.StatusNotFound {
		t.Errorf("unknown device: %d", code)
	}
	ob.failWatch = ErrNotReady
	if code, _ := postReportJSON(t, ts.URL+"/api/recordings", `{"device":"hood"}`); code != http.StatusServiceUnavailable {
		t.Errorf("not ready: %d", code)
	}
	ob.failWatch = errors.New("socket closed")
	if code, _ := postReportJSON(t, ts.URL+"/api/recordings", `{"device":"hood"}`); code != http.StatusBadGateway {
		t.Errorf("watch failure: %d", code)
	}
	ob.failWatch = nil
	for range diagreport.MaxRecordings {
		if code, _ := postReportJSON(t, ts.URL+"/api/recordings", `{"device":"hood"}`); code != http.StatusOK {
			t.Fatalf("start: %d", code)
		}
	}
	if code, _ := postReportJSON(t, ts.URL+"/api/recordings", `{"device":"hood"}`); code != http.StatusConflict {
		t.Errorf("too many: %d", code)
	}
}

func TestReportPostsAreSameOriginJSON(t *testing.T) {
	ts, _ := newReportServer(t, &fakeOnboarding{})
	for _, path := range []string{"/api/reports", "/api/recordings", "/api/recordings/x/mark", "/api/recordings/x/stop"} {
		res, err := http.Post(ts.URL+path, "text/plain", strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.StatusCode != http.StatusUnsupportedMediaType {
			t.Errorf("%s with text/plain: %d", path, res.StatusCode)
		}
	}
}

// TestCommonCatalogTranslated holds the built-in bundles to the common
// catalog: every code, guided step, kind and responsibility has its text.
func TestCommonCatalogTranslated(t *testing.T) {
	for _, lang := range []string{"en", "de"} {
		var m map[string]string
		b, _ := staticFS.ReadFile("static/i18n/" + lang + ".json")
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		need := []string{}
		for code, e := range diagreport.CommonCatalog() {
			need = append(need, "diag.code."+string(code))
			for _, g := range e.Steps {
				need = append(need, "diag.step."+g.ID)
			}
			need = append(need, "diag.who."+string(e.Responsibility))
		}
		for _, k := range diagreport.Kinds() {
			need = append(need, "diag.kind."+string(k))
		}
		for _, r := range []diagreport.Responsibility{diagreport.ResponsibilityUser, diagreport.ResponsibilityEnvironment, diagreport.ResponsibilityDevice, diagreport.ResponsibilityVendor} {
			need = append(need, "diag.who."+string(r))
		}
		for _, k := range need {
			if m[k] == "" {
				t.Errorf("%s.json lacks %q", lang, k)
			}
		}
	}
}

// stepText is what the dashboard shows for a step of code: stepText of
// static/app.js, in Go.
func stepText(bundle map[string]string, code diagreport.Code, g diagreport.Guide) string {
	for _, key := range []string{"diag.step." + string(code) + "." + g.ID, "diag.step." + g.ID} {
		if s, ok := bundle[key]; ok {
			return s
		}
	}
	return g.Text
}

// The page shows the text of the bundle, the issue text that of the
// catalog. In English both say the same, also where two codes give one step
// a different text; German then needs two texts as well.
func TestStepTextsFollowTheCatalog(t *testing.T) {
	bundles := map[string]map[string]string{}
	for _, lang := range []string{"en", "de"} {
		b, _ := staticFS.ReadFile("static/i18n/" + lang + ".json")
		var m map[string]string
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		bundles[lang] = m
	}
	german := map[string]string{} // English text → German text
	english := map[string]string{}
	for code, e := range diagreport.CommonCatalog() {
		for _, g := range e.Steps {
			if got := stepText(bundles["en"], code, g); got != g.Text {
				t.Errorf("%s, step %s: the page shows %q, the catalog says %q", code, g.ID, got, g.Text)
			}
			de := stepText(bundles["de"], code, g)
			if had, ok := german[g.Text]; ok && had != de {
				t.Errorf("%q has two German texts: %q and %q", g.Text, had, de)
			}
			if had, ok := english[de]; ok && had != g.Text {
				t.Errorf("German %q stands for %q and %q", de, had, g.Text)
			}
			german[g.Text], english[de] = de, g.Text
		}
	}
}

// The page itself: the step functions of static/app.js run in node against
// the real bundle.
func TestPageStepText(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found")
	}
	src, _ := staticFS.ReadFile("static/app.js")
	fns := regexp.MustCompile(`(?s)\nfunction (?:diagText|stepText)\(.*?\n}`).FindAll(src, -1)
	bundle, _ := staticFS.ReadFile("static/i18n/en.json")
	script := "const I18N = " + string(bundle) + ";\n" + string(bytes.Join(fns, []byte("\n"))) + `
const step = (code, id) => stepText(code, { id, text: "from the bridge" });
console.log(JSON.stringify([step("command-unroutable", "check-config"), step("config-invalid", "check-config"), step("x", "own-step")]));`
	out, err := exec.CommandContext(t.Context(), node, "-e", script).CombinedOutput() //nolint:gosec // G204: node from PATH, our own script
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	var got []string
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	want := []string{
		"Check the topic and payload of the automation or script that sent it.",
		"Correct the options the report names and restart the bridge.",
		"from the bridge",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

// gatedOnboarding holds DeviceProfile until gate is closed.
type gatedOnboarding struct {
	fakeOnboarding
	entered chan struct{}
	gate    chan struct{}
}

func (g *gatedOnboarding) DeviceProfile(ctx context.Context, device string) (string, diagreport.DeviceProfile, error) {
	g.entered <- struct{}{}
	<-g.gate
	return g.fakeOnboarding.DeviceProfile(ctx, device)
}

// TestDeviceReportsOneAtATime: an MQTT request cuts a device report with
// the trigger "mqtt" in the background; a second request while it runs is
// dropped, and an unknown device still leaves its report.
func TestDeviceReportsOneAtATime(t *testing.T) {
	st, err := diagreport.Open(diagreport.Options{Bridge: diagreport.Bridge{Name: "test", Version: "1"}})
	if err != nil {
		t.Fatal(err)
	}
	ob := &gatedOnboarding{entered: make(chan struct{}, 1), gate: make(chan struct{})}
	d := &DeviceReports{Store: st, Onboarding: ob, Logger: slog.New(slog.DiscardHandler)}
	if !d.Request(context.Background(), "hood") {
		t.Fatal("first request refused")
	}
	<-ob.entered
	if d.Request(context.Background(), "hood") {
		t.Error("second request accepted while the first runs")
	}
	close(ob.gate)
	d.Wait()
	list := st.List(diagreport.KindDevice)
	if len(list) != 1 || list[0].Trigger != "mqtt" || list[0].Outcome != diagreport.OutcomeSucceeded || list[0].Model != "DWK87FN60" {
		t.Fatalf("reports: %+v", list)
	}

	go func() { <-ob.entered }()
	if !d.Request(context.Background(), "fridge") {
		t.Fatal("request after the first refused")
	}
	d.Wait()
	if list := st.List(diagreport.KindDevice); len(list) != 2 || list[0].Outcome != diagreport.OutcomeFailed {
		t.Errorf("unknown device: %+v", list)
	}
}

// panickingOnboarding is a bridge whose readers have a bug.
type panickingOnboarding struct{ fakeOnboarding }

func (*panickingOnboarding) DeviceProfile(context.Context, string) (string, diagreport.DeviceProfile, error) {
	panic("index out of range")
}

// TestDeviceReportSurvivesAPanic: a panic in the bridge's reader ends the
// report, not the process, and the report says where it was.
func TestDeviceReportSurvivesAPanic(t *testing.T) {
	st, err := diagreport.Open(diagreport.Options{Bridge: diagreport.Bridge{Name: "test", Version: "1"}})
	if err != nil {
		t.Fatal(err)
	}
	d := &DeviceReports{Store: st, Onboarding: &panickingOnboarding{}, Logger: slog.New(slog.DiscardHandler)}
	for range 2 {
		if !d.Request(context.Background(), "hood") {
			t.Fatal("request refused")
		}
		d.Wait()
	}
	list := st.List(diagreport.KindDevice)
	if len(list) != 2 || list[0].Outcome != diagreport.OutcomeFailed {
		t.Fatalf("reports: %+v", list)
	}
	r, err := st.Get(list[0].ID)
	if err != nil || !strings.Contains(r.Error, "index out of range") || len(r.Sections) != 1 || !strings.Contains(r.Sections[0].Text, "panickingOnboarding") {
		t.Errorf("report: %+v %v", r, err)
	}
}

// TestReportCreateOneAtATime: a device report requested while another one is
// being cut over HTTP is refused, and the next one after it is not.
func TestReportCreateOneAtATime(t *testing.T) {
	ob := &gatedOnboarding{entered: make(chan struct{}, 2), gate: make(chan struct{})}
	ts, st := newReportServer(t, ob)
	const body = `{"kind":"device","device":"hood"}`
	first := make(chan int, 1)
	go func() {
		res, err := http.Post(ts.URL+"/api/reports", "application/json", strings.NewReader(body))
		if err != nil {
			t.Error(err)
			first <- 0
			return
		}
		_ = res.Body.Close()
		first <- res.StatusCode
	}()
	<-ob.entered
	second := make(chan int, 1)
	go func() {
		res, err := http.Post(ts.URL+"/api/reports", "application/json", strings.NewReader(body))
		if err != nil {
			t.Error(err)
			second <- 0
			return
		}
		_ = res.Body.Close()
		second <- res.StatusCode
	}()
	select {
	case code := <-second:
		if code != http.StatusConflict {
			t.Errorf("second request: %d", code)
		}
	case <-ob.entered:
		t.Error("the second request reads the device while the first does")
	}
	close(ob.gate)
	if code := <-first; code != http.StatusOK {
		t.Errorf("first request: %d", code)
	}
	if code, out := postReportJSON(t, ts.URL+"/api/reports", body); code != http.StatusOK || out["id"] == "" {
		t.Errorf("after the first: %d %v", code, out)
	}
	if n := len(st.List(diagreport.KindDevice)); n != 2 {
		t.Errorf("%d reports", n)
	}
}
