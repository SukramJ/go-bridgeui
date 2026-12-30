// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-bridgeui Authors.

package bridgeui

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"
)

// liveView is the combined payload the SSE stream pushes and that the
// /api/status endpoint mirrors: everything the dashboard needs to redraw
// in one round-trip.
type liveView struct {
	Health   Health   `json:"health"`
	Snapshot Snapshot `json:"snapshot"`
}

// health returns the backend's health with the server's share filled in:
// the uptime, and empty lists rather than null so the SPA can iterate them.
func (s *Server) health() Health {
	h := s.backend.Health()
	if !h.StartedAt.IsZero() {
		h.UptimeSeconds = int64(time.Since(h.StartedAt).Seconds())
	}
	if h.Tiles == nil {
		h.Tiles = []Tile{}
	}
	if h.Problems == nil {
		h.Problems = []Problem{}
	}
	return h
}

// snapshot returns the backend's snapshot with empty lists rather than null.
func (s *Server) snapshot() Snapshot {
	snap := s.backend.Snapshot()
	if snap.Devices == nil {
		snap.Devices = []Device{}
	}
	for i := range snap.Devices {
		d := &snap.Devices[i]
		if d.Entries == nil {
			d.Entries = []Entry{}
		}
		for j := range d.Tables {
			if d.Tables[j].Columns == nil {
				d.Tables[j].Columns = []Column{}
			}
			if d.Tables[j].Rows == nil {
				d.Tables[j].Rows = []Row{}
			}
			for k := range d.Tables[j].Rows {
				if d.Tables[j].Rows[k].Cells == nil {
					d.Tables[j].Rows[k].Cells = []any{}
				}
			}
		}
	}
	return snap
}

func (s *Server) liveView() liveView {
	return liveView{Health: s.health(), Snapshot: s.snapshot()}
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	h := s.health()
	status := http.StatusOK
	if s.cfg.HealthProbe && h.Status != "ok" {
		status = http.StatusServiceUnavailable
	}
	s.writeJSON(w, status, h)
}

func (s *Server) handleStatus(w http.ResponseWriter, _ *http.Request) {
	s.writeJSON(w, http.StatusOK, s.liveView())
}

func (s *Server) handleSnapshot(w http.ResponseWriter, _ *http.Request) {
	s.writeJSON(w, http.StatusOK, s.snapshot())
}

func (s *Server) handleItems(w http.ResponseWriter, _ *http.Request) {
	items := s.backend.Items()
	if items == nil {
		items = []Item{}
	}
	s.writeJSON(w, http.StatusOK, items)
}

func (s *Server) handleConfig(w http.ResponseWriter, _ *http.Request) {
	tiles := s.backend.Config()
	if tiles == nil {
		tiles = []Tile{}
	}
	s.writeJSON(w, http.StatusOK, tiles)
}

// uiView is the GET /api/ui payload: what the SPA needs before anything
// else — the language and the page layout.
type uiView struct {
	Language string `json:"language"`
	Layout   Layout `json:"layout"`
}

func (s *Server) handleUI(w http.ResponseWriter, _ *http.Request) {
	layout := s.cfg.Layout
	if layout.Sections == nil {
		layout.Sections = []Section{}
	}
	s.writeJSON(w, http.StatusOK, uiView{Language: language(s.cfg.Language), Layout: layout})
}

// writeRequest is the body of POST /api/write: the device ([Device.ID]),
// the item key ([Item.Key]) and the value. Value is decoded as a raw JSON
// value so the client may send a number, string or bool — all get
// normalised to the plain payload an MQTT `set` would carry; no value,
// null, a list and an object are refused. A
// single-device bridge may leave the device out.
type writeRequest struct {
	Device string `json:"device"`
	Key    string `json:"key"`
	Value  any    `json:"value"`
}

