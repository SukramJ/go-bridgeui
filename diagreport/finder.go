// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-bridgeui Authors.

package diagreport

import (
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// finder finds a set of fixed texts in a text, leftmost first and there the
// longest. It takes any number of them, unlike an expression that has them
// as alternatives. A nil finder finds nothing.
type finder struct {
	fold    bool     // whatever the letter case
	vals    []string // sorted
	up      []int    // vals[up[i]] is the longest that vals[i] starts with, -1 when none
	first   [256]bool
	longest int
}

// newFinder returns a finder of the non-empty vals.
func newFinder(vals []string, fold bool) *finder {
	f := &finder{fold: fold, vals: make([]string, 0, len(vals))}
	for _, v := range vals {
		if v != "" {
			f.vals = append(f.vals, f.form(v))
		}
	}
	slices.Sort(f.vals)
	f.vals = slices.Compact(f.vals)
	f.up = make([]int, len(f.vals))
	for i, v := range f.vals {
		j := i - 1
		for j >= 0 && !strings.HasPrefix(v, f.vals[j]) {
			j = f.up[j]
		}
		f.up[i] = j
		f.first[v[0]] = true
		f.longest = max(f.longest, len(v))
	}
	return f
}

// form is s as f compares it, of the same length.
func (f *finder) form(s string) string {
	if !f.fold {
		return s
	}
	return lowerSameLength(s)
}

// at returns the index in vals of the longest one s, a form, starts with, -1
// when none.
func (f *finder) at(s string) int {
	if s == "" || !f.first[s[0]] {
		return -1
	}
	// Every text s starts with sorts up to s, and between it and s is only
	// what starts with it too: so it is the last one up to s or one that this
	// starts with.
	i := sort.Search(len(f.vals), func(i int) bool { return f.vals[i] > s }) - 1
	if i < 0 {
		return -1
	}
	v, n := f.vals[i], 0
	for n < len(v) && n < len(s) && v[n] == s[n] {
		n++
	}
	for i >= 0 && len(f.vals[i]) > n {
		i = f.up[i]
	}
	return i
}

// each calls fn for every text found in s, in order, until it returns false.
func (f *finder) each(s string, fn func(lo, hi int, val string) bool) {
	if f == nil || len(f.vals) == 0 {
		return
	}
	s = f.form(s)
	for lo := 0; lo < len(s); {
		i := f.at(s[lo:])
		if i < 0 {
			lo++
			continue
		}
		hi := lo + len(f.vals[i])
		if !fn(lo, hi, f.vals[i]) {
			return
		}
		lo = hi
	}
}

// replace returns s with every text found replaced by to's result for it.
func (f *finder) replace(s string, to func(val string) string) string {
	var b strings.Builder
	done := 0
	f.each(s, func(lo, hi int, val string) bool {
		b.WriteString(s[done:lo])
		b.WriteString(to(val))
		done = hi
		return true
	})
	if done == 0 {
		return s
	}
	b.WriteString(s[done:])
	return b.String()
}

// lowerSameLength is s in lower case, but for the few letters whose lower
// case has another length in UTF-8, so that an offset in one is one in the
// other.
func lowerSameLength(s string) string {
	b := make([]byte, 0, len(s))
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		if l := unicode.ToLower(r); r != utf8.RuneError && utf8.RuneLen(l) == n {
			b = utf8.AppendRune(b, l)
		} else {
			b = append(b, s[i:i+n]...)
		}
		i += n
	}
	return string(b)
}
