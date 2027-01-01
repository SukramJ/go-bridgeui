// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-bridgeui Authors.

package bridgeui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"

	"github.com/SukramJ/go-bridgeui/diagreport"
)

// Onboarding is what a bridge offers to integrate a new or partly
// supported device; [Options.Onboarding] nil hides the device actions of
// the diagnostics page. Both methods class an unknown device with
// [ErrUnknownDevice].
type Onboarding interface {
	// DeviceProfile reads device's profile: its model, whether the bridge
	// curates the model, and every capability with its current value and
	// coverage. ctx carries the report's recorder and ends after two minutes;
	// the report does not wait longer for it.
	DeviceProfile(ctx context.Context, device string) (model string, profile diagreport.DeviceProfile, err error)
	// Watch feeds device's changes into a learn recording; see
	// [diagreport.Watch].
	Watch(ctx context.Context, device string, rec *diagreport.Recorder) (baseline []diagreport.Attr, interval time.Duration, stop func(), err error)
}

// reportsView is GET /api/reports.
type reportsView struct {
	Repository string                       `json:"repository,omitempty"`
	Onboarding bool                         `json:"onboarding"`
	Reports    []diagreport.Summary         `json:"reports"`
	Recordings []diagreport.ActiveRecording `json:"recordings"`
}

// reportView is GET /api/reports/{id}: the full report, and the issue text
// and URL prepared, so the page can copy the text in the click.
type reportView struct {
	Report      *diagreport.Report `json:"report"`
	Issue       string             `json:"issue"`
	IssueURL    string             `json:"issue_url,omitempty"`
	IssueInline bool               `json:"issue_inline"`
}

type reportRequest struct {
	Kind   diagreport.Kind `json:"kind"`
	Device string          `json:"device"`
}

type markRequest struct {
	Text string `json:"text"`
	Note string `json:"note"`
}

// reportRoutes registers the diagnostic-report routes.
func (s *Server) reportRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/reports", s.handleReports)
	mux.HandleFunc("GET /api/reports/{id}", s.handleReport)
	mux.HandleFunc("GET /api/reports/{id}/{file}", s.handleReportFile)
	mux.Handle("POST /api/reports", s.requireSameOriginJSON(http.HandlerFunc(s.handleReportCreate)))
	mux.Handle("POST /api/recordings", s.requireSameOriginJSON(http.HandlerFunc(s.handleRecordingStart)))
	mux.Handle("POST /api/recordings/{id}/mark", s.requireSameOriginJSON(http.HandlerFunc(s.handleRecordingMark)))
	mux.Handle("POST /api/recordings/{id}/stop", s.requireSameOriginJSON(http.HandlerFunc(s.handleRecordingStop)))
}

func (s *Server) handleReports(w http.ResponseWriter, _ *http.Request) {
	st := s.cfg.Reports
	s.writeJSON(w, http.StatusOK, reportsView{
		Repository: st.Bridge().Repository,
		Onboarding: s.cfg.Onboarding != nil,
		Reports:    st.List(""),
		Recordings: st.Recordings(),
	})
}

func (s *Server) report(w http.ResponseWriter, id string) *diagreport.Report {
	r, err := s.cfg.Reports.Get(id)
	if errors.Is(err, diagreport.ErrNotFound) {
		s.writeError(w, http.StatusNotFound, "no such report")
		return nil
	}
	if err != nil {
		s.log.Warn("web.report_read_failed", slog.String("id", id), slog.String("err", err.Error()))
		s.writeError(w, http.StatusInternalServerError, "report unreadable")
		return nil
	}
	return r
}

func (s *Server) handleReport(w http.ResponseWriter, r *http.Request) {
	rep := s.report(w, r.PathValue("id"))
	if rep == nil {
		return
	}
	v := reportView{Report: rep, Issue: rep.Issue()}
	if to := s.cfg.Reports.Bridge(); to.Repository != "" {
		v.IssueURL, v.IssueInline = rep.IssueURL(to)
	}
	s.writeJSON(w, http.StatusOK, v)
}

