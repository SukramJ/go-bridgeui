// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-bridgeui Authors.

package diagreport

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"
)

// DefaultHeadRetry is how long [Heads] waits before it publishes a head
// again whose publish failed, unless a newer head arrives first.
const DefaultHeadRetry = 30 * time.Second

// Heads hands each kept report's head to a publisher that may block — a
// bridge's retained `<name>/maintenance/report` over MQTT — without holding
// up the operation that finished the report. It keeps the newest head only:
// a head that a newer one overtakes before it was published is never
// published, because the topic says what the last report was.
//
// Set [Heads.Offer] as [Options.OnReport] and run [Heads.Run]. Nothing is
// published at start: the topic is retained, and publishing the same head
// again on every restart would fire an automation that notifies on it.
type Heads struct {
	// Retry is the wait after a failed publish; zero means
	// [DefaultHeadRetry].
	Retry time.Duration
	// Logger says why a publish failed; nil means slog.Default().
	Logger *slog.Logger

	ch chan Summary
}

// NewHeads returns an empty forwarder.
func NewHeads() *Heads { return &Heads{ch: make(chan Summary, 1)} }

// Offer queues s, replacing a head not yet published. It never blocks.
func (h *Heads) Offer(s Summary) {
	for {
		select {
		case h.ch <- s:
			return
		default:
		}
		select {
		case <-h.ch:
		default:
		}
	}
}

// Run publishes the queued heads as JSON until ctx ends, and returns ctx's
// error. A failed publish is retried after [Heads.Retry] unless a newer head
// replaces it.
func (h *Heads) Run(ctx context.Context, publish func(ctx context.Context, body []byte) error) error {
	log := h.Logger
	if log == nil {
		log = slog.Default()
	}
	retry := h.Retry
	if retry <= 0 {
		retry = DefaultHeadRetry
	}
	var pending []byte
	var timer <-chan time.Time
	level := slog.LevelWarn // of the next failure; the repeats of one are noise
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case s := <-h.ch:
			b, err := json.Marshal(s)
			if err != nil {
				log.Warn("diagreport.head_marshal", "id", s.ID, "err", err)
				continue
			}
			pending = b
		case <-timer:
		}
		timer = nil
		if err := publish(ctx, pending); err != nil {
			log.Log(ctx, level, "diagreport.head_publish", "err", err)
			level = slog.LevelDebug
			timer = time.After(retry)
			continue
		}
		pending, level = nil, slog.LevelWarn
	}
}
