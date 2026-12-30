// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-bridgeui Authors.

package diagreport

import (
	"context"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Defaults of [CaptureOptions].
const (
	DefaultRingSize        = 2000
	DefaultSubjectRingSize = 500
	DefaultMaxSubjects     = 64

	// The bounds by bytes: 1 KiB for each of the records the bounds by count
	// allow.
	DefaultRingBytes        = 2 << 20
	DefaultSubjectRingBytes = 512 << 10
)

// DefaultSubjectKeys are the attribute keys a log record names its
// subject by, in the order they are tried.
var DefaultSubjectKeys = []string{"subject", "device", "ha_id", "haid", "sn", "serial", "site", "unit"}

// CaptureOptions configure a [Capture].
type CaptureOptions struct {
	// Redactor removes secrets from every record as it is captured; nil
	// removes only what the key rules and patterns catch.
	Redactor *Redactor
	// RingSize bounds the bridge-wide ring of recent records; zero means
	// [DefaultRingSize].
	RingSize int
	// RingBytes bounds what the bridge-wide ring holds in memory, about;
	// zero means [DefaultRingBytes]. The newest record always stays.
	RingBytes int
	// SubjectRingSize bounds each subject's ring; zero means
	// [DefaultSubjectRingSize].
	SubjectRingSize int
	// SubjectRingBytes bounds what each subject's ring holds in memory,
	// about; zero means [DefaultSubjectRingBytes]. The newest record always
	// stays.
	SubjectRingBytes int
	// MaxSubjects bounds how many subjects keep a ring; the least
	// recently logged subject's ring goes first. Zero means
	// [DefaultMaxSubjects].
	MaxSubjects int
	// SubjectKeys are the attribute keys a record names its subject by;
	// nil means [DefaultSubjectKeys].
	SubjectKeys []string
}

// Capture is a [slog.Handler] that keeps every record at debug level and
// above for the diagnostic reports, and forwards to the bridge's own
// handler only what that handler's level admits. A bridge builds its
// logger on it:
//
//	capture := diagreport.NewCapture(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: levelVar}), opts)
//	slog.SetDefault(slog.New(capture))
//
// The console keeps the bridge's level; a report gets the debug records of
// its operation. A record reaches an open [Recorder] when its context
// carries the recorder ([Recorder.Context]), when it names the
// recorder's subject by one of [CaptureOptions.SubjectKeys], or when the
// recorder is bridge-wide. Besides, the capture keeps the newest records
// bridge-wide and per subject, the history a report cut later
// ([Begin.History]) starts with.
//
// What the capture keeps is bounded: a message or an attribute value beyond
// 4 KiB is cut, marked with the length it had, and the attributes of a
// record beyond 64 KiB are left out, their number in "attrs_dropped". The
// wrapped handler gets every record unchanged.
type Capture struct {
	c      *captureCore
	inner  slog.Handler
	attrs  []Attr
	groups []string
}

type captureCore struct {
	red       *Redactor
	keys      []string
	ringMax   int
	ringBytes int
	subMax    int
	subBytes  int
	maxSubj   int

	mu       sync.Mutex
	ring     logBuffer
	subjects map[string]*subjectRing
	seq      uint64 // stamps a subject ring's last use
	open     map[*Recorder]struct{}
}

type subjectRing struct {
	used uint64
	log  logBuffer
}

// NewCapture wraps inner.
func NewCapture(inner slog.Handler, opts CaptureOptions) *Capture {
	c := &captureCore{
		red:       opts.Redactor,
		keys:      opts.SubjectKeys,
		ringMax:   opts.RingSize,
		ringBytes: opts.RingBytes,
		subMax:    opts.SubjectRingSize,
		subBytes:  opts.SubjectRingBytes,
		maxSubj:   opts.MaxSubjects,
		subjects:  map[string]*subjectRing{},
		open:      map[*Recorder]struct{}{},
	}
	if c.keys == nil {
		c.keys = DefaultSubjectKeys
	}
	if c.ringMax <= 0 {
		c.ringMax = DefaultRingSize
	}
	if c.ringBytes <= 0 {
		c.ringBytes = DefaultRingBytes
	}
	if c.subMax <= 0 {
		c.subMax = DefaultSubjectRingSize
	}
	if c.subBytes <= 0 {
		c.subBytes = DefaultSubjectRingBytes
	}
	if c.maxSubj <= 0 {
		c.maxSubj = DefaultMaxSubjects
	}
	return &Capture{c: c, inner: inner}
}

// Redactor is the capture's redactor.
func (h *Capture) Redactor() *Redactor { return h.c.red }

// Enabled admits every record at debug level and above, whatever the
// wrapped handler's level, and below that what the wrapped handler
// admits.
func (h *Capture) Enabled(ctx context.Context, l slog.Level) bool {
	return l >= slog.LevelDebug || h.inner.Enabled(ctx, l)
}

// Handle captures r and forwards it when the wrapped handler admits it.
func (h *Capture) Handle(ctx context.Context, r slog.Record) error {
	if r.Level >= slog.LevelDebug {
		h.capture(ctx, r)
	}
	if h.inner.Enabled(ctx, r.Level) {
		return h.inner.Handle(ctx, r)
	}
	return nil
}

// WithAttrs returns a handler whose records carry attrs.
func (h *Capture) WithAttrs(attrs []slog.Attr) slog.Handler {
	n := &Capture{c: h.c, inner: h.inner.WithAttrs(attrs), attrs: slices.Clone(h.attrs), groups: h.groups}
	prefix := strings.Join(h.groups, ".")
	for _, a := range attrs {
		n.attrs = flatten(n.attrs, prefix, a)
	}
	return n
}

// WithGroup returns a handler whose later attributes are in group name.
func (h *Capture) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	return &Capture{c: h.c, inner: h.inner.WithGroup(name), attrs: h.attrs, groups: append(slices.Clone(h.groups), name)}
}

