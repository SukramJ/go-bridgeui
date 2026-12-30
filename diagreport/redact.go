// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-bridgeui Authors.

package diagreport

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"html"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strconv"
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

// secretTextPatterns cut a secret a text quotes: "password=…", "token: …"
// (also at the end of a longer name: "mqtt_password=…", "accessToken: …"),
// "Bearer …", a URL's user info.
var secretTextPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\b(bearer|basic)\s+[A-Za-z0-9._~+/=-]{6,}`),
	regexp.MustCompile(`(?i)(password|passwd|pwd|secret|token|api_?key|app_?key|psk|passphrase)(["']?\s*[:=]\s*["']?)[^\s"'&,;}]+`),
	regexp.MustCompile(`(?i)(\b[a-z][a-z0-9+.-]*://)[^/\s:@]+:[^/\s@]+@`),
}

// Redactor removes secrets at the source: from log records as they are
// captured, from step data and texts as they are recorded. It knows the
// secret keys and the secret values of the running configuration. A nil
// *Redactor removes only what the keys and patterns catch.
type Redactor struct {
	mu     sync.RWMutex
	values map[string]bool // with the forms of each
	// rotating are the values of AddRotatingSecret, the newest last.
	rotating []string
	keys     map[string]bool
	find     *finder // of values and rotating
}

// NewRedactor returns a redactor that knows secrets, the secret values of
// the configuration: passwords, tokens, keys. Empty values are ignored.
func NewRedactor(secrets ...string) *Redactor {
	r := &Redactor{values: map[string]bool{}, keys: map[string]bool{}}
	r.AddSecret(secrets...)
	return r
}

// AddSecret adds secret values for good: a password, a key read later. Values
// that replace each other go to [Redactor.AddRotatingSecret]. Each is
// found as it is and as JSON, Go's %q, a URL, HTML and base64 write it.
// [Store] and [Capture] also leave it out of what they kept before, when
// they hand that out; a report's file stays as it was written.
// Values shorter than three characters are ignored, so a text is not
// shredded by a trivial password; the key rules still catch them.
func (r *Redactor) AddSecret(values ...string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	known := len(r.values)
	for _, v := range values {
		v = strings.TrimSpace(v)
		if len(v) < 3 {
			continue
		}
		for _, f := range secretForms(v) {
			r.values[f] = true
		}
	}
	if len(r.values) != known {
		r.index()
	}
}

// RotatingSecrets is how many values of [Redactor.AddRotatingSecret] are kept.
const RotatingSecrets = 64

// AddRotatingSecret adds values that replace each other while the bridge runs,
// such as a session cookie or an access token, as [Redactor.AddSecret] does,
// but only the newest [RotatingSecrets] of them stay known. Where they were
// removed from a record or a report, they stay removed. A value seen again
// counts as new.
func (r *Redactor) AddRotatingSecret(values ...string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	changed := false
	for _, v := range values {
		v = strings.TrimSpace(v)
		if len(v) < 3 {
			continue
		}
		if i := slices.Index(r.rotating, v); i >= 0 {
			r.rotating = append(slices.Delete(r.rotating, i, i+1), v)
			continue
		}
		r.rotating = append(r.rotating, v)
		changed = true
	}
	if over := len(r.rotating) - RotatingSecrets; over > 0 {
		r.rotating = slices.Delete(r.rotating, 0, over)
	}
	if changed {
		r.index()
	}
}

// index rebuilds find. The caller holds mu.
func (r *Redactor) index() {
	all := maps.Clone(r.values)
	for _, v := range r.rotating {
		for _, f := range secretForms(v) {
			all[f] = true
		}
	}
	r.find = newFinder(slices.Collect(maps.Keys(all)), false)
}

// secretForms is v as it is and as a log or an error may write it: as JSON,
// quoted, both one in the other, in a URL, in HTML and as base64.
func secretForms(v string) []string {
	jsonForm := func(s string, escapeHTML bool) string {
		var b bytes.Buffer
		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(escapeHTML)
		if err := enc.Encode(s); err != nil {
			return s // a string always encodes
		}
		return strings.TrimSuffix(strings.TrimPrefix(b.String(), `"`), "\"\n")
	}
	quoted := func(s string) string {
		q := strconv.Quote(s)
		return q[1 : len(q)-1]
	}
	forms := []string{v, quoted(v)}
	for _, escapeHTML := range []bool{false, true} {
		j := jsonForm(v, escapeHTML)
		forms = append(forms, j, quoted(j), jsonForm(j, escapeHTML))
	}
	return append(forms,
		url.QueryEscape(v), url.PathEscape(v), url.User(v).String(), html.EscapeString(v),
		// Without the padding, so that both forms are found with it as well.
		base64.RawStdEncoding.EncodeToString([]byte(v)), base64.RawURLEncoding.EncodeToString([]byte(v)))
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
	s = r.known(s)
	// Every log text comes through here: look for the words first, which is
	// far cheaper than the patterns.
	low := strings.ToLower(s)
	has := func(words ...string) bool {
		return slices.ContainsFunc(words, func(w string) bool { return strings.Contains(low, w) })
	}
	bearer, named, userInfo := has("bearer", "basic"), has("pass", "pwd", "secret", "token", "key", "psk"), has("://")
	if bearer {
		s = secretTextPatterns[0].ReplaceAllString(s, "$1 "+Redacted)
	}
	if named {
		s = secretTextPatterns[1].ReplaceAllString(s, "$1$2"+Redacted)
	}
	if userInfo {
		s = secretTextPatterns[2].ReplaceAllString(s, "$1"+Redacted+"@")
	}
	return s
}

// finder finds the known secret values, nil when there are none.
func (r *Redactor) finder() *finder {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.find
}

// known returns s with every known secret value replaced. For a name, a key or
// a code this is all: "Basic program" is no login.
func (r *Redactor) known(s string) string {
	return r.finder().replace(s, func(string) string { return Redacted })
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

// report redacts the texts of rep in place, except the names
// ([Report.names]): the second line of defence after the capture, for what a
// bridge put into steps, sections and bodies.
func (r *Redactor) report(rep *Report) {
	rep.Error = r.Text(rep.Error)
	rep.Subject = r.known(rep.Subject)
	for i := range rep.Identifiers {
		rep.Identifiers[i].Value = r.known(rep.Identifiers[i].Value)
	}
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
		rep.Sections[i].Title = r.known(rep.Sections[i].Title)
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
			c.Value, c.Reason, c.Mapping = r.Text(c.Value), r.Text(c.Reason), r.Text(c.Mapping)
			for j := range c.Entities {
				c.Entities[j].ObjectID = r.known(c.Entities[j].ObjectID)
			}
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