// handleReportFile serves a report as a download: full.json, public.json
// or public.md.
func (s *Server) handleReportFile(w http.ResponseWriter, r *http.Request) {
	file := r.PathValue("file")
	if file != "full.json" && file != "public.json" && file != "public.md" {
		s.writeError(w, http.StatusNotFound, "no such file")
		return
	}
	rep := s.report(w, r.PathValue("id"))
	if rep == nil {
		return
	}
	var body []byte
	ctype := "application/json; charset=utf-8"
	switch file {
	case "full.json":
		body, _ = rep.JSON(diagreport.Full)
	case "public.json":
		body, _ = rep.JSON(diagreport.Public)
	default:
		body, ctype = []byte(rep.Markdown(diagreport.Public)), "text/markdown; charset=utf-8"
	}
	// The id is validated by the store: lower-case letters, hex digits
	// and one hyphen; file is one of three names.
	name := rep.ID + "-" + file
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Cache-Control", "no-store")
	// An attachment of a fixed JSON or Markdown type, with nosniff from
	// the security headers: the browser saves it, it renders nothing.
	_, _ = w.Write(body) //nolint:gosec // G705: see above
}

func (s *Server) decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(v); err != nil {
		s.writeError(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
		return false
	}
	return true
}

// DeviceReport cuts and keeps a `device` report: device's profile as ob
// reads it, triggered by trigger ("request" from the dashboard, "mqtt" from
// `maintenance/set/report`). The report is kept whatever the outcome; err is
// ob's, so [ErrUnknownDevice] tells a device the bridge does not know. A panic
// in ob is an error as well, with the stack in the report.
func DeviceReport(ctx context.Context, store *diagreport.Store, ob Onboarding, device, trigger string) (*diagreport.Report, error) {
	rec := store.Begin(diagreport.KindDevice, diagreport.Begin{Subject: device, Trigger: trigger, KeepLog: true})
	rec.Identify("device", device)
	model, profile, err := limitedProfile(rec.Context(ctx), ob, device, rec)
	rec.SetModel(model)
	if err == nil {
		rec.SetDevice(profile)
	}
	return rec.Finish(err), err
}

// maxStackBytes bounds the stack a report shows of a panic: the callers next
// to it.
const maxStackBytes = 8 << 10

// profileLimit bounds reading one device, and profileGrace how long a bridge
// that ignores the end of its context is waited for. Vars, not consts, so tests
// can shorten them.
var (
	profileLimit = 2 * time.Minute
	profileGrace = 5 * time.Second
)

// limitedProfile is deviceProfile within profileLimit: a device that never
// answers would otherwise refuse every further report until a restart.
func limitedProfile(ctx context.Context, ob Onboarding, device string, rec *diagreport.Recorder) (string, diagreport.DeviceProfile, error) {
	ctx, cancel := context.WithTimeout(ctx, profileLimit)
	defer cancel()
	type answer struct {
		model   string
		profile diagreport.DeviceProfile
		err     error
	}
	done := make(chan answer, 1)
	go func() {
		var a answer
		a.model, a.profile, a.err = deviceProfile(ctx, ob, device, rec)
		done <- a
	}()
	select {
	case a := <-done:
		return a.model, a.profile, a.err
	case <-ctx.Done():
	}
	select {
	case a := <-done:
		return a.model, a.profile, a.err
	case <-time.After(profileGrace):
		return "", diagreport.DeviceProfile{}, fmt.Errorf("reading the device did not end: %w", ctx.Err())
	}
}

// deviceProfile is ob.DeviceProfile with a panic turned into an error: a bug in
// reading one device then costs its report and not the process.
func deviceProfile(ctx context.Context, ob Onboarding, device string, rec *diagreport.Recorder) (model string, profile diagreport.DeviceProfile, err error) {
	defer func() {
		if p := recover(); p != nil {
			stack := debug.Stack()
			rec.Section(diagreport.Section{Source: "bridge", Title: "Stack", Text: string(stack[:min(len(stack), maxStackBytes)])})
			err = fmt.Errorf("panic: %v", p)
		}
	}()
	return ob.DeviceProfile(ctx, device)
}

// DeviceReports cuts device reports on a request from outside the
// dashboard — a bridge's `<name>/maintenance/set/report` — in the
// background and one at a time, so a burst of requests on the broker
// reads a device once rather than once per message.
type DeviceReports struct {
	// Store keeps the reports. Required.
	Store *diagreport.Store
	// Onboarding reads the profiles. Required.
	Onboarding Onboarding
	// Logger says what was dropped or refused; nil means slog.Default().
	Logger *slog.Logger

	busy atomic.Bool
	wg   sync.WaitGroup
}

