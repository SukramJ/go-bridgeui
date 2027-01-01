// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-bridgeui Authors.

package diagreport

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"
)

// Defaults of [Options].
const (
	DefaultKeep     = 20
	DefaultMaxBytes = 2 << 20
)

// ErrNotFound reports a report id the store does not hold.
var ErrNotFound = errors.New("diagreport: no such report")

// Options configure a [Store].
type Options struct {
	// Dir keeps the reports, one file each, so they survive a restart;
	// empty keeps them in memory only. It is created (0700) when missing,
	// also later: a directory that cannot be used costs a warning, and every
	// report tries it again.
	Dir string
	// Keep is how many reports of each kind are kept; zero means
	// [DefaultKeep]. Beyond it the oldest goes; of device reports and
	// recordings, a failed one goes before those that hold data, and a
	// report with a start in the future goes before the others. Reports that
	// wait in memory for a disk that refused them are bounded on their own.
	Keep int
	// MaxBytes caps one report's full JSON; zero means
	// [DefaultMaxBytes].
	MaxBytes int
	// Bridge names the software; Go version, OS and architecture are
	// filled in when empty.
	Bridge Bridge
	// Capture is the bridge's log capture; nil records no log.
	Capture *Capture
	// Redactor removes secrets; nil means the capture's.
	Redactor *Redactor
	// Catalog is the bridge's codes; they extend and may override
	// [CommonCatalog].
	Catalog Catalog
	// Classifiers are asked in order; the first that recognises a case
	// decides. The built-in rules come last.
	Classifiers []Classifier
	// Environment returns the bridge's surroundings for every report:
	// the sanitised configuration, the broker class.
	Environment func() []Attr
	// Describe adds a bridge's typed fields (HTTP status, vendor code,
	// Modbus exception) to a step's error; nil or a nil result keeps the
	// default (message and innermost type).
	Describe func(error) *StepError
	// OnReport, when set, is called with each kept report's head, after
	// it is kept: to signal the UI or publish the head over MQTT.
	OnReport func(Summary)
	// Logger logs the store's own problems; nil means slog.Default().
	Logger *slog.Logger
	// Now is the clock; nil means time.Now.
	Now func() time.Time
}

// Store records operations and keeps their reports.
type Store struct {
	opts     Options
	bridge   Bridge
	catalog  Catalog
	keepN    int
	maxBytes int
	log      *slog.Logger
	syncFile func(*os.File) error // (*os.File).Sync, replaced by tests

	keepMu sync.Mutex // one report is written at a time

	mu    sync.Mutex
	heads []Summary          // every kept report's head
	mem   map[string]*Report // the reports that have no file: all without Dir, else those the disk refused

	recMu sync.Mutex
	recs  map[string]*activeRecording // running learn recordings by id
	ends  map[string]chan struct{}    // recordings that are ending; closed when the report is kept
}

// Open returns a store, reading the reports kept in opts.Dir. It always
// returns a store and no error: with a directory it cannot use it logs a
// warning and keeps the reports in memory until the directory works.
func Open(opts Options) (*Store, error) {
	s := &Store{
		opts: opts, bridge: opts.Bridge, catalog: opts.Catalog.merged(),
		keepN: cmp.Or(opts.Keep, DefaultKeep), maxBytes: cmp.Or(opts.MaxBytes, DefaultMaxBytes),
		log: opts.Logger, mem: map[string]*Report{}, recs: map[string]*activeRecording{}, ends: map[string]chan struct{}{},
		syncFile: (*os.File).Sync,
	}
	if s.log == nil {
		s.log = slog.Default()
	}
	s.bridge.GoVersion = cmp.Or(s.bridge.GoVersion, runtime.Version())
	s.bridge.OS = cmp.Or(s.bridge.OS, runtime.GOOS)
	s.bridge.Arch = cmp.Or(s.bridge.Arch, runtime.GOARCH)
	if opts.Dir == "" {
		return s, nil
	}
	err := os.MkdirAll(opts.Dir, 0o700)
	var entries []os.DirEntry
	if err == nil {
		entries, err = os.ReadDir(opts.Dir)
	}
	if err != nil {
		s.log.Warn("diagreport.dir_unusable", "err", err, "note", "reports stay in memory until the directory works")
	}
	unreadable := map[string][]string{} // by kind
	for _, e := range entries {
		if tempName.MatchString(e.Name()) {
			// Left by a write that a crash or a power cut ended.
			if err := os.Remove(filepath.Join(opts.Dir, e.Name())); err != nil {
				s.log.Warn("diagreport.tidy_failed", "file", e.Name(), "err", err)
			}
			continue
		}
		id, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || !validID.MatchString(id) {
			continue
		}
		r, err := s.read(id)
		if err != nil {
			s.log.Warn("diagreport.unreadable", "file", e.Name(), "err", err)
			kind, _, _ := strings.Cut(id, "-")
			unreadable[kind] = append(unreadable[kind], e.Name())
			continue
		}
		s.heads = append(s.heads, r.Summary())
	}
	s.mu.Lock()
	s.sortAndPrune("")
	s.mu.Unlock()
	for _, names := range unreadable {
		s.pruneUnreadable(names)
	}
	return s, nil
}