func (s *Server) handleWrite(w http.ResponseWriter, r *http.Request) {
	var req writeRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		s.writeError(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
		return
	}
	if req.Key == "" {
		s.writeError(w, http.StatusBadRequest, "missing 'key'")
		return
	}
	value, ok := normaliseValue(req.Value)
	if !ok {
		s.writeError(w, http.StatusBadRequest, "'value' must be a string, a number or a boolean")
		return
	}

	err := s.backend.Write(r.Context(), req.Device, req.Key, value)
	switch {
	case err == nil:
		s.log.Info("web.write_ok",
			slog.String("device", req.Device), slog.String("key", req.Key), slog.String("value", value))
		s.writeJSON(w, http.StatusOK, map[string]any{
			"ok": true, "device": req.Device, "key": req.Key, "value": value,
		})
	case errors.Is(err, ErrUnknownDevice):
		s.writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, ErrNotWritable),
		errors.Is(err, ErrInvalidValue):
		s.writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, ErrNotReady):
		s.writeError(w, http.StatusServiceUnavailable, err.Error())
	default:
		// Transport failures — the device is known but the write did not
		// go through. The raw error can contain internal details (hosts,
		// addresses, protocol state), so only a generic message goes to
		// the client; the detail is logged here.
		s.log.Warn("web.write_failed",
			slog.String("device", req.Device), slog.String("key", req.Key), slog.String("err", err.Error()))
		s.writeError(w, http.StatusBadGateway, "write failed")
	}
}

// sseWriteTimeout bounds each SSE frame write. The server deliberately
// has no WriteTimeout (SSE responses are long-lived), so without a
// per-write deadline a client that keeps the TCP connection open but
// stops reading (zero receive window) fills the kernel send buffer and
// blocks the handler in Write/Flush forever — leaking the goroutine,
// the connection and the Changes subscription. A var, not a const, so
// tests can shorten it.
var sseWriteTimeout = 15 * time.Second

// maxStreams bounds the event streams that are open at the same time: each
// one renders the whole state on every change. It is far above what the open
// pages of a home need, because a client that vanished holds its stream until
// the connection times out. The page tries again after a refusal.
const maxStreams = 64

// handleEvents streams Server-Sent Events. It pushes a full liveView on
// connect, then on every change notification, plus a periodic tick so
// the uptime counter advances and the connection stays warm through
// idle proxies.
func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	if _, ok := w.(http.Flusher); !ok {
		s.writeError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	defer s.streams.Add(-1)
	if s.streams.Add(1) > maxStreams {
		s.writeError(w, http.StatusServiceUnavailable, "too many open event streams")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no") // disable proxy buffering (nginx)

	changes, cancel := s.backend.Changes()
	defer cancel()

	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()

	rc := http.NewResponseController(w)
	send := func() bool {
		payload, err := json.Marshal(s.liveView())
		if err != nil {
			return false
		}
		// Refresh the write deadline per frame (best-effort — not every
		// ResponseWriter supports it): a stalled client then errors the
		// blocked write instead of pinning this goroutine, its connection
		// and the Changes subscription until process exit.
		_ = rc.SetWriteDeadline(time.Now().Add(sseWriteTimeout))
		if _, err := fmt.Fprintf(w, "event: update\ndata: %s\n\n", payload); err != nil {
			return false
		}
		if err := rc.Flush(); err != nil {
			return false
		}
		return true
	}

	if !send() {
		return
	}
	for {
		select {
		case <-r.Context().Done():
			return
		case <-changes:
			if !send() {
				return
			}
		case <-ticker.C:
			if !send() {
				return
			}
		}
	}
}

// normaliseValue renders a decoded JSON value to the plain payload an MQTT
// `set` carries. json.Number-free: encoding/json gives us
// float64 for numbers, so format those without a trailing ".000000". ok is
// false for what is no plain value: null or a missing value, which is not an
// empty string, a list and an object.
func normaliseValue(v any) (value string, ok bool) {
	switch x := v.(type) {
	case string:
		return x, true
	case float64:
		// Integers commonly arrive as float64 (e.g. 3000) — render them
		// without a decimal point so the int parse branch wins downstream.
		if x == float64(int64(x)) {
			return fmt.Sprintf("%d", int64(x)), true
		}
		return fmt.Sprintf("%g", x), true
	case bool:
		if x {
			return "1", true
		}
		return "0", true
	default:
		return "", false
	}
}

// writeJSON encodes v as the response body with the given status. The
// status is already committed via WriteHeader by the time Encode runs, so
// an encode failure (a disconnected client, or the write deadline from
// [Server.withWriteDeadline] expiring) can no longer be turned into an
// error response — it is logged instead of being silently discarded.
func (s *Server) writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		s.log.Warn("web.response_encode_failed",
			slog.Int("status", status), slog.String("err", err.Error()))
	}
}

// writePlainError sends the JSON error envelope without a server at hand,
// for the guards that also stand alone ([SameOrigin]).
func writePlainError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// writeError sends a small JSON error envelope.
func (s *Server) writeError(w http.ResponseWriter, status int, msg string) {
	s.writeJSON(w, status, map[string]string{"error": msg})
}
