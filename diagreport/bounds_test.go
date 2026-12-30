// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-bridgeui Authors.

package diagreport

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// textBytes is what the texts of recs hold.
func textBytes(recs []LogRecord) int {
	n := 0
	for _, r := range recs {
		n += len(r.Message)
		for _, a := range r.Attrs {
			n += len(a.Key) + len(a.Value)
		}
	}
	return n
}

// A long message and a long attribute value are kept cut and marked, and the
// wrapped handler gets them whole.
func TestCaptureCutsLongTexts(t *testing.T) {
	var console bytes.Buffer
	c := NewCapture(slog.NewJSONHandler(&console, nil), CaptureOptions{})
	log := slog.New(c)
	long := strings.Repeat("ä", 128<<10) // 256 KiB
	for range 100 {
		console.Reset()
		log.Info("m"+long, "payload", long, slog.Group("g", "raw", []string{long}), "n", 7)
	}
	recs := c.Records(0)
	if len(recs) != 100 {
		t.Fatalf("%d records, want 100", len(recs))
	}
	if got := textBytes(recs); got > 100*3*(4<<10+100) {
		t.Errorf("100 records hold %d bytes", got)
	}
	r := recs[99]
	for _, s := range []string{r.Message, r.Attrs[0].Value, r.Attrs[1].Value} {
		if !utf8.ValidString(s) || !strings.Contains(s, "[cut, 26214") {
			t.Errorf("cut text is not valid or not marked: …%q", s[max(0, len(s)-60):])
		}
	}
	if r.Attrs[2] != (Attr{Key: "n", Value: "7"}) {
		t.Errorf("short attribute changed: %+v", r.Attrs[2])
	}
	if got := strings.Count(console.String(), long); got != 3 {
		t.Errorf("the wrapped handler got %d of 3 long texts whole", got)
	}
}

// However a secret lies across the cut, nothing of it stays: a registered
// one, and one that only its surroundings give away.
func TestCutLeavesNoPartOfASecret(t *testing.T) {
	const secret = "Zq7#Wx9!Kj4$Vb2%Tn6&" // shares no character with the filler
	filler := strings.Repeat("-", 5000)
	for _, tc := range []struct{ name, before, after string }{
		{"registered", "", ""},
		{"registered in a long word", "ooo", "ooo"},
	} {
		c := NewCapture(slog.DiscardHandler, CaptureOptions{Redactor: NewRedactor(secret, secret[:8])})
		log := slog.New(c)
		for at := 4096 - len(secret) - 8; at < 4096+8; at++ {
			log.Info(filler[:at]+tc.before+secret+tc.after+filler, "v", filler[:at]+tc.before+secret+tc.after+filler)
		}
		for _, r := range c.Records(0) {
			for _, s := range []string{r.Message, r.Attrs[0].Value} {
				body, _, marked := strings.Cut(s, "… [cut")
				if !marked {
					t.Fatalf("%s: not cut", tc.name)
				}
				body = strings.ReplaceAll(body, Redacted, "")
				if strings.ContainsAny(body, secret) {
					t.Errorf("%s: a part stays: …%q", tc.name, body[max(0, len(body)-40):])
				}
			}
		}
	}
	for _, tc := range []struct{ name, before string }{
		{"bearer", "Authorization: Bearer "},
		{"key", "password="},
		{"user info", "mqtt://bob:"},
	} {
		c := NewCapture(slog.DiscardHandler, CaptureOptions{})
		log := slog.New(c)
		pw := strings.Repeat("ZZZZ+", 80) // longer than a cut moves back
		for at := 4096 - len(pw) - len(tc.before) - 2; at < 4100; at += 3 {
			log.Info(filler[:at] + " " + tc.before + pw + "@broker:1883 " + filler)
		}
		for _, r := range c.Records(0) {
			if strings.Contains(r.Message, "Z") {
				t.Errorf("%s: a part stays: …%q", tc.name, r.Message[max(0, len(r.Message)-60):])
			}
		}
	}
}

// Bytes that are no UTF-8 do not get into a report, long text or short.
func TestCaptureKeepsValidUTF8(t *testing.T) {
	c := NewCapture(slog.DiscardHandler, CaptureOptions{})
	slog.New(c).Info("a\xffb", "v", strings.Repeat("x\xff", 4096))
	r := c.Records(1)[0]
	if r.Message != "a\uFFFDb" || !utf8.ValidString(r.Attrs[0].Value) || len(r.Attrs[0].Value) > 4200 {
		t.Errorf("message %q, value of %d bytes, valid %v", r.Message, len(r.Attrs[0].Value), utf8.ValidString(r.Attrs[0].Value))
	}
}