// pruneUnreadable keeps the newest of the files names, one kind's that Open
// could not read, within the bound of the reports. They may be of a later
// version, which the user goes back to.
func (s *Store) pruneUnreadable(names []string) {
	written := make(map[string]time.Time, len(names))
	for _, n := range names {
		if fi, err := os.Stat(filepath.Join(s.opts.Dir, n)); err == nil {
			written[n] = fi.ModTime()
		}
	}
	slices.SortFunc(names, func(a, b string) int { return written[b].Compare(written[a]) })
	for _, n := range names[min(len(names), s.keepN):] {
		if err := os.Remove(filepath.Join(s.opts.Dir, n)); err != nil {
			s.log.Warn("diagreport.tidy_failed", "file", n, "err", err)
		}
	}
}

// tempPrefix starts the name of a report's file while it is written, and
// tempName is such a name as os.CreateTemp makes it.
const tempPrefix = ".report-"

var tempName = regexp.MustCompile(`^` + regexp.QuoteMeta(tempPrefix) + `\d+$`)

// validID is a report id as [newID] makes it.
var validID = regexp.MustCompile(`^[a-z]{1,16}-[0-9a-f]{16}$`)

// Bridge names the software the store records for.
func (s *Store) Bridge() Bridge { return s.bridge }

// Catalog is the store's catalog: the common codes and the bridge's.
func (s *Store) Catalog() Catalog { return s.catalog }

// List returns the kept reports' heads of kind, newest first; an empty
// kind lists every kind.
func (s *Store) List(kind Kind) []Summary {
	red := s.redactor()
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Summary, 0, len(s.heads))
	for i := range s.heads {
		if kind == "" || s.heads[i].Kind == kind {
			h := s.heads[i]
			h.Subject, h.Model, h.Trigger = red.known(h.Subject), red.known(h.Model), red.known(h.Trigger)
			out = append(out, h)
		}
	}
	return out
}

// Get returns the kept report id, full variant, without the secrets the
// redactor learned after the report was kept.
func (s *Store) Get(id string) (*Report, error) {
	if !validID.MatchString(id) {
		return nil, ErrNotFound
	}
	s.mu.Lock()
	known := slices.ContainsFunc(s.heads, func(h Summary) bool { return h.ID == id })
	r, inMemory := s.mem[id]
	s.mu.Unlock()
	if !known {
		return nil, ErrNotFound
	}
	if inMemory {
		r = r.clone()
	} else {
		var err error
		if r, err = s.read(id); err != nil {
			return nil, err
		}
	}
	s.redactor().report(r)
	r.names(s.redactor().known)
	return r, nil
}

func (s *Store) read(id string) (*Report, error) {
	// id matched validID: one file name, no path.
	b, err := os.ReadFile(filepath.Join(s.opts.Dir, id+".json")) //nolint:gosec // G304: see above
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("diagreport: %w", err)
	}
	var r Report
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, fmt.Errorf("diagreport: %s: %w", id, err)
	}
	if r.Schema != SchemaID || r.ID != id {
		return nil, fmt.Errorf("diagreport: %s: not a %s report", id, SchemaID)
	}
	return &r, nil
}

// keep stores a finished report and drops the oldest of its kind beyond
// the bound.
func (s *Store) keep(r *Report) {
	s.keepMu.Lock()
	onDisk := false
	if s.opts.Dir != "" {
		err := s.write(r)
		if err != nil {
			s.log.Warn("diagreport.write_failed", "id", r.ID, "err", err)
		}
		onDisk = err == nil
	}
	s.mu.Lock()
	if !onDisk {
		// Without a file the report lives in memory, so the report of a
		// failure is not lost to a full or read-only disk.
		s.mem[r.ID] = r
	}
	s.heads = append(s.heads, r.Summary())
	s.sortAndPrune(r.ID)
	s.mu.Unlock()
	if onDisk {
		s.writeWaiting(r.ID)
	}
	s.keepMu.Unlock()
	if s.opts.OnReport != nil {
		s.guarded("OnReport", func() { s.opts.OnReport(r.Summary()) })
	}
}

// writeWaiting writes the reports the disk refused before, now that it took
// the report newest. s.keepMu is held.
func (s *Store) writeWaiting(newest string) {
	s.mu.Lock()
	waiting := slices.Collect(maps.Values(s.mem))
	s.mu.Unlock()
	if len(waiting) == 0 {
		return
	}
	for _, r := range waiting {
		if err := s.write(r); err != nil {
			s.log.Warn("diagreport.write_failed", "id", r.ID, "err", err)
			break
		}
		s.mu.Lock()
		delete(s.mem, r.ID)
		s.mu.Unlock()
	}
	s.mu.Lock()
	s.sortAndPrune(newest)
	s.mu.Unlock()
}

