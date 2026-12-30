// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-bridgeui Authors.

package diagreport

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// Redacted replaces a secret value in every rendering.
const Redacted = "[redacted]"

// secretKeys are the attribute keys (the last dotted segment, lower case)
// whose value is a secret. "key" alone is not one: too many attributes
// name a feature or a map key by it.
var secretKeys = map[string]bool{
	"password": true, "passwd": true, "pass": true, "pwd": true,
	"secret": true, "client_secret": true,
	"token": true, "access_token": true, "refresh_token": true, "id_token": true, "app_token": true, "app_key": true, "appkey": true,
	"api_key": true, "apikey": true, "authorization": true, "cookie": true, "set_cookie": true,
	"psk": true, "psk64": true, "iv": true, "iv64": true, "aesiv": true, "aes_key": true,
	"private_key": true, "credentials": true, "credential": true, "passphrase": true,
}

// secretSuffixes mark a key as a secret by its ending.
var secretSuffixes = []string{"_password", "_secret", "_token", "_psk", "_apikey", "_api_key", "_passphrase"}

// secretTextPatterns cut a secret a text quotes: "password=…", "token: …",
// "Bearer …", a URL's user info.
var secretTextPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\b(bearer|basic)\s+[A-Za-z0-9._~+/=-]{6,}`),
	regexp.MustCompile(`(?i)\b(password|passwd|pwd|secret|client_secret|token|access_token|refresh_token|api_?key|app_?key|psk|passphrase)(["']?\s*[:=]\s*["']?)[^\s"'&,;}]+`),
	regexp.MustCompile(`(?i)(\b[a-z][a-z0-9+.-]*://)[^/\s:@]+:[^/\s@]+@`),
}

// Redactor removes secrets at the source: from log records as they are
// captured, from step data and texts as they are recorded. It knows the
// secret keys and the secret values of the running configuration. A nil
// *Redactor removes only what the keys and patterns catch.
type Redactor struct {
	mu     sync.RWMutex
	values []string
	keys   map[string]bool
	re     *regexp.Regexp
	// longest is the length of the longest of values.
	longest int
}

// NewRedactor returns a redactor that knows secrets, the secret values of
// the configuration: passwords, tokens, keys. Empty values are ignored.
func NewRedactor(secrets ...string) *Redactor {
	r := &Redactor{keys: map[string]bool{}}
	r.AddSecret(secrets...)
	return r
}

// AddSecret adds secret values: a refreshed token, a key read later.
// Values shorter than three characters are ignored, so a text is not
// shredded by a trivial password; the key rules still catch them.
func (r *Redactor) AddSecret(values ...string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, v := range values {
		v = strings.TrimSpace(v)
		if len(v) < 3 || slices.Contains(r.values, v) {
			continue
		}
		r.values = append(r.values, v)
	}
	slices.SortFunc(r.values, func(a, b string) int { return cmp.Or(cmp.Compare(len(b), len(a)), strings.Compare(a, b)) })
	alts := make([]string, len(r.values))
	for i, v := range r.values {
		alts[i] = regexp.QuoteMeta(v)
	}
	r.re = nil
	if len(alts) > 0 {
		r.re = regexp.MustCompile(strings.Join(alts, "|"))
		r.longest = len(r.values[0])
	}
}

// AddSecretKey marks further attribute keys as secret (compared in lower
// case, by their last dotted segment).
func (r *Redactor) AddSecretKey(keys ...string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, k := range keys {
		r.keys[strings.ToLower(k)] = true
	}
}

// SecretKey reports whether an attribute with key carries a secret.
func (r *Redactor) SecretKey(key string) bool {
	k := strings.ToLower(lastKey(key))
	if secretKeys[k] {
		return true
	}
	for _, s := range secretSuffixes {
		if strings.HasSuffix(k, s) {
			return true
		}
	}
	if r == nil {
		return false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.keys[k]
}

// Text returns s with every known secret value and every quoted secret
// replaced.
func (r *Redactor) Text(s string) string {
	if s == "" {
		return s
	}
	if r != nil {
		r.mu.RLock()
		re := r.re
		r.mu.RUnlock()
		if re != nil {
			s = re.ReplaceAllString(s, Redacted)
		}
	}
	s = secretTextPatterns[0].ReplaceAllString(s, "$1 "+Redacted)
	s = secretTextPatterns[1].ReplaceAllString(s, "$1$2"+Redacted)
	s = secretTextPatterns[2].ReplaceAllString(s, "$1"+Redacted+"@")
	return s
}

// Attr returns a with its value redacted: replaced when the key names a
// secret, scrubbed otherwise.
func (r *Redactor) Attr(a Attr) Attr {
	if r.SecretKey(a.Key) {
		a.Value = Redacted
		return a
	}
	a.Value = r.Text(a.Value)
	return a
}

// Attrs redacts every attribute of as in place and returns it.
func (r *Redactor) Attrs(as []Attr) []Attr {
	for i := range as {
		as[i] = r.Attr(as[i])
	}
	return as
}

// report redacts the error, the attributes, the steps, the sections and the
// bodies of rep in place: the second
// line of defence after the capture, for what a bridge put into steps,
// sections and bodies.
func (r *Redactor) report(rep *Report) {
	rep.Error = r.Text(rep.Error)
	r.Attrs(rep.Environment)
	for i := range rep.Steps {
		s := &rep.Steps[i]
		r.Attrs(s.Attrs)
		if s.Error != nil {
			s.Error.Message = r.Text(s.Error.Message)
		}
	}
	for i := range rep.Messages {
		m := &rep.Messages[i]
		m.Resource, m.Note = r.Text(m.Resource), r.Text(m.Note)
	}
	for i := range rep.Log {
		rep.Log[i].Message = r.Text(rep.Log[i].Message)
		r.Attrs(rep.Log[i].Attrs)
	}
	for i := range rep.Findings {
		rep.Findings[i].Detail = r.Text(rep.Findings[i].Detail)
		r.Attrs(rep.Findings[i].Attrs)
	}
	for i := range rep.Sections {
		rep.Sections[i].Text = r.Text(rep.Sections[i].Text)
		r.Attrs(rep.Sections[i].Attrs)
	}
	if d := rep.Device; d != nil {
		r.Attrs(d.Identity)
		for i := range d.Capabilities {
			c := &d.Capabilities[i]
			if r.SecretKey(c.Key) {
				c.Value = Redacted
			}
			c.Value = r.Text(c.Value)
		}
	}
	if rc := rep.Recording; rc != nil {
		r.Attrs(rc.Baseline)
		for i := range rc.Changes {
			c := &rc.Changes[i]
			if r.SecretKey(c.Key) {
				c.From, c.To = Redacted, Redacted
			}
			c.From, c.To = r.Text(c.From), r.Text(c.To)
		}
		for i := range rc.Events {
			rc.Events[i].Detail = r.Text(rc.Events[i].Detail)
		}
		for i := range rc.Marks {
			rc.Marks[i].Text, rc.Marks[i].Note = r.Text(rc.Marks[i].Text), r.Text(rc.Marks[i].Note)
		}
	}
	for i := range rep.Diagnosis.Evidence {
		rep.Diagnosis.Evidence[i] = r.Text(rep.Diagnosis.Evidence[i])
	}
}

// lastKey is key's last dotted segment (a group's attribute).
func lastKey(key string) string {
	if i := strings.LastIndexByte(key, '.'); i >= 0 {
		return key[i+1:]
	}
	return key
}