// The rings and an open recorder hold a bounded number of bytes, not only of
// records, and what they keep are the newest records.
func TestLogBuffersAreBoundedByBytes(t *testing.T) {
	c := NewCapture(slog.DiscardHandler, CaptureOptions{})
	s, err := Open(Options{Capture: c})
	if err != nil {
		t.Fatal(err)
	}
	rec := s.Begin(KindStartup, Begin{Global: true, KeepLog: true})
	log := slog.New(c)
	v := strings.Repeat("x", 4000)
	const n = 600 // below the rings' bound by count, bridge-wide
	for i := range n {
		log.Debug("m", "device", "d", "i", i, "a", v, "b", v, "c", v)
	}
	last := fmt.Sprint(n - 1)
	for _, tc := range []struct {
		name string
		recs []LogRecord
		max  int
	}{
		{"bridge-wide", c.Records(0), 2 << 20},
		{"subject", c.c.history("d", time.Time{}), 512 << 10},
		{"recorder", rec.r.Log, 4 << 20},
	} {
		if got := textBytes(tc.recs); got > tc.max || got < tc.max/2 {
			t.Errorf("%s holds %d bytes, want at most %d", tc.name, got, tc.max)
		}
		if l := tc.recs[len(tc.recs)-1]; l.Attrs[1].Value != last {
			t.Errorf("%s: newest record is %s, want %s", tc.name, l.Attrs[1].Value, last)
		}
	}
	kept := len(rec.r.Log)
	r := rec.Finish(nil)
	dropped := 0
	for _, tr := range r.Truncated {
		if tr.Part == "log" {
			dropped = tr.Dropped
		}
	}
	if dropped < n-kept || dropped+len(r.Log) != n {
		t.Errorf("%d records kept, %d named as dropped, of %d", len(r.Log), dropped, n)
	}
}

// A bridge sets the rings' bounds by bytes; the newest record stays even when
// it alone is beyond them.
func TestRingBytesOptions(t *testing.T) {
	c := NewCapture(slog.DiscardHandler, CaptureOptions{RingBytes: 3000, SubjectRingBytes: 100})
	log := slog.New(c)
	for i := range 9 {
		log.Info(strings.Repeat(fmt.Sprint(i), 1000), "device", "d")
	}
	ring, subject := c.Records(0), c.c.history("d", time.Time{})
	if len(ring) != 2 || ring[1].Message[0] != '8' || len(subject) != 1 || subject[0].Message[0] != '8' {
		t.Errorf("%d and %d records", len(ring), len(subject))
	}
}

// A record with very many attributes keeps the first and says how many it
// left out.
func TestCaptureBoundsARecord(t *testing.T) {
	c := NewCapture(slog.DiscardHandler, CaptureOptions{})
	const n = 200
	args := append(make([]any, 0, 2+2*n), "device", "d")
	for i := range n {
		args = append(args, fmt.Sprint("k", i), strings.Repeat("x", 4000))
	}
	slog.New(c).Info("m", args...)
	r := c.Records(1)[0]
	if got := textBytes([]LogRecord{r}); got > 70<<10 {
		t.Errorf("one record holds %d bytes", got)
	}
	last := r.Attrs[len(r.Attrs)-1]
	if last.Key != "attrs_dropped" || last.Value != fmt.Sprint(201-(len(r.Attrs)-1)) {
		t.Errorf("last attribute %+v of %d", last, len(r.Attrs))
	}
}

// What a refused command quotes in its step and its error is cut as well.
func TestFinishCutsStepTexts(t *testing.T) {
	f := newFixture(t, Options{})
	long := strings.Repeat("-", 4090) + mqttPassword + strings.Repeat("-", 1<<20)
	rec := f.store.Begin(KindCommand, Begin{Subject: "d"})
	st := rec.Step("set", Attr{Key: "payload", Value: long})
	err := errors.New("refused: " + long)
	st.End(err)
	r := rec.Finish(err)
	for name, s := range map[string]string{"attribute": r.Steps[0].Attrs[0].Value, "step error": r.Steps[0].Error.Message, "error": r.Error} {
		if len(s) > 4200 || !strings.HasSuffix(s, " bytes in all]") || strings.Contains(s, "mqtt-") {
			t.Errorf("%s: %d bytes, …%q", name, len(s), s[max(0, len(s)-60):])
		}
	}
}