// guarded calls fn, a func of the bridge. A panic in it is logged and costs
// what fn adds to a report, not the process.
func (s *Store) guarded(what string, fn func()) {
	defer func() {
		if p := recover(); p != nil {
			s.log.Error("diagreport.callback_panic", "callback", what, "panic", p, "stack", string(debug.Stack()))
		}
	}()
	fn()
}

// environment is [Options.Environment]'s answer, nil when it has none.
func (s *Store) environment() (env []Attr) {
	if s.opts.Environment != nil {
		s.guarded("Environment", func() { env = s.opts.Environment() })
	}
	return env
}

// write saves r atomically, readable by the owner only. When it returns
// without an error the report survives a power cut, as far as the file system
// keeps its word.
func (s *Store) write(r *Report) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(s.opts.Dir, tempPrefix+"*")
	if errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(s.opts.Dir, 0o700); err != nil {
			return err
		}
		f, err = os.CreateTemp(s.opts.Dir, tempPrefix+"*")
	}
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer func() { _ = os.Remove(tmp) }()
	if _, err := f.Write(b); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return err
	}
	if err := s.syncFile(f); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, filepath.Join(s.opts.Dir, r.ID+".json")); err != nil {
		return err
	}
	// The new name, before an older report is removed for it. Not every
	// system can sync a directory.
	if d, err := os.Open(s.opts.Dir); err == nil {
		_ = s.syncFile(d)
		_ = d.Close()
	}
	return nil
}

// sortAndPrune sorts the heads newest first and drops each kind's beyond
// the bound, files and reports in memory each on their own, so that a report
// that a restart loses costs no file. Of devices and recordings the failed
// ones go first, which hold no or little data, then those with a start in the
// future, made with a wrong clock, and then the oldest. The report with the id
// newest always stays, whatever its start says: somebody just asked for it.
// Without one (empty) the first in the list stays. s.mu is held.
func (s *Store) sortAndPrune(newest string) {
	slices.SortStableFunc(s.heads, func(a, b Summary) int {
		return cmp.Or(b.Start.Compare(a.Start), strings.Compare(a.ID, b.ID))
	})
	type group struct {
		kind  Kind
		inMem bool
	}
	groups := map[group][]string{} // ids, newest first
	failed, future := map[string]bool{}, map[string]bool{}
	now := s.now()
	for i := range s.heads {
		h := &s.heads[i]
		_, inMem := s.mem[h.ID]
		g := group{h.Kind, inMem}
		groups[g] = append(groups[g], h.ID)
		future[h.ID] = h.Start.After(now)
		failed[h.ID] = h.Outcome == OutcomeFailed && (h.Kind == KindDevice || h.Kind == KindRecording)
	}
	drop := map[string]bool{}
	for _, ids := range groups {
		excess := len(ids) - s.keepN
		if excess <= 0 {
			continue
		}
		last := slices.Clone(ids) // what goes first at the end
		i := max(slices.Index(last, newest), 0)
		last = slices.Delete(last, i, i+1)
		rank := func(id string) int {
			switch {
			case failed[id]:
				return 2
			case future[id]:
				return 1
			default:
				return 0
			}
		}
		slices.SortStableFunc(last, func(a, b string) int { return cmp.Compare(rank(a), rank(b)) })
		for _, id := range last[max(len(last)-excess, 0):] {
			drop[id] = true
		}
	}
	kept := s.heads[:0]
	for i := range s.heads {
		h := &s.heads[i]
		if !drop[h.ID] {
			kept = append(kept, *h)
			continue
		}
		if _, inMem := s.mem[h.ID]; inMem {
			delete(s.mem, h.ID)
		} else if s.opts.Dir != "" {
			if err := os.Remove(filepath.Join(s.opts.Dir, h.ID+".json")); err != nil && !errors.Is(err, os.ErrNotExist) {
				s.log.Warn("diagreport.prune_failed", "id", h.ID, "err", err)
			}
		}
	}
	s.heads = kept
}

func (s *Store) now() time.Time {
	if s.opts.Now != nil {
		return s.opts.Now()
	}
	return time.Now()
}

func (s *Store) capture() *Capture { return s.opts.Capture }

func (s *Store) redactor() *Redactor {
	if s.opts.Redactor != nil {
		return s.opts.Redactor
	}
	if s.opts.Capture != nil {
		return s.opts.Capture.c.red
	}
	return nil
}

func (s *Store) describe(err error) *StepError {
	if s.opts.Describe != nil {
		var e *StepError
		s.guarded("Describe", func() { e = s.opts.Describe(err) })
		if e != nil {
			if e.Message == "" {
				e.Message = err.Error()
			}
			return e
		}
	}
	return describeDefault(err)
}