// Request starts a device report for device under ctx, the bridge's own
// lifetime rather than the request's, with the trigger "mqtt". It returns
// false, and cuts nothing, while another one runs. An unknown device is
// logged at warn; its report is kept like any other.
func (d *DeviceReports) Request(ctx context.Context, device string) bool {
	log := d.Logger
	if log == nil {
		log = slog.Default()
	}
	if !d.busy.CompareAndSwap(false, true) {
		log.Warn("bridgeui.report_busy", slog.String("device", device))
		return false
	}
	d.wg.Go(func() {
		defer d.busy.Store(false)
		rep, err := DeviceReport(ctx, d.Store, d.Onboarding, device, "mqtt")
		switch {
		case errors.Is(err, ErrUnknownDevice):
			log.Warn("bridgeui.report_unknown_device", slog.String("device", device))
		case err != nil:
			log.Warn("bridgeui.report_failed", slog.String("device", device), slog.String("id", rep.ID), slog.String("err", err.Error()))
		default:
			log.Info("bridgeui.report", slog.String("device", device), slog.String("id", rep.ID))
		}
	})
	return true
}

// Wait waits for the report under way, if any.
func (d *DeviceReports) Wait() { d.wg.Wait() }

// handleReportCreate cuts a report on request: a device profile, one at a
// time.
func (s *Server) handleReportCreate(w http.ResponseWriter, r *http.Request) {
	var req reportRequest
	if !s.decode(w, r, &req) {
		return
	}
	if req.Kind != diagreport.KindDevice {
		s.writeError(w, http.StatusBadRequest, "only kind \"device\" is cut on request")
		return
	}
	if s.cfg.Onboarding == nil {
		s.writeError(w, http.StatusNotFound, "the bridge offers no device profiles")
		return
	}
	if !s.reportBusy.CompareAndSwap(false, true) {
		s.writeError(w, http.StatusConflict, "a device report is being created already, try again in a moment")
		return
	}
	defer s.reportBusy.Store(false)
	ctx, cancel := s.forBridge(w, r)
	defer cancel()
	rep, err := DeviceReport(ctx, s.cfg.Reports, s.cfg.Onboarding, req.Device, "request") //nolint:contextcheck // forBridge derives it from the request, without its end
	if errors.Is(err, ErrUnknownDevice) {
		s.writeError(w, http.StatusNotFound, err.Error())
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]string{"id": rep.ID})
}

func (s *Server) handleRecordingStart(w http.ResponseWriter, r *http.Request) {
	var req reportRequest
	if !s.decode(w, r, &req) {
		return
	}
	if s.cfg.Onboarding == nil {
		s.writeError(w, http.StatusNotFound, "the bridge offers no recordings")
		return
	}
	ob := s.cfg.Onboarding
	ctx, cancel := s.forBridge(w, r)
	defer cancel()
	id, err := s.cfg.Reports.StartRecording(ctx, diagreport.Begin{Subject: req.Device}, 0, //nolint:contextcheck // forBridge derives it from the request, without its end
		func(ctx context.Context, rec *diagreport.Recorder) ([]diagreport.Attr, time.Duration, func(), error) {
			return ob.Watch(ctx, req.Device, rec)
		})
	switch {
	case err == nil:
		s.writeJSON(w, http.StatusOK, map[string]string{"id": id})
	case errors.Is(err, ErrUnknownDevice):
		s.writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, diagreport.ErrTooManyRecordings):
		s.writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, ErrNotReady):
		s.writeError(w, http.StatusServiceUnavailable, err.Error())
	default:
		s.log.Warn("web.recording_failed", slog.String("device", req.Device), slog.String("err", err.Error()))
		s.writeError(w, http.StatusBadGateway, "recording failed")
	}
}

func (s *Server) handleRecordingMark(w http.ResponseWriter, r *http.Request) {
	var req markRequest
	if !s.decode(w, r, &req) {
		return
	}
	if req.Text == "" {
		s.writeError(w, http.StatusBadRequest, "missing 'text'")
		return
	}
	if err := s.cfg.Reports.MarkRecording(r.PathValue("id"), req.Text, req.Note); err != nil {
		s.writeError(w, http.StatusNotFound, err.Error())
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleRecordingStop(w http.ResponseWriter, r *http.Request) {
	_, cancel := s.forBridge(w, r)
	defer cancel()
	rep, err := s.cfg.Reports.StopRecording(r.PathValue("id"), "user")
	if err != nil {
		s.writeError(w, http.StatusNotFound, err.Error())
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]string{"id": rep.ID})
}
