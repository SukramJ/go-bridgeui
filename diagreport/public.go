// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-bridgeui Authors.

package diagreport

import (
	"cmp"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Public returns the public variant of r: a copy with every identifier
// replaced by a hash stable within the report. The identifiers are those
// [Recorder.Identify] named and the subject; attribute values by key (an
// address, a host, a serial, a name) unless the key is a descriptive one
// or the value a number, a boolean or a duration; and, in every free
// text, each of those values plus any IP address, MAC address and URL.
// The model, the firmware, the device's feature schema, the codes and
// the bridge's build stay. The salt and the identifier list are omitted.
// Public of a public report returns an equal copy.
func (r *Report) Public() *Report {
	c := r.clone()
	if c.Variant == Public {
		return c
	}
	p := newPublicizer(c.Salt)
	p.report(c)
	c.Variant = Public
	c.Salt = nil
	c.Identifiers = nil
	return c
}

// publicizer is one report's hashing state.
type publicizer struct {
	salt  []byte
	known map[string]string // value -> token
	tok   map[string]bool   // the tokens handed out
}

func newPublicizer(salt []byte) *publicizer {
	if len(salt) == 0 {
		// A report without its salt gets a fresh random one: its hashes
		// then link to nothing.
		salt = make([]byte, 16)
		_, _ = rand.Read(salt)
	}
	return &publicizer{salt: salt, known: map[string]string{}, tok: map[string]bool{}}
}

// token is value's hash in class, remembered for free text.
func (p *publicizer) token(class, value string) string {
	if value == "" || p.tok[value] {
		return value
	}
	if t, ok := p.known[value]; ok {
		return t
	}
	if a, err := netip.ParseAddr(strings.Trim(value, "[]")); err == nil {
		return p.ip(a, value)
	}
	m := hmac.New(sha256.New, p.salt)
	m.Write([]byte(value))
	t := class + "-" + hex.EncodeToString(m.Sum(nil)[:4])
	p.known[value] = t
	p.tok[t] = true
	return t
}

// ip is an address's hash, prefixed by its class.
func (p *publicizer) ip(a netip.Addr, raw string) string {
	if t, ok := p.known[raw]; ok {
		return t
	}
	m := hmac.New(sha256.New, p.salt)
	m.Write([]byte(a.Unmap().String()))
	t := "ip-" + addressClass(a) + "-" + hex.EncodeToString(m.Sum(nil)[:4])
	p.known[raw] = t
	p.tok[t] = true
	return t
}

// addressClass is a's kind, kept in the public variant.
func addressClass(a netip.Addr) string {
	a = a.Unmap()
	switch {
	case a.IsLoopback():
		return "loopback"
	case a.IsLinkLocalUnicast():
		return "linklocal"
	case a.IsPrivate():
		return "private"
	case a.IsMulticast():
		return "multicast"
	case a.IsUnspecified():
		return "unspecified"
	}
	return "public"
}

// publicKeys are the attribute keys whose text the public variant keeps
// (scrubbed of identifiers): descriptions, states and errors, and what
// names a product type or a schema entry rather than one installation.
var publicKeys = map[string]bool{
	"err": true, "error": true, "reason": true, "why": true, "hint": true, "step": true, "phase": true,
	"state": true, "status": true, "result": true, "outcome": true, "code": true, "kind": true, "class": true,
	"event": true, "command": true, "level": true, "mode": true, "role": true, "direction": true,
	"protocol": true, "method": true, "message": true, "msg": true, "detail": true, "action": true,
	"transport": true, "channel": true, "loop": true, "attempt": true, "attempts": true, "backoff": true,
	"model": true, "brand": true, "vendor": true, "type": true, "device_type": true, "firmware": true,
	"version": true, "sw_version": true, "hw_version": true, "profile_version": true, "platform": true,
	"category": true, "device_class": true, "component": true, "feature": true, "program": true,
	"option": true, "register": true, "unit": true, "access": true, "capability": true, "point": true,
	"characteristic": true, "property": true, "entity": true, "mapping": true, "uid": true,
	"install": true, "build": true, "tls": true, "qos": true, "retain": true, "language": true,
	"topic": true, "resource": true, "path": true,
}

// identifierClasses are the attribute keys whose value identifies a home,
// a network or a person, with the hash class.
var identifierClasses = map[string]string{
	"host": "host", "hostname": "host", "host_name": "host", "broker": "host", "server": "host",
	"address": "ip", "addr": "ip", "ip": "ip", "ip_address": "ip", "remote": "ip", "peer": "ip", "local": "ip",
	"mac": "mac", "mac_address": "mac", "bssid": "mac",
	"serial": "serial", "serial_number": "serial", "serialnumber": "serial", "sn": "serial",
	"ha_id": "device", "haid": "device", "device_id": "device", "deviceid": "device", "device": "device",
	"subject": "device", "gateway": "device", "node_id": "device", "unique_id": "device",
	"site": "site", "site_id": "site", "site_name": "site", "console": "site",
	"name": "name", "device_name": "name", "client": "name", "client_name": "name", "user": "name",
	"username": "name", "email": "name", "account": "name", "owner": "name", "label": "name",
	"ssid": "net", "network": "net", "wifi": "net",
	"url": "url", "uri": "url", "endpoint": "url", "file": "file", "filename": "file", "dir": "file",
}

// report replaces r's identifiers in place: the structured fields first,
// so the free text afterwards finds every identifier they name.
func (p *publicizer) report(r *Report) {
	for _, id := range r.Identifiers {
		p.token(cmp.Or(id.Class, "id"), id.Value)
	}
	r.Subject = p.token("device", r.Subject)
	p.attrs(r.Environment)
	for i := range r.Steps {
		p.attrs(r.Steps[i].Attrs)
	}
	for i := range r.Log {
		p.attrs(r.Log[i].Attrs)
	}
	for i := range r.Findings {
		p.attrs(r.Findings[i].Attrs)
	}
	for i := range r.Sections {
		p.attrs(r.Sections[i].Attrs)
	}
	if d := r.Device; d != nil {
		p.attrs(d.Identity)
		for i := range d.Capabilities {
			c := &d.Capabilities[i]
			c.Value = p.value(c.Key, c.Value, c.Values)
		}
	}
	enums := map[string][]string{}
	if d := r.Device; d != nil {
		for i := range d.Capabilities {
			enums[d.Capabilities[i].Key] = d.Capabilities[i].Values
		}
	}
	if rc := r.Recording; rc != nil {
		for i := range rc.Baseline {
			rc.Baseline[i].Value = p.value(rc.Baseline[i].Key, rc.Baseline[i].Value, enums[rc.Baseline[i].Key])
		}
		for i := range rc.Changes {
			c := &rc.Changes[i]
			c.From, c.To = p.value(c.Key, c.From, enums[c.Key]), p.value(c.Key, c.To, enums[c.Key])
		}
	}

	s := p.scrubber()
	r.Error = s(r.Error)
	scrubAttrs := func(as []Attr) {
		for i := range as {
			as[i].Value = s(as[i].Value)
		}
	}
	scrubAttrs(r.Environment)
	for i := range r.Steps {
		st := &r.Steps[i]
		scrubAttrs(st.Attrs)
		if st.Error != nil {
			st.Error.Message = s(st.Error.Message)
		}
	}
	for i := range r.Messages {
		m := &r.Messages[i]
		m.Resource, m.Note = s(m.Resource), s(m.Note)
	}
	for i := range r.Log {
		r.Log[i].Message = s(r.Log[i].Message)
		scrubAttrs(r.Log[i].Attrs)
	}
	for i := range r.Findings {
		r.Findings[i].Detail = s(r.Findings[i].Detail)
		scrubAttrs(r.Findings[i].Attrs)
	}
	for i := range r.Sections {
		r.Sections[i].Text = s(r.Sections[i].Text)
		scrubAttrs(r.Sections[i].Attrs)
	}
	if d := r.Device; d != nil {
		scrubAttrs(d.Identity)
		for i := range d.Capabilities {
			c := &d.Capabilities[i]
			c.Value, c.Reason, c.Mapping = s(c.Value), s(c.Reason), s(c.Mapping)
			for j := range c.Entities {
				c.Entities[j].ObjectID = s(c.Entities[j].ObjectID)
			}
		}
	}
	if rc := r.Recording; rc != nil {
		scrubAttrs(rc.Baseline)
		for i := range rc.Changes {
			rc.Changes[i].From, rc.Changes[i].To = s(rc.Changes[i].From), s(rc.Changes[i].To)
		}
		for i := range rc.Events {
			rc.Events[i].Detail = s(rc.Events[i].Detail)
		}
		for i := range rc.Marks {
			rc.Marks[i].Text, rc.Marks[i].Note = s(rc.Marks[i].Text), s(rc.Marks[i].Note)
		}
	}
	for i := range r.Diagnosis.Evidence {
		r.Diagnosis.Evidence[i] = s(r.Diagnosis.Evidence[i])
	}
}

// attrs hashes each attribute value that identifies something.
func (p *publicizer) attrs(as []Attr) {
	for i := range as {
		a := &as[i]
		k := strings.ToLower(lastKey(a.Key))
		class, isID := identifierClasses[k]
		switch {
		case a.Value == Redacted:
		case isID:
			a.Value = p.token(class, a.Value)
		case publicKeys[k] || plainValue(a.Value):
		default:
			a.Value = p.token("v", a.Value)
		}
	}
}

// value is a device value's public form. A device's values are what an
// onboarding report is for, so a value stays unless its key names an
// identifier (a name, a serial, a network: the last segment of the key,
// "Cooking.Hood.Setting.Name" → "name") and it is not plain or one of the
// enumeration's values. The free-text scrubber runs over it afterwards,
// so a known identifier, an address or a URL in it is hashed anyway.
func (p *publicizer) value(key, v string, enum []string) string {
	if plainValue(v) || slices.Contains(enum, v) || v == Redacted {
		return v
	}
	if class, isID := identifierClasses[strings.ToLower(lastKey(key))]; isID {
		return p.token(class, v)
	}
	return v
}

// plainValue reports a value that is a number, a boolean or a duration.
func plainValue(v string) bool {
	if v == "" || v == "true" || v == "false" {
		return true
	}
	if _, err := strconv.ParseFloat(v, 64); err == nil {
		return true
	}
	if _, err := time.ParseDuration(v); err == nil {
		return true
	}
	return false
}

var (
	macPattern = regexp.MustCompile(`\b(?:[0-9A-Fa-f]{2}[:-]){5}[0-9A-Fa-f]{2}\b|\b[0-9A-Fa-f]{12}\b`)
	// ipv4Pattern finds a dotted quad; ipv6Pattern a run with at least two
	// colons, tried as an address.
	ipv4Pattern = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`)
	ipv6Pattern = regexp.MustCompile(`[0-9A-Fa-f]{0,4}(?::[0-9A-Fa-f]{0,4}){2,7}(?:%[A-Za-z0-9_.-]+)?`)
	urlPattern  = regexp.MustCompile(`\b[A-Za-z][A-Za-z0-9+.-]*://[^\s"'<>|]+`)
	// opaquePattern finds a long hex run: a key, a token or a digest.
	opaquePattern = regexp.MustCompile(`\b[0-9A-Fa-f]{32,}\b`)
)

// scrubber is the free-text replacement: every known identifier, longest
// first and in any letter case, then any URL (scheme kept, the rest
// hashed), any long hex run, any MAC and any IP address.
func (p *publicizer) scrubber() func(string) string {
	type pair struct{ from, to string }
	pairs := make([]pair, 0, len(p.known))
	for from, to := range p.known {
		if len(from) >= 3 {
			pairs = append(pairs, pair{from, to})
		}
	}
	slices.SortFunc(pairs, func(a, b pair) int {
		return cmp.Or(cmp.Compare(len(b.from), len(a.from)), strings.Compare(a.from, b.from))
	})
	to := make(map[string]string, len(pairs))
	alts := make([]string, 0, len(pairs))
	for _, pr := range pairs {
		k := strings.ToLower(pr.from)
		if _, dup := to[k]; dup {
			continue
		}
		to[k] = pr.to
		alts = append(alts, regexp.QuoteMeta(pr.from))
	}
	var known *regexp.Regexp
	if len(alts) > 0 {
		known = regexp.MustCompile("(?i)" + strings.Join(alts, "|"))
	}
	return func(v string) string {
		if v == "" {
			return v
		}
		if known != nil {
			v = known.ReplaceAllStringFunc(v, func(m string) string { return to[strings.ToLower(m)] })
		}
		v = urlPattern.ReplaceAllStringFunc(v, p.uri)
		v = opaquePattern.ReplaceAllStringFunc(v, func(m string) string { return p.token("opaque", strings.ToLower(m)) })
		v = macPattern.ReplaceAllStringFunc(v, func(m string) string {
			if p.tok[m] || !strings.ContainsAny(m, ":-") && !hasHexLetter(m) {
				return m // a 12-digit decimal number is no MAC
			}
			return p.token("mac", strings.ToLower(m))
		})
		v = ipv4Pattern.ReplaceAllStringFunc(v, p.textIP)
		v = ipv6Pattern.ReplaceAllStringFunc(v, p.textIP)
		return v
	}
}

// textIP hashes m when it is an IP address, and leaves it otherwise.
func (p *publicizer) textIP(m string) string {
	a, err := netip.ParseAddr(m)
	if err != nil {
		return m
	}
	return p.ip(a, m)
}

// uri hashes a URL's host and path, keeping its scheme.
func (p *publicizer) uri(m string) string {
	u, err := url.Parse(m)
	if err != nil || u.Host == "" {
		return p.token("url", m)
	}
	return u.Scheme + "://" + p.token("url", m)
}

func hasHexLetter(s string) bool {
	return strings.ContainsAny(s, "abcdefABCDEF")
}
