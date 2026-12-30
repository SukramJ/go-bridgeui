// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-bridgeui Authors.

package diagreport

import (
	"cmp"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"net/netip"
	"net/url"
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
// text, each of those values plus what its form gives away: an IP address, a
// MAC address, a URL, an e-mail address, the user of a home directory, and
// the host name in a lookup, dial or certificate error. Any other name in a
// free text (a host elsewhere, a network's SSID, a login, a room) looks like
// an ordinary word and stays, unless the bridge named it with
// [Recorder.Identify]. The model, the firmware, the device's feature schema,
// the codes and the bridge's build stay. In them, and in every other name of
// something (a step, an attribute key), only an identifier with at least six
// digits, a serial for example, an address, a URL and a long key are replaced:
// a device called "Hood" does not make "Cooking.Hood.Level" unreadable. The salt
// and the identifier list are omitted.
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
	// learned counts the host names learnHosts added to known.
	learned int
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
	if value == "" || value == Redacted || p.tok[value] {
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
	if class == placeClass && digits(value) < identifyingDigits {
		return t // "48.1" is a temperature elsewhere
	}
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
	"ipaddress": "ip", "macaddress": "mac", "siteid": "site",
	"plant_id": "site", "plantid": "site", "home_id": "site", "homeid": "site",
	"account_id": "name", "accountid": "name", "account_number": "name", "customer_id": "name", "customer_number": "name",
	"user_id": "name", "userid": "name",
	"latitude": placeClass, "longitude": placeClass, "lat": placeClass, "lon": placeClass, "lng": placeClass,
	"coordinates": placeClass, "location": placeClass, "postal_code": placeClass, "postalcode": placeClass, "zip_code": placeClass, "zipcode": placeClass,
	"url": "url", "uri": "url", "endpoint": "url", "file": "file", "filename": "file", "dir": "file",
}

// placeClass is the class of where a home is.
const placeClass = "place"

// identifyingDigits is how many digits a number needs at least to be taken
// for an identifier. It is chosen, not measured: a smaller one is a stage, a
// unit or an index far more often.
const identifyingDigits = 5

// nameDigits is how many digits a known identifier needs to be looked for in
// names and keys as well ([Report.names]), where the name of a device may be
// the word of a schema or its model. Chosen like identifyingDigits.
const nameDigits = 6

// digits counts the digits in s.
func digits(s string) int {
	n := 0
	for i := range len(s) {
		if '0' <= s[i] && s[i] <= '9' {
			n++
		}
	}
	return n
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

	p.texts(r, p.learnHosts)
	p.texts(r, p.scrubber())
	r.names(p.nameScrubber())
}

// texts replaces every free text of r by s's result.
func (p *publicizer) texts(r *Report, s func(string) string) {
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
		r.Sections[i].Title, r.Sections[i].Text = s(r.Sections[i].Title), s(r.Sections[i].Text)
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
// "Cooking.Hood.Setting.Name" → "name") and it is not a boolean, a number of
// fewer than five digits (unless it is a coordinate) or one of the
// enumeration's values. The free-text scrubber runs over it afterwards,
// so a known identifier, an address or a URL in it is hashed anyway.
func (p *publicizer) value(key, v string, enum []string) string {
	class, isID := identifierClasses[strings.ToLower(lastKey(key))]
	if !isID || slices.Contains(enum, v) {
		return v
	}
	if plainValue(v) {
		if n := digits(v); n == 0 || n < identifyingDigits && class != placeClass {
			return v
		}
	}
	return p.token(class, v)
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

// scrubber is the free-text replacement: every known identifier, longest
// first and in any letter case, then what has the form of an identifier: any
// URL (scheme kept, the rest hashed), any long hex run, any e-mail address,
// the host names of lookup, dial and certificate errors, the user of a home
// directory, any MAC and any IP address.
func (p *publicizer) scrubber() func(string) string {
	known := p.knownValues(func(v string) bool { return len(v) >= 3 })
	return func(v string) string {
		if v == "" {
			return v
		}
		v = known(v)
		v = urlPattern.ReplaceAllStringFunc(v, p.uri)
		v = eachWord(opaquePattern, v, func(m string) string { return p.token("opaque", strings.ToLower(m)) })
		v = p.homes(p.hosts(p.emails(v)))
		v = eachWord(ipv4Pattern, p.macs(v), p.textIP)
		return p.ipv6s(v)
	}
}

// nameScrubber is what scrubber is for a text that names something.
func (p *publicizer) nameScrubber() func(string) string {
	known := p.knownValues(func(v string) bool {
		// A value of an unlisted key ("v") may be the model itself.
		return digits(v) >= nameDigits && !strings.HasPrefix(p.known[v], "v-")
	})
	return func(v string) string {
		if v == "" {
			return v
		}
		v = urlPattern.ReplaceAllStringFunc(known(v), p.uri)
		v = eachWord(opaquePattern, v, func(m string) string { return p.token("opaque", strings.ToLower(m)) })
		v = eachWord(ipv4Pattern, p.macs(p.emails(v)), p.textIP)
		return p.ipv6s(v)
	}
}

// knownValues replaces the known identifiers that use admits by their hashes,
// in any letter case.
func (p *publicizer) knownValues(use func(string) bool) func(string) string {
	to := make(map[string]string, len(p.known))
	vals := make([]string, 0, len(p.known))
	for _, from := range slices.Sorted(maps.Keys(p.known)) {
		k := lowerSameLength(from)
		if _, dup := to[k]; !dup && use(from) {
			to[k] = p.known[from]
			vals = append(vals, from)
		}
	}
	find := newFinder(vals, true)
	return func(v string) string { return find.replace(v, func(m string) string { return to[m] }) }
}

// uri hashes a URL's host and path, keeping its scheme.
func (p *publicizer) uri(m string) string {
	u, err := url.Parse(m)
	if err != nil || u.Host == "" {
		return p.token("url", m)
	}
	return u.Scheme + "://" + p.token("url", m)
}