// capture turns r into a [LogRecord], redacted and bounded, and hands it to the rings
// and the open recorders that want it.
func (h *Capture) capture(ctx context.Context, r slog.Record) {
	rec := LogRecord{Time: r.Time, Level: r.Level.String(), Message: r.Message, Attrs: slices.Clone(h.attrs)}
	if rec.Time.IsZero() {
		rec.Time = time.Now()
	}
	prefix := strings.Join(h.groups, ".")
	r.Attrs(func(a slog.Attr) bool {
		rec.Attrs = flatten(rec.Attrs, prefix, a)
		return true
	})
	red := h.c.red
	rec.Message = red.bounded(rec.Message, maxTextBytes)
	rec.Attrs = red.boundedAttrs(rec.Attrs)
	subject := h.c.subjectOf(rec.Attrs)
	var target *Recorder
	if ctx != nil {
		target, _ = ctx.Value(recorderKey{}).(*Recorder)
	}

	c := h.c
	c.mu.Lock()
	c.ring.add(rec, c.ringMax, c.ringBytes)
	if subject != "" {
		c.subjectRing(subject).log.add(rec, c.subMax, c.subBytes)
	}
	open := make([]*Recorder, 0, len(c.open))
	for o := range c.open {
		if o == target || o.global || (subject != "" && o.subject == subject) {
			open = append(open, o)
		}
	}
	c.mu.Unlock()
	for _, o := range open {
		o.addLog(rec)
	}
}

// subjectOf is the subject a record names, empty when none.
func (c *captureCore) subjectOf(attrs []Attr) string {
	for _, k := range c.keys {
		for _, a := range attrs {
			if lastKey(a.Key) == k && a.Value != "" {
				return a.Value
			}
		}
	}
	return ""
}

// subjectRing returns subject's ring, creating it and evicting the least
// recently used beyond the bound. c.mu is held.
func (c *captureCore) subjectRing(subject string) *subjectRing {
	c.seq++
	if s, ok := c.subjects[subject]; ok {
		s.used = c.seq
		return s
	}
	for len(c.subjects) >= c.maxSubj {
		oldest, least := "", c.seq
		for k, s := range c.subjects {
			if s.used < least {
				oldest, least = k, s.used
			}
		}
		delete(c.subjects, oldest)
	}
	s := &subjectRing{used: c.seq}
	c.subjects[subject] = s
	return s
}

// history returns the captured records since t: subject's, or the
// bridge-wide ones when subject is empty.
func (c *captureCore) history(subject string, since time.Time) []LogRecord {
	c.mu.Lock()
	defer c.mu.Unlock()
	src := c.ring.recs
	if subject != "" {
		s, ok := c.subjects[subject]
		if !ok {
			return nil
		}
		src = s.log.recs
	}
	// Records of concurrent goroutines arrive nearly, not strictly, in
	// time order: scan from the end.
	i := len(src)
	for i > 0 && !src[i-1].Time.Before(since) {
		i--
	}
	return slices.Clone(src[i:])
}

func (c *captureCore) register(r *Recorder) {
	c.mu.Lock()
	c.open[r] = struct{}{}
	c.mu.Unlock()
}

func (c *captureCore) unregister(r *Recorder) {
	c.mu.Lock()
	delete(c.open, r)
	c.mu.Unlock()
}

// Records returns the newest bridge-wide records, oldest first, at most
// limit (all when limit ≤ 0): for a bridge's own log view. They are the
// caller's, and without the secrets the redactor learned since.
func (h *Capture) Records(limit int) []LogRecord {
	h.c.mu.Lock()
	src := h.c.ring.recs
	if limit > 0 && len(src) > limit {
		src = src[len(src)-limit:]
	}
	recs := slices.Clone(src)
	h.c.mu.Unlock()
	red := h.c.red
	for i := range recs {
		r := &recs[i]
		r.Message = red.Text(r.Message)
		r.Attrs = red.Attrs(slices.Clone(r.Attrs)) // the ring's stay as they are
		for j := range r.Attrs {
			r.Attrs[j].Key = red.known(r.Attrs[j].Key)
		}
	}
	return recs
}

// flatten appends a, resolved, to dst; a group's attributes as
// "group.key".
func flatten(dst []Attr, prefix string, a slog.Attr) []Attr {
	a.Value = a.Value.Resolve()
	if a.Equal(slog.Attr{}) {
		return dst
	}
	key := a.Key
	if prefix != "" && key != "" {
		key = prefix + "." + key
	} else if key == "" {
		key = prefix
	}
	if a.Value.Kind() == slog.KindGroup {
		for _, g := range a.Value.Group() {
			dst = flatten(dst, key, g)
		}
		return dst
	}
	return append(dst, Attr{Key: key, Value: valueText(a.Value)})
}

// valueText is v's text. Bytes without a text of their own (a payload, but not
// a net.IP) are text, quoted when they are no UTF-8, rather than a list of
// numbers, in which nothing would be found.
func valueText(v slog.Value) string {
	if v.Kind() == slog.KindAny {
		switch v.Any().(type) {
		case fmt.Stringer, fmt.Formatter, error:
		default:
			if rv := reflect.ValueOf(v.Any()); rv.Kind() == reflect.Slice && rv.Type().Elem().Kind() == reflect.Uint8 {
				b := rv.Bytes()
				if !utf8.Valid(b) {
					return strconv.Quote(string(b))
				}
				return string(b)
			}
		}
	}
	return v.String()
}
