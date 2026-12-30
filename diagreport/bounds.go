// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-bridgeui Authors.

package diagreport

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// The bounds of one captured record. They are chosen, not measured: ample
// for a line a person reads, small enough that a full ring of the longest
// records does not matter to a bridge's host.
const (
	// maxTextBytes bounds a message and an attribute value, without the mark
	// that says it was cut.
	maxTextBytes = 4 << 10
	// maxKeyBytes bounds an attribute key.
	maxKeyBytes = 256
	// maxRecordBytes bounds a record: the attributes after the one that
	// passes it are left out.
	maxRecordBytes = 64 << 10
	// maxWordBytes is how far a cut moves back so as not to split a word: a
	// host name has at most 255 bytes (RFC 1035, section 2.3.4).
	maxWordBytes = 256
)

// droppedAttrsKey is the attribute that says how many a record left out.
const droppedAttrsKey = "attrs_dropped"

// cutUserInfoPattern is a URL's user info without the "@" that ends it, which
// the pattern of [Redactor.Text] needs and a cut may have taken. The other
// patterns find the start of a secret as well.
var cutUserInfoPattern = regexp.MustCompile(`(?i)(\b[a-z][a-z0-9+.-]*://)[^/\s:@]+:[^/\s@]*$`)

// bounded is Text(s) as valid UTF-8, cut after at most limit bytes and then
// marked with the length s had. The patterns see no more than those bytes
// (and the longest secret), whatever the length of s. A secret r knows that
// lies across the cut is replaced as a whole.
func (r *Redactor) bounded(s string, limit int) string {
	total, cut := len(s), len(s) > limit
	if cut {
		end, secret := r.cutPoint(s, limit)
		s = r.Text(s[:end])
		s = cutUserInfoPattern.ReplaceAllString(s, "$1"+Redacted)
		if secret {
			s += Redacted
		}
	} else {
		s = r.Text(s)
	}
	s = strings.ToValidUTF8(s, "\uFFFD")
	// Both replacements may be longer than what they replace. Nothing secret
	// is left in s now, so this cut needs no care.
	if len(s) > limit {
		s, cut = s[:runeStart(s, limit)], true
	}
	if !cut {
		// A copy: s may be a small part of a large text, which it would keep
		// in memory.
		return strings.Clone(s)
	}
	return fmt.Sprintf("%s… [cut, %d bytes in all]", s, total)
}

// cutPoint is where to cut s, which is longer than limit: at limit, before
// it when that would split a rune or a word, and at the start of a secret
// that lies across that point, which it reports.
func (r *Redactor) cutPoint(s string, limit int) (end int, secret bool) {
	end = runeStart(s, limit)
	if isWordByte(s[end]) {
		for i := end; i > 0 && end-i <= maxWordBytes; i-- {
			if !isWordByte(s[i-1]) {
				end = i
				break
			}
		}
	}
	find := r.finder()
	if find == nil {
		return end, false
	}
	// A secret that starts before end is whole in this window, so the matches
	// before end are those of the whole text.
	limit = end
	find.each(s[:min(len(s), end+find.longest)], func(lo, hi int, _ string) bool {
		if lo < limit && hi > limit {
			end, secret = lo, true
		}
		return hi < limit
	})
	return end, secret
}

// runeStart is the largest index up to i that does not split a rune of s.
func runeStart(s string, i int) int {
	for n := i; n > 0 && i-n < utf8.UTFMax; n-- {
		if utf8.RuneStart(s[n]) {
			return n
		}
	}
	return i // no UTF-8
}

// isWordByte reports a byte a host name, an address, a serial or a word may
// have.
func isWordByte(b byte) bool {
	return isAlnum(b) || b >= utf8.RuneSelf || strings.IndexByte("._:%@+-", b) >= 0
}

func isAlnum(b byte) bool {
	return '0' <= b && b <= '9' || 'a' <= b && b <= 'z' || 'A' <= b && b <= 'Z'
}

// boundedAttrs is as, redacted, each key and value bounded and all together
// within [maxRecordBytes]; as stays as it is.
func (r *Redactor) boundedAttrs(as []Attr) []Attr {
	if len(as) == 0 {
		return nil
	}
	out := make([]Attr, 0, min(len(as), 32))
	size := 0
	for i, a := range as {
		if size > maxRecordBytes {
			return append(out, Attr{Key: droppedAttrsKey, Value: strconv.Itoa(len(as) - i)})
		}
		if r.SecretKey(a.Key) {
			a.Value = Redacted
		} else {
			a.Value = r.bounded(a.Value, maxTextBytes)
		}
		if len(a.Key) > maxKeyBytes {
			a.Key = r.bounded(a.Key, maxKeyBytes)
		}
		size += len(a.Key) + len(a.Value)
		out = append(out, a)
	}
	return out
}

// boundTexts cuts what rep's steps and its error quote, a refused payload
// for example, and the subject, which a request may have named, as the log is
// cut.
func (r *Redactor) boundTexts(rep *Report) {
	rep.Subject, rep.Model = r.bounded(rep.Subject, maxTextBytes), r.bounded(rep.Model, maxTextBytes)
	for i := range rep.Identifiers {
		rep.Identifiers[i].Value = r.bounded(rep.Identifiers[i].Value, maxTextBytes)
	}
	rep.Error = r.bounded(rep.Error, maxTextBytes)
	for i := range rep.Steps {
		s := &rep.Steps[i]
		s.Attrs = r.boundedAttrs(s.Attrs)
		if s.Error != nil {
			s.Error.Message = r.bounded(s.Error.Message, maxTextBytes)
		}
	}
}

// logBuffer keeps the newest records, bounded by count and by bytes.
type logBuffer struct {
	recs  []LogRecord
	bytes int
}

// add appends rec and drops the oldest records beyond the bounds, but never
// rec itself. It returns how many it dropped.
func (b *logBuffer) add(rec LogRecord, maxLen, maxBytes int) int {
	b.recs = append(b.recs, rec)
	b.bytes += recordBytes(rec)
	n := 0
	for n < len(b.recs)-1 && (len(b.recs)-n > maxLen || b.bytes > maxBytes) {
		b.bytes -= recordBytes(b.recs[n])
		n++
	}
	// Re-slicing keeps the backing array until the next growth: clear what
	// it still refers to.
	clear(b.recs[:n])
	b.recs = b.recs[n:]
	return n
}

// recordBytes is what r holds in memory on a 64-bit host: its texts, and the
// structs around them.
func recordBytes(r LogRecord) int {
	const (
		recordSize = 24 + 16 + 16 + 24 // time, two strings, a slice
		attrSize   = 16 + 16           // two strings
	)
	n := recordSize + len(r.Message) + cap(r.Attrs)*attrSize
	for _, a := range r.Attrs {
		n += len(a.Key) + len(a.Value)
	}
	return n
}
